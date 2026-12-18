package cluster

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/propose"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/slots"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/tasks"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/raftlog"
	metafsm "github.com/WuKongIM/WuKongIM/pkg/slot/fsm"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	slotproxy "github.com/WuKongIM/WuKongIM/pkg/slot/proxy"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"go.etcd.io/raft/v3/raftpb"
)

const (
	defaultSlotTickInterval       = 50 * time.Millisecond
	defaultSlotLeaderPollInterval = 10 * time.Millisecond
	defaultSlotElectionTick       = 40
	defaultSlotHeartbeatTick      = 2
	defaultSlotRuntimeWorkerCount = 20
	defaultSlotRaftDirName        = "slotraft"
	defaultSlotMetaDirName        = "slotmeta"
	slotRaftBatchMagic            = "WKSRB1"
)

// ensureDefaultSlots creates the Slot runtime used by the default proposer.
func (n *Node) ensureDefaultSlots() error {
	if n == nil || n.slots != nil {
		return nil
	}
	metaDB, err := metadb.OpenWithLogger(filepath.Join(n.cfg.DataDir, defaultSlotMetaDirName), namedLogger(n.cfg.Logger, "slot_meta_db"))
	if err != nil {
		return err
	}
	if err := metaDB.MetaDB().EnableRecoveryCheckpoints(); err != nil {
		_ = metaDB.Close()
		return err
	}
	raftDB, err := raftlog.Open(filepath.Join(n.cfg.DataDir, defaultSlotRaftDirName), raftlog.Options{Logger: namedLogger(n.cfg.Logger, "slot_raft_db")})
	if err != nil {
		_ = metaDB.Close()
		return err
	}
	runtime, err := multiraft.New(multiraft.Options{
		NodeID:             multiraft.NodeID(n.cfg.NodeID),
		TickInterval:       n.cfg.Slots.TickInterval,
		Workers:            defaultSlotRuntimeWorkerCount,
		Transport:          n.defaultSlotTransport(),
		Observer:           n.cfg.Slots.Observer,
		ReadBarrierTracing: n.cfg.Transport.RPCTraceEvery != 0,
		Goroutines:         n.cfg.Goroutines,
		Logger:             namedLogger(n.cfg.Logger, "slot"),
		Raft: multiraft.RaftOptions{
			ElectionTick:  n.cfg.Slots.ElectionTick,
			HeartbeatTick: n.cfg.Slots.HeartbeatTick,
			PreVote:       true,
			CheckQuorum:   true,
			LogCompaction: n.cfg.Slots.LogCompaction,
		},
	})
	if err != nil {
		_ = raftDB.Close()
		_ = metaDB.Close()
		return err
	}
	adapter := slots.NewAdapter(runtime)
	manager := slots.NewManager(slots.Config{
		ClusterID: n.cfg.Control.ClusterID,
		// Only initial Node.Start owns the node-wide foreground admission fence.
		// Later placement changes and maintenance reloads retain atomic restore.
		StartupRecovery: func() bool { return !n.started.Load() },
		LocalNode:       n.cfg.NodeID,
		Runtime:         adapter,
		Storage: func(slotID uint32) (multiraft.Storage, error) {
			return raftDB.ForSlot(uint64(slotID)), nil
		},
		StateMachine: func(slotID uint32, hashSlots []uint16) (multiraft.StateMachine, error) {
			return metafsm.NewStateMachineWithHashSlots(metaDB, uint64(slotID), hashSlots)
		},
	})
	n.slots = slots.NewReconciler(n.cfg.NodeID, manager)
	if n.tasks == nil && n.control != nil {
		n.tasks = tasks.NewCompositeExecutor(
			tasks.NewBootstrapExecutor(tasks.BootstrapExecutorConfig{
				LocalNode: n.cfg.NodeID,
				Slots:     manager,
				Runtime:   runtime,
				Writer:    n.control,
			}),
			tasks.NewLeaderTransferExecutor(tasks.LeaderTransferExecutorConfig{
				LocalNode: n.cfg.NodeID,
				Runtime:   runtime,
				Writer:    n.control,
			}),
			tasks.NewSlotReplicaMoveExecutor(tasks.SlotReplicaMoveExecutorConfig{
				LocalNode:  n.cfg.NodeID,
				Runtime:    runtime,
				Learners:   manager,
				MoveWriter: n.control,
				Observer:   n.cfg.Slots.ReplicaMoveObserver,
			}),
		)
		n.defaultTaskExecutor = true
	}
	if n.preferredLeaderReconciler == nil && n.control != nil {
		n.preferredLeaderReconciler = tasks.NewPreferredLeaderReconciler(tasks.PreferredLeaderReconcilerConfig{
			LocalNode:   n.cfg.NodeID,
			Runtime:     runtime,
			IntentGuard: n.preferredLeaderIntentGuard,
			Observer:    n.cfg.Slots.PreferredLeaderObserver,
		})
		n.defaultPreferredLeaderReconciler = true
	}
	n.defaultSlotRuntime = runtime
	n.slotRaftDiagnostics = runtime
	n.defaultSlotRaftDB = raftDB
	n.defaultSlotMetaDB = metaDB
	var metaCreateObserver channels.MetaCreateObserver
	if n.cfg.Channel.Observer != nil {
		metaCreateObserver, _ = n.cfg.Channel.Observer.(channels.MetaCreateObserver)
	}
	slotProposer := defaultSlotProposer{
		runtime:            runtime,
		acquireAdmission:   n.acquireWriteAdmission,
		contentEpoch:       n.messageContentEpoch,
		metaCreateObserver: metaCreateObserver,
	}
	directSlotProposer := slotProposer
	leaderCoalescer := newPersonDirectorySlotCoalescerWithConfig(
		func(ctx context.Context, req ProposeRequest) error {
			_, err := directSlotProposer.propose(ctx, req.Target.SlotID, propose.EncodePayload(req.Target.HashSlot, req.Command), false)
			return err
		},
		n.cfg.Goroutines,
		defaultLeaderPersonDirectorySlotCoalescerConfig(),
	)
	slotProposer.leaderCoalescer = leaderCoalescer
	n.defaultSlotLeaderCoalescer = leaderCoalescer
	n.defaultSlotProposer = slotProposer
	n.slotStatusRuntime = runtime
	editObserver, _ := n.cfg.Channel.Observer.(slotproxy.MessageUpdateReadObserver)
	n.defaultSlotProxy = slotproxy.NewChannelMetadataStore(slotProxyOwnedNodePort{n}, metaDB, editObserver)
	if observer, ok := n.cfg.Channel.Observer.(slotproxy.SendPermissionObserver); ok {
		n.defaultSlotProxy.SetSendPermissionObserver(observer)
	}
	n.registerDefaultSlotHandlers(runtime, slotProposer)
	n.defaultSlots = true
	return nil
}

func (n *Node) defaultSlotTransport() multiraft.Transport {
	if n == nil || n.transportClient == nil {
		return noopSlotTransport{}
	}
	return networkSlotTransport{sender: n.transportClient}
}

func (n *Node) registerDefaultSlotHandlers(runtime *multiraft.Runtime, slotProposer defaultSlotProposer) {
	if n == nil || n.transportServer == nil || runtime == nil {
		return
	}
	n.transportServer.Register(clusternet.MsgSlotRaftBatch, slotRaftBatchHandler{runtime: runtime})
	n.transportServer.Register(clusternet.RPCSlotForwardPropose, propose.NewForwardHandler(slotProposer))
	n.transportServer.Register(clusternet.RPCPluginBindingScan, pluginBindingScanHandler{node: n})
	n.transportServer.Register(clusternet.RPCSlotStatus, slotStatusHandler{runtime: runtime})
	n.transportServer.Register(clusternet.RPCChannelMigrationMeta, channelMigrationMetaHandler{node: n})
	n.transportServer.Register(clusternet.RPCMessageEventAppend, messageEventAppendRPCHandler{node: n})
}

// noopSlotTransport is sufficient for the default single-node Slot runtime.
type noopSlotTransport struct{}

func (noopSlotTransport) Send(context.Context, []multiraft.Envelope) error { return nil }

type networkSlotTransport struct {
	sender clusternet.Sender
}

func (networkSlotTransport) OwnsReadyMessagePayloads() bool { return true }

func (t networkSlotTransport) Send(ctx context.Context, batch []multiraft.Envelope) error {
	if t.sender == nil || len(batch) == 0 {
		return nil
	}
	if len(batch) == 1 {
		nodeID := batch[0].Message.To
		if nodeID == 0 {
			return nil
		}
		payload, err := encodeSlotRaftBatchFilteredOwned(batch, 0)
		if err != nil {
			return fmt.Errorf("encode Slot Raft batch for node %d: %w", nodeID, err)
		}
		if err := clusternet.SendOwnedBuffer(ctx, t.sender, nodeID, clusternet.MsgSlotRaftBatch, payload); err != nil {
			return fmt.Errorf("send Slot Raft batch to node %d: %w", nodeID, err)
		}
		return nil
	}

	// Fast path for up to 4 distinct peers (covers 3-node and 5-node Raft groups)
	// without allocating a grouping map or per-peer envelope slices.
	var peers [4]uint64
	peerCount := 0
	overflow := false
	for i := range batch {
		to := batch[i].Message.To
		if to == 0 {
			continue
		}
		found := false
		for j := 0; j < peerCount; j++ {
			if peers[j] == to {
				found = true
				break
			}
		}
		if !found {
			if peerCount == len(peers) {
				overflow = true
				break
			}
			peers[peerCount] = to
			peerCount++
		}
	}

	if !overflow {
		if peerCount == 0 {
			return nil
		}
		var sendErrs []error
		for i := 0; i < peerCount; i++ {
			nodeID := peers[i]
			payload, err := encodeSlotRaftBatchFilteredOwned(batch, nodeID)
			if err != nil {
				sendErrs = append(sendErrs, fmt.Errorf("encode Slot Raft batch for node %d: %w", nodeID, err))
				continue
			}
			if err := clusternet.SendOwnedBuffer(ctx, t.sender, nodeID, clusternet.MsgSlotRaftBatch, payload); err != nil {
				// One unavailable voter must not suppress election or replication
				// messages for the remaining live voters in the same Ready batch.
				sendErrs = append(sendErrs, fmt.Errorf("send Slot Raft batch to node %d: %w", nodeID, err))
			}
		}
		return errors.Join(sendErrs...)
	}

	var sendErrs []error
	for nodeID, envelopes := range groupSlotRaftEnvelopes(batch) {
		payload, err := encodeSlotRaftBatchFilteredOwned(envelopes, 0)
		if err != nil {
			sendErrs = append(sendErrs, fmt.Errorf("encode Slot Raft batch for node %d: %w", nodeID, err))
			continue
		}
		if err := clusternet.SendOwnedBuffer(ctx, t.sender, nodeID, clusternet.MsgSlotRaftBatch, payload); err != nil {
			// One unavailable voter must not suppress election or replication
			// messages for the remaining live voters in the same Ready batch.
			sendErrs = append(sendErrs, fmt.Errorf("send Slot Raft batch to node %d: %w", nodeID, err))
		}
	}
	return errors.Join(sendErrs...)
}

func groupSlotRaftEnvelopes(batch []multiraft.Envelope) map[uint64][]multiraft.Envelope {
	byNode := make(map[uint64][]multiraft.Envelope)
	for _, env := range batch {
		if env.Message.To == 0 {
			continue
		}
		nodeID := env.Message.To
		byNode[nodeID] = append(byNode[nodeID], env)
	}
	return byNode
}

type slotRaftBatchHandler struct {
	runtime *multiraft.Runtime
}

const maxPooledSlotRaftEnvelopes = 64

var slotRaftEnvelopePool = sync.Pool{
	New: func() any {
		buf := make([]multiraft.Envelope, 0, 16)
		return &buf
	},
}

func (h slotRaftBatchHandler) HandleRPC(ctx context.Context, payload []byte) ([]byte, error) {
	bufPtr := slotRaftEnvelopePool.Get().(*[]multiraft.Envelope)
	envelopes, err := decodeSlotRaftBatchBorrowedInto(payload, (*bufPtr)[:0])
	defer func() {
		clear(envelopes)
		if cap(envelopes) <= maxPooledSlotRaftEnvelopes {
			*bufPtr = envelopes[:0]
		} else {
			*bufPtr = make([]multiraft.Envelope, 0, 16)
		}
		slotRaftEnvelopePool.Put(bufPtr)
	}()
	if err != nil {
		return nil, err
	}
	if h.runtime == nil || len(envelopes) == 0 {
		return nil, nil
	}
	if err := h.runtime.StepBatchBorrowed(ctx, envelopes); err != nil {
		return nil, err
	}
	return nil, nil
}

func encodeSlotRaftBatch(batch []multiraft.Envelope) ([]byte, error) {
	return encodeSlotRaftBatchFiltered(batch, 0)
}

func encodeSlotRaftBatchForNode(batch []multiraft.Envelope, targetNodeID uint64) ([]byte, error) {
	return encodeSlotRaftBatchFiltered(batch, targetNodeID)
}

// encodeSlotRaftBatchFiltered encodes all envelopes (when targetNodeID == 0) or
// only envelopes addressed to targetNodeID directly into one pre-sized buffer
// via raftpb.Message.MarshalToSizedBuffer with zero intermediate allocations.
func encodeSlotRaftBatchFiltered(batch []multiraft.Envelope, targetNodeID uint64) ([]byte, error) {
	var (
		sizesStack [16]int
		sizes      []int
	)
	if len(batch) <= len(sizesStack) {
		sizes = sizesStack[:len(batch)]
	} else {
		sizes = make([]int, len(batch))
	}
	count, totalSize := measureSlotRaftBatchFiltered(batch, targetNodeID, sizes)
	payload := make([]byte, totalSize)
	if err := marshalSlotRaftBatchInto(payload, batch, targetNodeID, sizes, count); err != nil {
		return nil, err
	}
	return payload, nil
}

// encodeSlotRaftBatchFilteredOwned encodes a WKSRB1 frame into a pooled
// transport.OwnedBuffer. The caller transfers ownership to transport SendOwned
// (or calls Release on fallback/error).
func encodeSlotRaftBatchFilteredOwned(batch []multiraft.Envelope, targetNodeID uint64) (transport.OwnedBuffer, error) {
	var (
		sizesStack [16]int
		sizes      []int
	)
	if len(batch) <= len(sizesStack) {
		sizes = sizesStack[:len(batch)]
	} else {
		sizes = make([]int, len(batch))
	}
	count, totalSize := measureSlotRaftBatchFiltered(batch, targetNodeID, sizes)
	rb, buf := transport.AcquireRPCRequestBuffer(totalSize)
	var dst []byte
	if cap(buf) >= totalSize {
		dst = buf[:totalSize]
	} else {
		rb.Release()
		dst = make([]byte, totalSize)
	}
	if err := marshalSlotRaftBatchInto(dst, batch, targetNodeID, sizes, count); err != nil {
		rb.Release()
		return transport.OwnedBuffer{}, err
	}
	return rb.Finalize(dst), nil
}

func measureSlotRaftBatchFiltered(batch []multiraft.Envelope, targetNodeID uint64, sizes []int) (count uint64, totalSize int) {
	bodySize := 0
	for i := range batch {
		if targetNodeID != 0 && batch[i].Message.To != targetNodeID {
			continue
		}
		count++
		msgSize := batch[i].Message.Size()
		sizes[i] = msgSize
		bodySize += slotRaftBatchUvarintLen(uint64(batch[i].SlotID)) +
			slotRaftBatchUvarintLen(uint64(msgSize)) +
			msgSize
	}
	return count, len(slotRaftBatchMagic) + slotRaftBatchUvarintLen(count) + bodySize
}

func marshalSlotRaftBatchInto(payload []byte, batch []multiraft.Envelope, targetNodeID uint64, sizes []int, count uint64) error {
	pos := copy(payload, slotRaftBatchMagic)
	pos += binary.PutUvarint(payload[pos:], count)
	for i := range batch {
		if targetNodeID != 0 && batch[i].Message.To != targetNodeID {
			continue
		}
		msgSize := sizes[i]
		pos += binary.PutUvarint(payload[pos:], uint64(batch[i].SlotID))
		pos += binary.PutUvarint(payload[pos:], uint64(msgSize))
		if msgSize > 0 {
			n, err := batch[i].Message.MarshalToSizedBuffer(payload[pos : pos+msgSize])
			if err != nil {
				return err
			}
			if n != msgSize {
				return fmt.Errorf("cluster: Slot Raft message marshal size mismatch (%d != %d)", n, msgSize)
			}
			pos += msgSize
		}
	}
	return nil
}

func slotRaftBatchUvarintLen(v uint64) int {
	n := 1
	for v >= 0x80 {
		v >>= 7
		n++
	}
	return n
}

func decodeSlotRaftBatch(payload []byte) ([]multiraft.Envelope, error) {
	return decodeSlotRaftBatchInto(payload, nil)
}

var emptySlotRaftContext = []byte{}

type slotRaftCtxSpan struct {
	envIdx int
	start  int
	end    int
}

func decodeSlotRaftBatchInto(payload []byte, dst []multiraft.Envelope) ([]multiraft.Envelope, error) {
	return decodeSlotRaftBatchModeInto(payload, dst, false)
}

func decodeSlotRaftBatchBorrowedInto(payload []byte, dst []multiraft.Envelope) ([]multiraft.Envelope, error) {
	return decodeSlotRaftBatchModeInto(payload, dst, true)
}

func decodeSlotRaftBatchModeInto(payload []byte, dst []multiraft.Envelope, borrowContext bool) ([]multiraft.Envelope, error) {
	if !bytes.HasPrefix(payload, []byte(slotRaftBatchMagic)) {
		return nil, fmt.Errorf("cluster: invalid Slot Raft batch frame")
	}
	pos := len(slotRaftBatchMagic)
	count, err := readSlotRaftBatchUvarint(payload, &pos)
	if err != nil {
		return nil, err
	}
	if count > uint64(len(payload)-pos)/2 {
		return nil, fmt.Errorf("cluster: Slot Raft batch envelope count %d exceeds payload size", count)
	}
	var out []multiraft.Envelope
	if cap(dst) >= int(count) {
		out = dst[:0]
	} else {
		out = make([]multiraft.Envelope, 0, int(count))
	}
	var ctxSpansStack [16]slotRaftCtxSpan
	ctxSpans := ctxSpansStack[:0]
	totalCtxBytes := 0
	for i := uint64(0); i < count; i++ {
		slotID, err := readSlotRaftBatchUvarint(payload, &pos)
		if err != nil {
			return nil, err
		}
		messageLen, err := readSlotRaftBatchUvarint(payload, &pos)
		if err != nil {
			return nil, err
		}
		if messageLen > uint64(len(payload)-pos) {
			return nil, fmt.Errorf("cluster: truncated Slot Raft message payload")
		}
		messageStart := pos
		messageEnd := pos + int(messageLen)
		envIdx := len(out)
		out = out[:envIdx+1]
		env := &out[envIdx]
		env.SlotID = multiraft.SlotID(slotID)
		env.Message = raftpb.Message{}
		ctxStart, ctxEnd, hasCtx, fastOK := unmarshalSlotRaftMessageFast(payload[messageStart:messageEnd], &env.Message)
		if fastOK {
			if hasCtx {
				if ctxEnd == ctxStart {
					env.Message.Context = emptySlotRaftContext
				} else if borrowContext {
					start := messageStart + ctxStart
					end := messageStart + ctxEnd
					env.Message.Context = payload[start:end:end]
				} else {
					ctxSpans = append(ctxSpans, slotRaftCtxSpan{
						envIdx: envIdx,
						start:  messageStart + ctxStart,
						end:    messageStart + ctxEnd,
					})
					totalCtxBytes += ctxEnd - ctxStart
				}
			}
		} else {
			env.Message = raftpb.Message{}
			if err := env.Message.Unmarshal(payload[messageStart:messageEnd]); err != nil {
				return nil, err
			}
		}
		pos = messageEnd
	}
	if pos != len(payload) {
		return nil, fmt.Errorf("cluster: trailing bytes in Slot Raft batch frame")
	}
	if totalCtxBytes > 0 {
		ctxSlab := make([]byte, totalCtxBytes)
		off := 0
		for _, span := range ctxSpans {
			n := copy(ctxSlab[off:], payload[span.start:span.end])
			out[span.envIdx].Message.Context = ctxSlab[off : off+n : off+n]
			off += n
		}
	}
	return out, nil
}

// unmarshalSlotRaftMessageFast decodes scalar-and-Context Raft messages (such as
// MsgHeartbeat, MsgHeartbeatResp, MsgAppResp, MsgVote, MsgReadIndexResp) directly
// from protobuf wire bytes without per-message Context heap allocations.
// Messages containing Entries, Snapshot, Responses, unknown fields, or malformed
// wire encodings return ok=false so the caller falls back to raftpb.Message.Unmarshal.
func unmarshalSlotRaftMessageFast(raw []byte, dst *raftpb.Message) (ctxStart, ctxEnd int, hasCtx bool, ok bool) {
	i := 0
	l := len(raw)
	for i < l {
		var wire uint64
		b := raw[i]
		i++
		if b < 0x80 {
			wire = uint64(b)
		} else {
			wire = uint64(b & 0x7f)
			for shift := uint(7); ; shift += 7 {
				if shift >= 64 || i >= l {
					return 0, 0, false, false
				}
				b = raw[i]
				i++
				wire |= uint64(b&0x7f) << shift
				if b < 0x80 {
					break
				}
			}
		}
		fieldNum := int32(wire >> 3)
		wireType := int(wire & 0x7)
		if fieldNum <= 0 || wireType == 4 {
			return 0, 0, false, false
		}
		switch fieldNum {
		case 1: // Type
			if wireType != 0 {
				return 0, 0, false, false
			}
			v, next, valid := readProtoVarintFast(raw, i)
			if !valid {
				return 0, 0, false, false
			}
			dst.Type = raftpb.MessageType(v)
			i = next
		case 2: // To
			if wireType != 0 {
				return 0, 0, false, false
			}
			v, next, valid := readProtoVarintFast(raw, i)
			if !valid {
				return 0, 0, false, false
			}
			dst.To = v
			i = next
		case 3: // From
			if wireType != 0 {
				return 0, 0, false, false
			}
			v, next, valid := readProtoVarintFast(raw, i)
			if !valid {
				return 0, 0, false, false
			}
			dst.From = v
			i = next
		case 4: // Term
			if wireType != 0 {
				return 0, 0, false, false
			}
			v, next, valid := readProtoVarintFast(raw, i)
			if !valid {
				return 0, 0, false, false
			}
			dst.Term = v
			i = next
		case 5: // LogTerm
			if wireType != 0 {
				return 0, 0, false, false
			}
			v, next, valid := readProtoVarintFast(raw, i)
			if !valid {
				return 0, 0, false, false
			}
			dst.LogTerm = v
			i = next
		case 6: // Index
			if wireType != 0 {
				return 0, 0, false, false
			}
			v, next, valid := readProtoVarintFast(raw, i)
			if !valid {
				return 0, 0, false, false
			}
			dst.Index = v
			i = next
		case 8: // Commit
			if wireType != 0 {
				return 0, 0, false, false
			}
			v, next, valid := readProtoVarintFast(raw, i)
			if !valid {
				return 0, 0, false, false
			}
			dst.Commit = v
			i = next
		case 10: // Reject
			if wireType != 0 {
				return 0, 0, false, false
			}
			v, next, valid := readProtoVarintFast(raw, i)
			if !valid {
				return 0, 0, false, false
			}
			dst.Reject = int(v) != 0
			i = next
		case 11: // RejectHint
			if wireType != 0 {
				return 0, 0, false, false
			}
			v, next, valid := readProtoVarintFast(raw, i)
			if !valid {
				return 0, 0, false, false
			}
			dst.RejectHint = v
			i = next
		case 12: // Context
			if wireType != 2 {
				return 0, 0, false, false
			}
			v, next, valid := readProtoVarintFast(raw, i)
			if !valid {
				return 0, 0, false, false
			}
			byteLen := int(v)
			if byteLen < 0 || byteLen > l-next {
				return 0, 0, false, false
			}
			ctxStart = next
			ctxEnd = next + byteLen
			hasCtx = true
			i = ctxEnd
		case 13: // Vote
			if wireType != 0 {
				return 0, 0, false, false
			}
			v, next, valid := readProtoVarintFast(raw, i)
			if !valid {
				return 0, 0, false, false
			}
			dst.Vote = v
			i = next
		default:
			return 0, 0, false, false
		}
	}
	return ctxStart, ctxEnd, hasCtx, true
}

func readProtoVarintFast(raw []byte, i int) (uint64, int, bool) {
	if i >= len(raw) {
		return 0, i, false
	}
	b := raw[i]
	i++
	if b < 0x80 {
		return uint64(b), i, true
	}
	return readProtoVarintSlow(raw, i, b)
}

func readProtoVarintSlow(raw []byte, i int, first byte) (uint64, int, bool) {
	v := uint64(first & 0x7f)
	for shift := uint(7); ; shift += 7 {
		if shift >= 64 || i >= len(raw) {
			return 0, i, false
		}
		b := raw[i]
		i++
		v |= uint64(b&0x7f) << shift
		if b < 0x80 {
			return v, i, true
		}
	}
}

func readSlotRaftBatchUvarint(payload []byte, pos *int) (uint64, error) {
	if pos == nil || *pos > len(payload) {
		return 0, fmt.Errorf("cluster: invalid Slot Raft batch cursor")
	}
	value, n := binary.Uvarint(payload[*pos:])
	switch {
	case n > 0:
		*pos += n
		return value, nil
	case n == 0:
		return 0, fmt.Errorf("cluster: truncated Slot Raft batch varint")
	default:
		return 0, fmt.Errorf("cluster: oversized Slot Raft batch varint")
	}
}
