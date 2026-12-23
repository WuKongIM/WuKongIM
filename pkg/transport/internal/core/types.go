package core

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
)

// NodeID identifies a cluster node in transport routing.
type NodeID uint64

// Priority selects the scheduling lane for an outbound frame.
type Priority uint8

const (
	PriorityRaft Priority = iota + 1
	PriorityControl
	PriorityRPC
	PriorityBulk
)

// Valid reports whether the priority is one of the transport lanes.
func (p Priority) Valid() bool {
	return p >= PriorityRaft && p <= PriorityBulk
}

// Validate returns ErrInvalidPriority when the priority is outside the public contract.
func (p Priority) Validate() error {
	if p.Valid() {
		return nil
	}
	return fmt.Errorf("%w: %d", ErrInvalidPriority, p)
}

// FrameKind identifies the logical behavior of a wire frame.
type FrameKind uint8

const (
	FrameKindData FrameKind = iota + 1
	FrameKindNotify
	FrameKindRPCRequest
	FrameKindRPCResponse
	FrameKindControl
	// Budgeted requests and cancellation use negotiated wire version 2.
	FrameKindRPCBudgetRequest
	FrameKindRPCCancel
)

// Valid reports whether the frame kind is known to this transport version.
func (k FrameKind) Valid() bool {
	return k >= FrameKindData && k <= FrameKindRPCCancel
}

// Discovery resolves node IDs to dialable network addresses.
type Discovery interface {
	Resolve(nodeID NodeID) (addr string, err error)
}

// Handler processes a service payload and returns an optional response payload.
type Handler func(ctx context.Context, payload []byte) ([]byte, error)

// Observer receives transport events from non-hot-path observation drains.
type Observer interface {
	ObserveTransport(event Event)
}

// DurationSamples contains one-in-32 latency samples collected before observer delivery.
// Counters remain exact even when the bounded sample reservoir overflows.
type DurationSamples struct {
	Values [32]time.Duration
	Len    int
}

// Event describes a transport lifecycle, scheduling, or service observation.
type Event struct {
	// RPCTrace is one detached request sample, delivered without latency aggregation.
	RPCTrace *rpctrace.Sample
	// Count is the number of counter events represented; zero means one legacy event.
	Count uint64
	// Samples is non-nil for aggregated duration events, including empty samples.
	Samples *DurationSamples
	// Name identifies the observed transport event.
	Name string
	// NodeID is the peer or local node associated with the event.
	NodeID NodeID
	// SourceID identifies the connection-local source for aggregation; it is not exported as a metric label.
	SourceID uint64
	// Priority is the scheduling lane associated with the event.
	Priority Priority
	// ServiceID is the service associated with the event, when applicable.
	ServiceID uint16
	// ServiceAlias is the operator-facing service name registered with the service.
	ServiceAlias string
	// Kind is the wire frame kind associated with byte traffic events.
	Kind FrameKind
	// Result classifies the event outcome.
	Result string
	// Revision orders absolute state from the physical source. Zero denotes an
	// unversioned event whose arrival order remains authoritative.
	Revision uint64
	// Items is the queued item count or current count associated with the event.
	Items int
	// Capacity is the queued item capacity associated with the event.
	Capacity int
	// Bytes is the payload or queue byte count associated with the event.
	Bytes int
	// BytesCapacity is the queued byte capacity associated with the event.
	BytesCapacity int64
	// Inflight is the currently running handler or pending RPC count associated with the event.
	Inflight int
	// PoolRunning is the current direct ants/v2 pool running count, when available.
	PoolRunning int
	// PoolCapacity is the configured direct ants/v2 pool capacity, when available.
	PoolCapacity int
	// PoolWaiting is the current direct ants/v2 pool waiting count, when available.
	PoolWaiting int
	// Duration is the elapsed time associated with the event.
	Duration time.Duration
}

var transportStateRevision atomic.Uint64

// NextStateRevision returns a process-monotonic revision for absolute
// transport state captured under its physical owner lock.
func NextStateRevision() uint64 {
	for {
		if revision := transportStateRevision.Add(1); revision != 0 {
			return revision
		}
	}
}

// Stats is a point-in-time snapshot of transport counters.
type Stats struct {
	// Peers is the number of known peer nodes.
	Peers int
	// Connections is the number of active transport connections.
	Connections int
	// QueuedItems is the total number of queued outbound or service items.
	QueuedItems int64
	// QueuedBytes is the total number of queued payload bytes.
	QueuedBytes int64
	// PendingRPC is the number of RPC calls awaiting responses.
	PendingRPC int64
}

// Limits bounds frame sizes, connection queues, batching, and I/O timeouts.
type Limits struct {
	// MaxFrameBodyBytes is the maximum body size accepted for a single frame; it must be positive.
	MaxFrameBodyBytes int
	// MaxQueuedBytesPerConn is the per-connection queued byte budget; it must be positive.
	MaxQueuedBytesPerConn int64
	// MaxQueuedItemsPerConn is the per-connection queued item budget; it must be positive.
	MaxQueuedItemsPerConn int
	// MaxBatchBytes is the maximum bytes written in one batch; it must be positive and no larger than MaxFrameBodyBytes.
	MaxBatchBytes int
	// MaxBatchFrames is the maximum frame count written in one batch; it must be positive.
	MaxBatchFrames int
	// WriteBatchMaxWait is the bounded coalescing delay for isolated RPC or bulk frames; zero disables it.
	WriteBatchMaxWait time.Duration
	// AdaptiveWriteBurstMaxWait is the bounded micro-coalescing delay applied to
	// isolated RPC or bulk frames only while sustained multi-frame concurrency is
	// active on the connection (and ignored when WriteBatchMaxWait > 0). Idle,
	// single-shot, sequential single-caller, Raft, and control traffic incur zero
	// wait; zero disables adaptive burst coalescing.
	AdaptiveWriteBurstMaxWait time.Duration
	// DialFailureCooldown is the peer reconnect backoff after a dial failure; zero disables cooldown.
	DialFailureCooldown time.Duration
	// WriteTimeout bounds individual connection writes; zero disables the write deadline.
	WriteTimeout time.Duration
	// ReadIdleTimeout bounds idle reads; zero disables idle read timeout enforcement.
	ReadIdleTimeout time.Duration
}

// Validate rejects impossible transport limits before runtime components start.
func (l Limits) Validate() error {
	if l.MaxFrameBodyBytes <= 0 {
		return fmt.Errorf("%w: MaxFrameBodyBytes must be positive", ErrInvalidConfig)
	}
	if l.MaxQueuedBytesPerConn <= 0 {
		return fmt.Errorf("%w: MaxQueuedBytesPerConn must be positive", ErrInvalidConfig)
	}
	if l.MaxQueuedItemsPerConn <= 0 {
		return fmt.Errorf("%w: MaxQueuedItemsPerConn must be positive", ErrInvalidConfig)
	}
	if l.MaxBatchBytes <= 0 || l.MaxBatchBytes > l.MaxFrameBodyBytes {
		return fmt.Errorf("%w: MaxBatchBytes must be in 1..MaxFrameBodyBytes", ErrInvalidConfig)
	}
	if l.MaxBatchFrames <= 0 {
		return fmt.Errorf("%w: MaxBatchFrames must be positive", ErrInvalidConfig)
	}
	if l.WriteBatchMaxWait < 0 || l.AdaptiveWriteBurstMaxWait < 0 || l.DialFailureCooldown < 0 || l.WriteTimeout < 0 || l.ReadIdleTimeout < 0 {
		return fmt.Errorf("%w: timeouts must be non-negative", ErrInvalidConfig)
	}
	return nil
}

// ServiceOptions configures a registered service worker pool and queue.
type ServiceOptions struct {
	// Alias is the operator-facing name for this service in observations.
	Alias string
	// Concurrency is the number of workers for this service; it must be positive.
	Concurrency int
	// QueueSize is the maximum queued item count for this service; it must be positive.
	QueueSize int
	// MaxQueueBytes bounds queued backing bytes for this service; it must be positive.
	MaxQueueBytes int64
	// MaxRetainedBytes bounds queued plus executing request backing bytes. Zero
	// defaults to twice MaxQueueBytes. Charges remain until payload release.
	MaxRetainedBytes int64
	// Timeout bounds the handler context; handlers must cooperate with cancellation.
	// Zero disables this execution deadline. Ownership remains charged until return.
	Timeout time.Duration
	// QueueTimeout bounds time from service admission to executor dispatch. Zero
	// disables this service-level limit; a propagated caller deadline still applies.
	QueueTimeout time.Duration
	// CancelRunning permits a caller deadline, cancellation or disconnect to stop
	// an executing handler. Keep false for mutations that must finish once started.
	CancelRunning bool
	// CancelRunningFor classifies one request immediately before handler execution.
	// Only trusted registration code may supply this bounded, non-blocking callback.
	// It must support concurrent calls up to the configured service concurrency.
	// It borrows payload read-only and must not retain it. True follows the original
	// request context; false (including unknown payloads) preserves independent work.
	// Nil preserves CancelRunning. Both policies must not be configured together.
	// The executable policy is excluded from diagnostic configuration encoding.
	CancelRunningFor func([]byte) bool `json:"-"`
	// TraceOperationFor optionally declares a sampled server operation from a
	// narrow header. Trusted registration must supply a bounded, nonblocking,
	// concurrency-safe function that borrows bytes without retaining or changing
	// them. It runs only for an admitted observation before service enqueue; it
	// is not full request validation and must not alter cancellation policy.
	TraceOperationFor func([]byte) uint8 `json:"-"`
	// MaxPayload bounds accepted payload bytes for this service; zero means use the transport frame limit.
	MaxPayload int
	// RecycleExecContext enables Service-scoped execution context pooling for
	// explicitly audited synchronous handlers that never retain ctx after
	// returning. Contexts whose Done() channel is observed, or that race with
	// cancellation, timeout, service stop, or handler panic, are always retired
	// to GC instead of recycled. Leave false (the default) for any handler that
	// may pass ctx to asynchronous work outliving the handler return.
	RecycleExecContext bool
}

// Validate rejects service settings that would create unbounded or unusable work queues.
func (o ServiceOptions) Validate() error {
	if o.CancelRunning && o.CancelRunningFor != nil {
		return fmt.Errorf("%w: service cancellation policies are mutually exclusive", ErrInvalidConfig)
	}
	if o.Concurrency <= 0 {
		return fmt.Errorf("%w: service concurrency must be positive", ErrInvalidConfig)
	}
	if o.QueueSize <= 0 {
		return fmt.Errorf("%w: service queue size must be positive", ErrInvalidConfig)
	}
	if o.MaxQueueBytes <= 0 {
		return fmt.Errorf("%w: service max queue bytes must be positive", ErrInvalidConfig)
	}
	if o.MaxRetainedBytes < 0 {
		return fmt.Errorf("%w: service max retained bytes must be non-negative", ErrInvalidConfig)
	}
	if o.QueueTimeout < 0 {
		return fmt.Errorf("%w: service queue timeout must be non-negative", ErrInvalidConfig)
	}
	if o.Timeout < 0 {
		return fmt.Errorf("%w: service timeout must be non-negative", ErrInvalidConfig)
	}
	if o.MaxPayload < 0 {
		return fmt.Errorf("%w: service max payload must be non-negative", ErrInvalidConfig)
	}
	return nil
}

// RemoteError is a structured error returned by a remote service handler.
type RemoteError struct {
	// Code is a stable machine-readable remote error code.
	Code string
	// Message is the human-readable remote error detail.
	Message string
}

func (e RemoteError) Error() string {
	if e.Code == "" {
		return e.Message
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap preserves explicitly typed transport failures without classifying text.
func (e RemoteError) Unwrap() error {
	switch e.Code {
	case RemoteErrorCodeTimeout:
		return ErrTimeout
	case RemoteErrorCodeCanceled:
		return ErrCanceled
	case RemoteErrorCodeBusy:
		return ErrBusy
	case RemoteErrorCodeStopped:
		return ErrStopped
	default:
		return nil
	}
}

const (
	// RemoteErrorCodeGeneric identifies an unclassified remote handler error.
	RemoteErrorCodeGeneric = "remote_error"
	// RemoteErrorCodeServiceNotFound identifies an RPC service absent on the remote node.
	RemoteErrorCodeServiceNotFound = "service_not_found"
	// These codes preserve retry/cancellation identity across an RPC boundary.
	RemoteErrorCodeTimeout  = "timeout"
	RemoteErrorCodeCanceled = "canceled"
	RemoteErrorCodeBusy     = "busy"
	RemoteErrorCodeStopped  = "stopped"
)

var (
	ErrStopped         = errors.New("transport: stopped")
	ErrTimeout         = errors.New("transport: timeout")
	ErrCanceled        = errors.New("transport: canceled")
	ErrNodeNotFound    = errors.New("transport: node not found")
	ErrQueueFull       = errors.New("transport: queue full")
	ErrMsgTooLarge     = errors.New("transport: message too large")
	ErrInvalidFrame    = errors.New("transport: invalid frame")
	ErrInvalidPriority = errors.New("transport: invalid priority")
	ErrDialFailed      = errors.New("transport: dial failed")
	ErrBusy            = errors.New("transport: busy")
	ErrInvalidConfig   = errors.New("transport: invalid config")
)

// PooledBufferReleaser returns a pooled backing buffer once its OwnedBuffer is released.
type PooledBufferReleaser interface {
	ReleasePooledBuffer()
}

// PooledBufferState embeds generation-fenced ownership state inside a pooled slab
// object so repeated acquire/release cycles avoid heap allocations and ABA races.
type PooledBufferState struct {
	state ownedState
}

// Init binds the constant backing capacity and releaser once at slab creation.
func (s *PooledBufferState) Init(retainedBytes int, releaser PooledBufferReleaser) {
	s.state.retainedBytes = retainedBytes
	s.state.releaser = releaser
}

// Acquire activates the next odd generation for data and returns an OwnedBuffer
// without allocating. Callers must only invoke Acquire while the slab is idle in its pool.
func (s *PooledBufferState) Acquire(data []byte) OwnedBuffer {
	cur := s.state.gen.Load()
	next := cur + 1
	if next&1 == 0 {
		next++
	}
	if next == 0 {
		next = 1
	}
	s.state.gen.Store(next)
	return OwnedBuffer{
		state: &s.state,
		gen:   next,
		data:  data,
	}
}

type ownedState struct {
	// gen is odd while active and even after release; OwnedBuffer matches gen to
	// guard against double release and stale reads after pooled slab reuse.
	gen atomic.Uint64
	// retainedBytes includes pool capacity hidden from the payload slice.
	retainedBytes int
	release       func([]byte)
	releaser      PooledBufferReleaser
}

// OwnedBuffer carries payload bytes plus explicit release ownership.
type OwnedBuffer struct {
	state *ownedState
	gen   uint64
	data  []byte
}

// NewOwnedBuffer wraps caller-owned bytes with an optional release callback.
func NewOwnedBuffer(data []byte, release func([]byte)) OwnedBuffer {
	if release == nil {
		return OwnedBuffer{data: data}
	}
	return NewOwnedBufferWithCost(data, cap(data), release)
}

// NewOwnedBufferWithCost records the backing allocation retained by a pooled buffer.
// The cost cannot be smaller than the visible capacity. Payload capacity may be
// capped independently to prevent callers from writing beyond their owned bytes.
func NewOwnedBufferWithCost(data []byte, retainedBytes int, release func([]byte)) OwnedBuffer {
	if retainedBytes < cap(data) {
		retainedBytes = cap(data)
	}
	state := &ownedState{retainedBytes: retainedBytes, release: release}
	state.gen.Store(1)
	return OwnedBuffer{state: state, gen: 1, data: data}
}

// RetainedBytes returns the backing-byte admission cost, excluding object headers.
// Callers wrapping a subslice must retain ownership of its backing allocation.
func (b OwnedBuffer) RetainedBytes() int {
	if b.state == nil {
		return cap(b.data)
	}
	if b.state.gen.Load() != b.gen {
		return 0
	}
	return b.state.retainedBytes
}

// CopyOwnedBuffer copies bytes into a new owned buffer.
func CopyOwnedBuffer(data []byte) OwnedBuffer {
	copied := make([]byte, len(data))
	copy(copied, data)
	return NewOwnedBuffer(copied, nil)
}

// Bytes returns the current payload bytes.
func (b OwnedBuffer) Bytes() []byte {
	if b.state == nil {
		return b.data
	}
	if b.state.gen.Load() != b.gen {
		return nil
	}
	return b.data
}

// Len returns the payload length.
func (b OwnedBuffer) Len() int {
	return len(b.Bytes())
}

// Release releases the payload at most once.
func (b *OwnedBuffer) Release() {
	if b.state == nil {
		b.data = nil
		return
	}
	state := b.state
	if !state.gen.CompareAndSwap(b.gen, b.gen+1) {
		return
	}
	data := b.data
	b.data = nil
	if state.releaser != nil {
		state.releaser.ReleasePooledBuffer()
		return
	}
	if state.release != nil {
		state.release(data)
	}
}

// TakeSlice transfers ownership of a capacity-bounded subslice [start:end:end]
// to the returned OwnedBuffer and clears b so subsequent Release calls on b are
// no-ops.
func (b *OwnedBuffer) TakeSlice(start, end int) OwnedBuffer {
	data := b.Bytes()
	if start < 0 || end < start || end > len(data) {
		panic("transport: OwnedBuffer.TakeSlice out of bounds")
	}
	out := OwnedBuffer{
		state: b.state,
		gen:   b.gen,
		data:  data[start:end:end],
	}
	*b = OwnedBuffer{}
	return out
}

// EncodedRPCResponse holds a pooled transport-framed RPC OK response whose
// leading byte is already wire.ResponseOK. Only transport constructors produce
// a valid value so handlers cannot forge malformed response status headers.
type EncodedRPCResponse struct {
	buf   OwnedBuffer
	valid bool
}

// NewEncodedRPCResponse wraps a pre-framed response buffer produced by the
// transport slab pool.
func NewEncodedRPCResponse(buf OwnedBuffer) EncodedRPCResponse {
	return EncodedRPCResponse{buf: buf, valid: true}
}

// Valid reports whether r holds an active pre-framed response buffer.
func (r EncodedRPCResponse) Valid() bool { return r.valid }

// PayloadBytes returns the application payload bytes after the leading status byte.
func (r EncodedRPCResponse) PayloadBytes() []byte {
	if !r.valid {
		return nil
	}
	raw := r.buf.Bytes()
	if len(raw) <= 1 {
		return nil
	}
	return raw[1:]
}

// TakeBuffer transfers ownership of the underlying framed buffer and clears r.
func (r *EncodedRPCResponse) TakeBuffer() OwnedBuffer {
	if !r.valid {
		return OwnedBuffer{}
	}
	buf := r.buf
	*r = EncodedRPCResponse{}
	return buf
}

// Release returns the underlying pooled slab at most once.
func (r *EncodedRPCResponse) Release() {
	if !r.valid {
		return
	}
	r.buf.Release()
	*r = EncodedRPCResponse{}
}

// OwnedResponseHandler processes one inbound RPC request and may return a
// pre-framed pooled EncodedRPCResponse directly to avoid an extra copy on send.
type OwnedResponseHandler func(ctx context.Context, payload []byte) (EncodedRPCResponse, []byte, error)
