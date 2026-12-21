package sendtrace

import (
	"encoding/base64"
	"strconv"
	"sync/atomic"
	"time"
)

// Stage identifies a stable step in the message send path.
type Stage string

const (
	StageGatewayAsyncDispatchWait Stage = "gateway.async_dispatch_wait"
	StageGatewayMessagesSend      Stage = "gateway.messages_send"
	StageGatewayWriteSendack      Stage = "gateway.write_sendack"
	// StageGatewaySessionPublicationWait excludes the publication callback itself.
	StageGatewaySessionPublicationWait Stage = "gateway.session_publication_wait"
	// StageMessageResultPublicationWait measures an original ready result's session-order wait.
	StageMessageResultPublicationWait Stage = "message.result_publication_wait"
	StageMessageSendDurable           Stage = "message.send_durable"
	// StageMessagePermissionBatch is the original item's shared policy-batch interval.
	StageMessagePermissionBatch Stage = "message.permission_batch"
	// StageMessagePermissionRPC borrows an original remote service91 wrapper clock.
	// Invocation summaries retain its longest envelope, never a sum or peer time.
	StageMessagePermissionRPC Stage = "message.permission_rpc"
	// StageMessagePreAppend is shared preparation up to the item's ready-lane submission.
	StageMessagePreAppend              Stage = "message.pre_append"
	StageChannelAppendLocal            Stage = "channel.append.local"
	StageChannelAppendForward          Stage = "channel.append.forward"
	StageReplicaLeaderQueueWait        Stage = "replica.leader.queue_wait"
	StageReplicaLeaderLocalDurable     Stage = "replica.leader.local_durable"
	StageReplicaLeaderDurableMuWait    Stage = "replica.leader.durable_mutex_wait"
	StageReplicaLeaderDurableAppend    Stage = "replica.leader.durable_append_store"
	StageReplicaLeaderQuorumWait       Stage = "replica.leader.quorum_wait"
	StageReplicaFollowerApplyDurable   Stage = "replica.follower.apply_durable"
	StageStoreCommitQueueWait          Stage = "store.commit.queue_wait"
	StageStoreCommitBatchCollect       Stage = "store.commit.batch_collect"
	StageStoreCommitPebbleSync         Stage = "store.commit.pebble_sync"
	StageStoreCommitPublish            Stage = "store.commit.publish"
	StageRuntimeFollowerRetryScheduled Stage = "runtime.follower_retry_scheduled"
	StageRuntimeFetchRequestSend       Stage = "runtime.fetch_request_send"
	StageRuntimeLanePollRequestSend    Stage = "runtime.lane_poll_request_send"
	StageRuntimeLaneCursorDeltaSend    Stage = "runtime.lane_cursor_delta_send"
)

// Result describes the observed outcome of a send trace event.
type Result string

const (
	ResultOK       Result = "ok"
	ResultError    Result = "error"
	ResultTimeout  Result = "timeout"
	ResultCanceled Result = "canceled"
	ResultPartial  Result = "partial"
	ResultDropped  Result = "dropped"
	ResultSkipped  Result = "skipped"
)

// Event describes one low-cost fact observed in the message send path.
type Event struct {
	// RPCReference links this original SEND to an exact observed request or an
	// explicit missing state. It never changes business wire metadata.
	RPCReference *RPCReference `json:"rpc_reference,omitempty"`
	// TraceID correlates events that belong to the same diagnostics trace.
	TraceID string
	// Stage identifies the stable processing step that emitted this event.
	Stage Stage
	// At is the local node timestamp when the event was recorded.
	At time.Time
	// Duration is the elapsed time observed for this stage.
	Duration time.Duration
	// NodeID is the local cluster node that observed the event.
	NodeID uint64
	// PeerNodeID is the remote cluster node involved in this event, when any.
	PeerNodeID uint64
	// ChannelKey is the diagnostics-safe channel identifier used for lookups.
	ChannelKey string
	// ClientMsgNo is the client message number used for idempotency correlation.
	ClientMsgNo string
	// MessageSeq is the single message sequence associated with this event.
	MessageSeq uint64
	// RangeStart is the first message sequence covered by a range event.
	RangeStart uint64
	// RangeEnd is the last message sequence covered by a range event.
	RangeEnd uint64
	// FromUID is the sending UID used for diagnostics sampling and must not be exposed in manager event DTOs.
	FromUID string
	// Service identifies the node-local service or RPC path involved in this event.
	Service string
	// Result records the stable outcome token for the event.
	Result Result
	// ErrorCode records the stable error classification when Result is not ok.
	ErrorCode string
	// Error stores a bounded, non-payload error summary for diagnostics.
	Error string
	// Attempt records the retry or delivery attempt associated with the event.
	Attempt int
	// RequestCount records how many logical requests were included in a batch event.
	RequestCount int
	// RecordCount records how many durable log records were included in a batch event.
	RecordCount int
	// ByteCount records the approximate payload bytes included in a batch event.
	ByteCount int
	// QueueDepth records the observed queue depth when a batch event was emitted.
	QueueDepth int
}

// DetailKey identifies one high-cardinality SEND trace candidate before event construction.
type DetailKey struct {
	// TraceID correlates diagnostics events that belong to one SEND.
	TraceID string
	// ChannelKey is the diagnostics-safe channel identifier.
	ChannelKey string
	// ClientMsgNo is the client idempotency key.
	ClientMsgNo string
	// FromUID is the sender UID used for debug/tracking matches.
	FromUID string
}

// DetailDecision reports whether expensive deep trace detail should be collected.
type DetailDecision struct {
	// Keep reports whether the caller should build and retain a deep trace sidecar.
	Keep bool
	// Reason is a stable low-cardinality reason such as debug or sample.
	Reason string
}

// DetailLimits bounds deep trace work in hot paths.
type DetailLimits struct {
	// SlowThreshold allows lazy deep trace selection for slow completed stages.
	SlowThreshold time.Duration
	// MaxItemsPerBatch bounds how many traced items one batch may expand into events.
	MaxItemsPerBatch int
}

// DetailSampler is optionally implemented by sinks that can gate expensive deep trace detail.
type DetailSampler interface {
	KeepSendTraceDetail(DetailKey) DetailDecision
	SendTraceDetailLimits() DetailLimits
}

func (e Event) ContainsMessageSeq(seq uint64) bool {
	if e.MessageSeq == seq {
		return true
	}
	if e.RangeStart == 0 || e.RangeEnd == 0 {
		return false
	}
	return seq >= e.RangeStart && seq <= e.RangeEnd
}

func Elapsed(start, end time.Time) time.Duration {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return 0
	}
	return end.Sub(start)
}

const (
	// channelKeyCacheSize is the number of 4-way sets (16384 * 4 = 65,536 total
	// cached channel keys), eliminating direct-mapped thrashing under 25k–50k
	// concurrent channels while remaining lock-free and strictly bounded.
	channelKeyCacheSize     = 16384
	channelKeyCacheWays     = 4
	channelKeyCacheMaxIDLen = 128
)

type channelKeyCacheEntry struct {
	channelID   string
	channelType uint8
	key         string
}

type channelKeyCacheSet struct {
	ways   [channelKeyCacheWays]atomic.Pointer[channelKeyCacheEntry]
	victim atomic.Uint32
}

// channelKeyCache is a fixed-size, lock-free 4-way set-associative cache that
// avoids repeated base64+string allocations when hot sessions emit sendtrace events.
var channelKeyCache [channelKeyCacheSize]channelKeyCacheSet

func hashChannelKey(channelID string, channelType uint8) uint32 {
	const (
		offset32 = 2166136261
		prime32  = 16777619
	)
	h := uint32(offset32) ^ uint32(channelType)
	h *= prime32
	for i := 0; i < len(channelID); i++ {
		h ^= uint32(channelID[i])
		h *= prime32
	}
	// Murmur3 32-bit finalizer avalanches sequential ASCII channel suffixes across sets.
	h ^= h >> 16
	h *= 0x85ebca6b
	h ^= h >> 13
	h *= 0xc2b2ae35
	h ^= h >> 16
	return h
}

// ChannelKeyFromID returns the diagnostics-safe channel key for a channel id and type.
func ChannelKeyFromID(channelID string, channelType uint8) string {
	if channelID == "" || channelType == 0 {
		return ""
	}
	cacheable := len(channelID) <= channelKeyCacheMaxIDLen
	var (
		set      *channelKeyCacheSet
		emptyWay = -1
	)
	if cacheable {
		set = &channelKeyCache[hashChannelKey(channelID, channelType)&(channelKeyCacheSize-1)]
		for way := 0; way < channelKeyCacheWays; way++ {
			entry := set.ways[way].Load()
			if entry == nil {
				if emptyWay < 0 {
					emptyWay = way
				}
				continue
			}
			if entry.channelType == channelType && entry.channelID == channelID {
				return entry.key
			}
		}
	}
	encLen := base64.RawURLEncoding.EncodedLen(len(channelID))
	var (
		srcStack [96]byte
		src      []byte
	)
	if len(channelID) <= len(srcStack) {
		n := copy(srcStack[:], channelID)
		src = srcStack[:n]
	} else {
		src = []byte(channelID)
	}
	var (
		outStack [144]byte
		buf      []byte
	)
	needed := len("channel/") + 3 + 1 + encLen
	if needed <= len(outStack) {
		buf = outStack[:0]
	} else {
		buf = make([]byte, 0, needed)
	}
	buf = append(buf, "channel/"...)
	buf = strconv.AppendUint(buf, uint64(channelType), 10)
	buf = append(buf, '/')
	start := len(buf)
	buf = buf[:start+encLen]
	base64.RawURLEncoding.Encode(buf[start:], src)
	if cacheable {
		// Pack channelID + encoded key bytes into one contiguous string allocation
		// so cache admission avoids both a throwaway key string and strings.Clone.
		var packStack [288]byte
		packLen := len(channelID) + len(buf)
		var packBuf []byte
		if packLen <= len(packStack) {
			packBuf = packStack[:packLen]
		} else {
			packBuf = make([]byte, packLen)
		}
		copy(packBuf, channelID)
		copy(packBuf[len(channelID):], buf)
		packed := string(packBuf)
		clonedID := packed[:len(channelID)]
		packedKey := packed[len(channelID):]
		way := emptyWay
		if way < 0 {
			way = int(set.victim.Add(1)-1) & (channelKeyCacheWays - 1)
		}
		set.ways[way].Store(&channelKeyCacheEntry{
			channelID:   clonedID,
			channelType: channelType,
			key:         packedKey,
		})
		return packedKey
	}
	return string(buf)
}

// Sink receives send trace events from hot-path instrumentation.
type Sink interface {
	RecordSendTrace(Event)
}

// RPCReferenceValueSink is optionally implemented by sinks that inspect or
// sample an event before cloning a value-passed RPCReference onto the heap.
type RPCReferenceValueSink interface {
	RecordSendTraceWithRPCReference(Event, RPCReference, bool)
}

type sinkHolder struct {
	sink Sink
}

var activeSink atomic.Pointer[sinkHolder]

func SetSink(sink Sink) func() {
	previous := activeSink.Swap(&sinkHolder{sink: sink})
	return func() {
		activeSink.Store(previous)
	}
}

// Enabled reports whether send trace events have an active receiver.
func Enabled() bool {
	holder := activeSink.Load()
	return holder != nil && holder.sink != nil
}

// DetailDecisionFor asks the active sink whether deep detail should be collected for key.
func DetailDecisionFor(key DetailKey) (DetailDecision, DetailLimits, bool) {
	sampler, ok := activeDetailSampler()
	if !ok {
		return DetailDecision{}, DetailLimits{}, false
	}
	limits := normalizeDetailLimits(sampler.SendTraceDetailLimits())
	return sampler.KeepSendTraceDetail(key), limits, true
}

// ActiveDetailLimits returns deep trace limits from the active sink when supported.
func ActiveDetailLimits() (DetailLimits, bool) {
	sampler, ok := activeDetailSampler()
	if !ok {
		return DetailLimits{}, false
	}
	return normalizeDetailLimits(sampler.SendTraceDetailLimits()), true
}

func activeDetailSampler() (DetailSampler, bool) {
	holder := activeSink.Load()
	if holder == nil || holder.sink == nil {
		return nil, false
	}
	sampler, ok := holder.sink.(DetailSampler)
	if !ok {
		return nil, false
	}
	return sampler, true
}

func normalizeDetailLimits(limits DetailLimits) DetailLimits {
	if limits.SlowThreshold < 0 {
		limits.SlowThreshold = 0
	}
	if limits.MaxItemsPerBatch < 0 {
		limits.MaxItemsPerBatch = 0
	}
	return limits
}

func Record(event Event) {
	holder := activeSink.Load()
	if holder == nil || holder.sink == nil {
		return
	}
	if event.At.IsZero() {
		event.At = time.Now()
	}
	holder.sink.RecordSendTrace(event)
}

// RecordWithRPCReference emits event with an optional value-passed RPCReference.
// Sinks implementing RPCReferenceValueSink avoid heap-cloning the reference on
// sampled-out events; plain Sink implementations receive a validated clone.
func RecordWithRPCReference(event Event, ref RPCReference, hasRef bool) {
	holder := activeSink.Load()
	if holder == nil || holder.sink == nil {
		return
	}
	if event.At.IsZero() {
		event.At = time.Now()
	}
	if valueSink, ok := holder.sink.(RPCReferenceValueSink); ok {
		valueSink.RecordSendTraceWithRPCReference(event, ref, hasRef)
		return
	}
	if hasRef && event.RPCReference == nil {
		event.RPCReference = cloneValidRPCReferenceValue(ref)
	}
	holder.sink.RecordSendTrace(event)
}

func cloneValidRPCReferenceValue(ref RPCReference) *RPCReference {
	if !ref.Valid() {
		return nil
	}
	cloned := ref
	return &cloned
}
