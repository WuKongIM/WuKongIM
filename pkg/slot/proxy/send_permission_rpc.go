package proxy

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sync"
	"time"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
	metafsm "github.com/WuKongIM/WuKongIM/pkg/slot/fsm"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

const sendPermissionRPCServiceID = clusternet.RPCNodeSendPermissions
const sendPermissionMaxBytes = 1 << 20

// Execution must cover the lifecycle workload's clustered arrivals as well as
// fresh quorum RTT: sixty-four envelopes introduce multiple serial wait waves.
// The node-wide limit remains finite at 128 envelopes / 512 Slot workers, with
// each request and reply capped at 1 MiB (256 MiB total wire payload in flight).
// Waiting retains its independent count, undecoded-byte and two-second bounds.
const sendPermissionMaxExecuting = 128
const sendPermissionMaxWaiting = 1024
const sendPermissionMaxWaitingBytes = 16 * sendPermissionMaxBytes
const sendPermissionMaxWait = 2 * time.Second

var ErrPermissionBusy = errors.New("permission read admission busy")

// SendPermissionFence carries Slot authority and the origin's diagnostic control
// revision. Hash Slot ownership is rederived for each read. RouteRevision is
// echoed exactly in the reply, but unrelated control commits do not change the
// authority required to serve a fresh read.
type SendPermissionFence struct {
	SlotID        uint64
	LeaderNodeID  uint64
	LeaderTerm    uint64
	ConfigEpoch   uint64
	RouteRevision uint64
}

// SendPermissionRoute is an aligned route from one immutable publication.
type SendPermissionRoute struct {
	Fence    SendPermissionFence
	HashSlot uint16
	Err      error
	// LocalAuthorityEpoch belongs to this receiver's immutable route publication.
	// It guards one local read against topology ABA and is never sent on the wire.
	LocalAuthorityEpoch uint64
}
type sendPermissionRouter interface {
	// SendPermissionRoutes returns owned rows from one immutable publication.
	SendPermissionRoutes([]string) []SendPermissionRoute
}

type sendPermissionRouterInto interface {
	SendPermissionRoutesInto([]SendPermissionRoute, []string) []SendPermissionRoute
}

func routeSendPermissionsInto(router sendPermissionRouter, dst []SendPermissionRoute, keys []string) []SendPermissionRoute {
	if fast, ok := router.(sendPermissionRouterInto); ok {
		return fast.SendPermissionRoutesInto(dst, keys)
	}
	return router.SendPermissionRoutes(keys)
}

func compareSendPermissionFence(a, b SendPermissionFence) int {
	if c := cmp.Compare(a.LeaderNodeID, b.LeaderNodeID); c != 0 {
		return c
	}
	if c := cmp.Compare(a.SlotID, b.SlotID); c != 0 {
		return c
	}
	if c := cmp.Compare(a.LeaderTerm, b.LeaderTerm); c != 0 {
		return c
	}
	if c := cmp.Compare(a.ConfigEpoch, b.ConfigEpoch); c != 0 {
		return c
	}
	return cmp.Compare(a.RouteRevision, b.RouteRevision)
}

type sendPermissionRead struct {
	Index    int
	HashSlot uint16
	Read     PermissionMetadataRead
}
type sendPermissionGroup struct {
	Fence SendPermissionFence
	Reads []sendPermissionRead
}
type sendPermissionRequest struct {
	Format int                   `json:"format"`
	Groups []sendPermissionGroup `json:"groups"`
}
type sendPermissionValue struct {
	Kind  PermissionMetadataReadKind
	Index int
	Fact  metadb.PermissionFact
}
type sendPermissionGroupReply struct {
	Fence   SendPermissionFence
	Status  string
	Results []sendPermissionValue
}
type sendPermissionReply struct {
	Error  string                     `json:"error,omitempty"`
	Format int                        `json:"format"`
	Groups []sendPermissionGroupReply `json:"groups"`
}

func permissionReadKey(q PermissionMetadataRead) (string, error) {
	switch q.Kind {
	case PermissionMetadataReadUserSendPolicy:
		if q.UID == "" || q.ChannelID != "" || q.ChannelType != 0 {
			return "", metadb.ErrInvalidArgument
		}
		return q.UID, nil
	case PermissionMetadataReadChannel, PermissionMetadataReadSubscriberContains, PermissionMetadataReadSubscriberHasAny, PermissionMetadataReadAgentGroupMember:
		if q.ChannelID == "" || q.ChannelType < 1 || q.ChannelType > 255 {
			return "", metadb.ErrInvalidArgument
		}
		if (q.Kind == PermissionMetadataReadSubscriberContains || q.Kind == PermissionMetadataReadAgentGroupMember) && q.UID == "" {
			return "", metadb.ErrInvalidArgument
		}
		if q.Kind == PermissionMetadataReadAgentGroupMember && q.ChannelType != metadb.ChannelTypeAgentGroup {
			return "", metadb.ErrInvalidArgument
		}
		return q.ChannelID, nil
	default:
		return "", metadb.ErrInvalidArgument
	}
}

// ApplySendBan forwards one entity-scoped mutation to Raft and returns the
// actual atomic result, never a speculative read-modify-write from the ingress.
func (s *Store) ApplySendBan(ctx context.Context, q metadb.SendBanMutation) (metadb.SendBanResult, error) {
	var out metadb.SendBanResult
	raw, err := metafsm.EncodeSendBanCommand(q)
	if err != nil {
		return out, err
	}
	key := q.UID
	if key == "" {
		key = q.ChannelID
	}
	data, err := proposeWithHashSlotResult(ctx, s.cluster, s.cluster.SlotForKey(key), hashSlotForKey(s.cluster, key), raw)
	if err != nil {
		return out, err
	}
	if string(data) == metafsm.ApplyResultHashSlotFenced || string(data) == metafsm.ApplyResultStaleMeta {
		return out, metadb.ErrStaleMeta
	}
	if err = json.Unmarshal(data, &out); err != nil {
		return out, err
	}
	if out.Status == "" {
		return out, metadb.ErrCorruptValue
	}
	return out, nil
}

// readSendPermissionMetadataBatch coalesces different Slots at the same leader
// into node-scoped envelopes. Successful facts are request-scoped only; each
// serving Slot establishes a fresh quorum/apply barrier and snapshot.
func (s *Store) readSendPermissionMetadataBatch(ctx context.Context, reads []PermissionMetadataRead) []PermissionMetadataReadResult {
	return s.readSendPermissionMetadataProgressInto(ctx, reads, nil, nil)
}

func (s *Store) readSendPermissionMetadataBatchInto(ctx context.Context, reads []PermissionMetadataRead, dst []PermissionMetadataReadResult) []PermissionMetadataReadResult {
	return s.readSendPermissionMetadataProgressInto(ctx, reads, dst, nil)
}

// readSendPermissionMetadataProgress publishes terminal facts after full envelope
// validation and the existing stale-route retry. Callbacks may run concurrently;
// return still joins every worker, including work unrelated to an early member.
const (
	sendPermScratchMaxCap        = 1024
	sendPermScratchFreelistSlots = 64
)

func sendPermPow2Cap(want, minCap, maxCap int) int {
	if want <= 0 {
		return 0
	}
	if want > maxCap {
		return want
	}
	n := minCap
	if n < 1 {
		n = 1
	}
	for n < want {
		n *= 2
	}
	if n > maxCap {
		return maxCap
	}
	return n
}

type routedSendPermissionRead struct {
	fence SendPermissionFence
	pos   int
	read  sendPermissionRead
}

type sendPermRouteScratch struct {
	published  []bool
	errs       []error
	results    []PermissionMetadataReadResult
	keys       []string
	pending    []int
	subset     []string
	routes     []SendPermissionRoute
	routed     []routedSendPermissionRead
	envelopes  []sendPermissionRequest
	groupsSlab []sendPermissionGroup
	readsSlab  []sendPermissionRead
	// Embedded multi-envelope worker arguments plus a once-bound execFn method
	// value avoid per-batch closure allocations in readSendPermissionMetadataProgressInto.
	execStore      *Store
	execCtx        context.Context
	execEnvelopes  []sendPermissionRequest
	execOut        []PermissionMetadataReadResult
	execErrs       []error
	execPublished  []bool
	execCompleted  func(int, PermissionMetadataReadResult)
	execAllowRetry bool
	execFn         func(int)
}

func newSendPermRouteScratch() *sendPermRouteScratch {
	sc := &sendPermRouteScratch{
		keys:       make([]string, 0, 16),
		pending:    make([]int, 0, 16),
		routes:     make([]SendPermissionRoute, 0, 16),
		routed:     make([]routedSendPermissionRead, 0, 16),
		envelopes:  make([]sendPermissionRequest, 0, 4),
		groupsSlab: make([]sendPermissionGroup, 0, 8),
		readsSlab:  make([]sendPermissionRead, 0, 16),
	}
	sc.execFn = sc.execEnvelope
	return sc
}

func (sc *sendPermRouteScratch) execEnvelope(i int) {
	sc.execStore.executeSendPermissionEnvelope(sc.execCtx, sc.execEnvelopes[i], sc.execOut, sc.execErrs, sc.execPublished, sc.execCompleted, sc.execAllowRetry)
}

func (s *Store) borrowSendPermRouteScratch() *sendPermRouteScratch {
	if s != nil {
		s.permissionRouteScratchMu.Lock()
		if n := len(s.permissionRouteScratchFree); n > 0 {
			sc := s.permissionRouteScratchFree[n-1]
			s.permissionRouteScratchFree[n-1] = nil
			s.permissionRouteScratchFree = s.permissionRouteScratchFree[:n-1]
			s.permissionRouteScratchMu.Unlock()
			return sc
		}
		s.permissionRouteScratchMu.Unlock()
	}
	return newSendPermRouteScratch()
}

func (s *Store) releaseSendPermRouteScratch(sc *sendPermRouteScratch) {
	if sc == nil {
		return
	}
	sc.execStore = nil
	sc.execCtx = nil
	sc.execEnvelopes = nil
	sc.execOut = nil
	sc.execErrs = nil
	sc.execPublished = nil
	sc.execCompleted = nil
	sc.execAllowRetry = false
	if cap(sc.published) > sendPermScratchMaxCap {
		sc.published = nil
	} else {
		clear(sc.published)
		sc.published = sc.published[:0]
	}
	if cap(sc.errs) > sendPermScratchMaxCap {
		sc.errs = nil
	} else {
		clear(sc.errs)
		sc.errs = sc.errs[:0]
	}
	if cap(sc.results) > sendPermScratchMaxCap {
		sc.results = nil
	} else {
		clear(sc.results)
		sc.results = sc.results[:0]
	}
	if cap(sc.keys) > sendPermScratchMaxCap {
		sc.keys = nil
	} else {
		clear(sc.keys)
		sc.keys = sc.keys[:0]
	}
	if cap(sc.pending) > sendPermScratchMaxCap {
		sc.pending = nil
	} else {
		sc.pending = sc.pending[:0]
	}
	if cap(sc.subset) > sendPermScratchMaxCap {
		sc.subset = nil
	} else {
		clear(sc.subset)
		sc.subset = sc.subset[:0]
	}
	if cap(sc.routes) > sendPermScratchMaxCap {
		sc.routes = nil
	} else {
		clear(sc.routes)
		sc.routes = sc.routes[:0]
	}
	if cap(sc.routed) > sendPermScratchMaxCap {
		sc.routed = nil
	} else {
		clear(sc.routed)
		sc.routed = sc.routed[:0]
	}
	if cap(sc.envelopes) > sendPermScratchMaxCap {
		sc.envelopes = nil
	} else {
		clear(sc.envelopes)
		sc.envelopes = sc.envelopes[:0]
	}
	if cap(sc.groupsSlab) > sendPermScratchMaxCap {
		sc.groupsSlab = nil
	} else {
		clear(sc.groupsSlab)
		sc.groupsSlab = sc.groupsSlab[:0]
	}
	if cap(sc.readsSlab) > sendPermScratchMaxCap {
		sc.readsSlab = nil
	} else {
		clear(sc.readsSlab)
		sc.readsSlab = sc.readsSlab[:0]
	}
	if s != nil {
		s.permissionRouteScratchMu.Lock()
		if !s.permissionRouteScratchClosed && len(s.permissionRouteScratchFree) < sendPermissionCohortMaxActive {
			s.permissionRouteScratchFree = append(s.permissionRouteScratchFree, sc)
		}
		s.permissionRouteScratchMu.Unlock()
	}
}

type sendPermEligibleGroup struct {
	groupIndex int
	slot       multiraft.SlotID
	keyStart   int
	baseline   []SendPermissionRoute
	readOffset int
}

type sendPermServeScratch struct {
	allKeys        []string
	groupKeyStarts []int
	preRoutes      []SendPermissionRoute
	postRoutes     []SendPermissionRoute
	eligible       []sendPermEligibleGroup
	ready          []sendPermEligibleGroup
	slots          []multiraft.SlotID
	barrierErrs    []error
	flatReads      []metadb.PermissionFactRead
	facts          []metadb.PermissionFact
	readyKeys      []string
}

var sendPermServeScratchPool = sync.Pool{
	New: func() any {
		return &sendPermServeScratch{
			allKeys:        make([]string, 0, 16),
			groupKeyStarts: make([]int, 0, 8),
			preRoutes:      make([]SendPermissionRoute, 0, 16),
			postRoutes:     make([]SendPermissionRoute, 0, 16),
			eligible:       make([]sendPermEligibleGroup, 0, 8),
			ready:          make([]sendPermEligibleGroup, 0, 8),
			slots:          make([]multiraft.SlotID, 0, 8),
			barrierErrs:    make([]error, 0, 8),
			flatReads:      make([]metadb.PermissionFactRead, 0, 16),
			facts:          make([]metadb.PermissionFact, 0, 16),
			readyKeys:      make([]string, 0, 16),
		}
	},
}

var sendPermServeScratchFreelist struct {
	mu    sync.Mutex
	items [sendPermScratchFreelistSlots]*sendPermServeScratch
	count int
}

func borrowSendPermServeScratch() *sendPermServeScratch {
	sendPermServeScratchFreelist.mu.Lock()
	if sendPermServeScratchFreelist.count > 0 {
		sendPermServeScratchFreelist.count--
		sc := sendPermServeScratchFreelist.items[sendPermServeScratchFreelist.count]
		sendPermServeScratchFreelist.items[sendPermServeScratchFreelist.count] = nil
		sendPermServeScratchFreelist.mu.Unlock()
		return sc
	}
	sendPermServeScratchFreelist.mu.Unlock()
	return sendPermServeScratchPool.Get().(*sendPermServeScratch)
}

func releaseSendPermServeScratch(sc *sendPermServeScratch) {
	if sc == nil {
		return
	}
	if cap(sc.allKeys) > sendPermScratchMaxCap {
		sc.allKeys = nil
	} else {
		clear(sc.allKeys)
		sc.allKeys = sc.allKeys[:0]
	}
	if cap(sc.groupKeyStarts) > sendPermScratchMaxCap {
		sc.groupKeyStarts = nil
	} else {
		sc.groupKeyStarts = sc.groupKeyStarts[:0]
	}
	if cap(sc.preRoutes) > sendPermScratchMaxCap {
		sc.preRoutes = nil
	} else {
		clear(sc.preRoutes)
		sc.preRoutes = sc.preRoutes[:0]
	}
	if cap(sc.postRoutes) > sendPermScratchMaxCap {
		sc.postRoutes = nil
	} else {
		clear(sc.postRoutes)
		sc.postRoutes = sc.postRoutes[:0]
	}
	if cap(sc.eligible) > sendPermScratchMaxCap {
		sc.eligible = nil
	} else {
		clear(sc.eligible)
		sc.eligible = sc.eligible[:0]
	}
	if cap(sc.ready) > sendPermScratchMaxCap {
		sc.ready = nil
	} else {
		clear(sc.ready)
		sc.ready = sc.ready[:0]
	}
	if cap(sc.slots) > sendPermScratchMaxCap {
		sc.slots = nil
	} else {
		sc.slots = sc.slots[:0]
	}
	if cap(sc.barrierErrs) > sendPermScratchMaxCap {
		sc.barrierErrs = nil
	} else {
		clear(sc.barrierErrs)
		sc.barrierErrs = sc.barrierErrs[:0]
	}
	if cap(sc.flatReads) > sendPermScratchMaxCap {
		sc.flatReads = nil
	} else {
		clear(sc.flatReads)
		sc.flatReads = sc.flatReads[:0]
	}
	if cap(sc.facts) > sendPermScratchMaxCap {
		sc.facts = nil
	} else {
		clear(sc.facts)
		sc.facts = sc.facts[:0]
	}
	if cap(sc.readyKeys) > sendPermScratchMaxCap {
		sc.readyKeys = nil
	} else {
		clear(sc.readyKeys)
		sc.readyKeys = sc.readyKeys[:0]
	}
	sendPermServeScratchFreelist.mu.Lock()
	if sendPermServeScratchFreelist.count < sendPermScratchFreelistSlots {
		sendPermServeScratchFreelist.items[sendPermServeScratchFreelist.count] = sc
		sendPermServeScratchFreelist.count++
		sendPermServeScratchFreelist.mu.Unlock()
		return
	}
	sendPermServeScratchFreelist.mu.Unlock()
	sendPermServeScratchPool.Put(sc)
}

func (s *Store) readSendPermissionMetadataProgress(ctx context.Context, reads []PermissionMetadataRead, completed func(int, PermissionMetadataReadResult)) []PermissionMetadataReadResult {
	return s.readSendPermissionMetadataProgressInto(ctx, reads, nil, completed)
}

func setSendPermissionItemError(
	out []PermissionMetadataReadResult,
	errs []error,
	index int,
	err error,
) {
	if errs != nil {
		errs[index] = err
		return
	}
	out[index].Err = err
}

func publishSendPermissionError(
	errs []error,
	published []bool,
	completed func(int, PermissionMetadataReadResult),
	index int,
	retry bool,
) {
	if completed == nil || published[index] {
		return
	}
	err := errs[index]
	if retry && errors.Is(err, ErrReadStaleRoute) {
		return
	}
	// Each index belongs to one worker per attempt; attempts join before
	// retry. The final fallback below runs only after those workers join.
	published[index] = true
	completed(index, PermissionMetadataReadResult{Err: err})
}

func (s *Store) executeSendPermissionEnvelope(
	ctx context.Context,
	q sendPermissionRequest,
	out []PermissionMetadataReadResult,
	errs []error,
	published []bool,
	completed func(int, PermissionMetadataReadResult),
	allowRetry bool,
) {
	replyScratch := borrowSendPermReplyDecodeScratch()
	defer releaseSendPermReplyDecodeScratch(replyScratch)
	reply, err := s.callSendPermissionInto(ctx, q, replyScratch)
	if err == nil {
		err = validateSendPermissionReply(q, reply)
	}
	if err != nil {
		for _, g := range q.Groups {
			for _, r := range g.Reads {
				setSendPermissionItemError(out, errs, r.Index, err)
				publishSendPermissionError(errs, published, completed, r.Index, allowRetry)
			}
		}
		return
	}
	for j, g := range reply.Groups {
		var groupErr error
		switch g.Status {
		case "ok":
		case "stale_route":
			groupErr = ErrReadStaleRoute
		case "busy":
			groupErr = ErrPermissionBusy
		default:
			groupErr = errNoLeader
		}
		for k, r := range q.Groups[j].Reads {
			if groupErr != nil {
				setSendPermissionItemError(out, errs, r.Index, groupErr)
				publishSendPermissionError(errs, published, completed, r.Index, allowRetry)
				continue
			}
			fact := g.Results[k].Fact
			res := PermissionMetadataReadResult{PersonDirectoryFence: fact.PersonDirectoryFence, Channel: fact.Channel, AgentMember: fact.AgentMember, Found: fact.Found, Value: fact.Value, UserPolicy: fact.UserPolicy}
			if errs != nil {
				errs[r.Index] = nil
				if !published[r.Index] {
					published[r.Index] = true
					completed(r.Index, res)
				}
			} else {
				out[r.Index] = res
			}
		}
	}
}

func (s *Store) readSendPermissionMetadataProgressInto(ctx context.Context, reads []PermissionMetadataRead, dst []PermissionMetadataReadResult, completed func(int, PermissionMetadataReadResult)) []PermissionMetadataReadResult {
	sc := s.borrowSendPermRouteScratch()
	defer s.releaseSendPermRouteScratch(sc)
	var (
		out       []PermissionMetadataReadResult
		errs      []error
		published []bool
	)
	if completed != nil {
		// Callback callers (runSendPermissionCohort) consume full facts via
		// completed immediately and discard the return value; track only 16B/item
		// retry errors in sc.errs instead of allocating a ~450B/item result slice.
		if cap(sc.errs) < len(reads) {
			sc.errs = make([]error, len(reads), sendPermPow2Cap(len(reads), 16, sendPermScratchMaxCap))
		} else {
			sc.errs = sc.errs[:len(reads)]
			clear(sc.errs)
		}
		errs = sc.errs
		if cap(sc.published) < len(reads) {
			sc.published = make([]bool, len(reads), sendPermPow2Cap(len(reads), 16, sendPermScratchMaxCap))
		} else {
			sc.published = sc.published[:len(reads)]
			clear(sc.published)
		}
		published = sc.published
		defer func() {
			for i := range errs {
				publishSendPermissionError(errs, published, completed, i, false)
			}
		}()
	} else if cap(dst) >= len(reads) {
		out = dst[:len(reads)]
		clear(out)
	} else {
		out = make([]PermissionMetadataReadResult, len(reads))
	}
	if len(reads) == 0 {
		if completed != nil {
			return nil
		}
		return out
	}
	if s == nil || s.cluster == nil || s.db == nil || len(reads) > permissionBatchMaxReads {
		if errs != nil {
			for i := range errs {
				errs[i] = metadb.ErrInvalidArgument
			}
			return nil
		}
		return permissionMetadataErrorResults(out, metadb.ErrInvalidArgument)
	}
	router, ok := s.cluster.(sendPermissionRouter)
	if !ok {
		if errs != nil {
			for i := range errs {
				errs[i] = ErrReadStaleRoute
			}
			return nil
		}
		return permissionMetadataErrorResults(out, ErrReadStaleRoute)
	}
	if cap(sc.keys) < len(reads) {
		sc.keys = make([]string, len(reads), sendPermPow2Cap(len(reads), 16, sendPermScratchMaxCap))
	} else {
		sc.keys = sc.keys[:len(reads)]
	}
	keys := sc.keys
	if cap(sc.pending) < len(reads) {
		sc.pending = make([]int, 0, sendPermPow2Cap(len(reads), 16, sendPermScratchMaxCap))
	} else {
		sc.pending = sc.pending[:0]
	}
	pending := sc.pending
	for i, q := range reads {
		key, err := permissionReadKey(q)
		keys[i] = key
		if err != nil {
			setSendPermissionItemError(out, errs, i, err)
			publishSendPermissionError(errs, published, completed, i, false)
		} else {
			pending = append(pending, i)
		}
	}
	sc.pending = pending
	for attempt := 0; attempt < 2 && len(pending) > 0; attempt++ {
		if err := ctx.Err(); err != nil {
			for _, i := range pending {
				setSendPermissionItemError(out, errs, i, err)
			}
			break
		}
		routeStarted := s.permissionStart()
		var subset []string
		if attempt == 0 && len(pending) == len(reads) {
			subset = keys
		} else {
			if cap(sc.subset) < len(pending) {
				sc.subset = make([]string, len(pending), sendPermPow2Cap(len(pending), 16, sendPermScratchMaxCap))
			} else {
				sc.subset = sc.subset[:len(pending)]
			}
			subset = sc.subset
			for i, index := range pending {
				subset[i] = keys[index]
			}
		}
		routes := routeSendPermissionsInto(router, sc.routes[:0], subset)
		sc.routes = routes
		if len(routes) != len(pending) {
			for _, i := range pending {
				setSendPermissionItemError(out, errs, i, metadb.ErrCorruptValue)
			}
			break
		}
		var routed []routedSendPermissionRead
		if cap(sc.routed) >= len(pending) {
			routed = sc.routed[:0]
		} else {
			routed = make([]routedSendPermissionRead, 0, sendPermPow2Cap(len(pending), 16, sendPermScratchMaxCap))
		}
		for j, i := range pending {
			r := routes[j]
			if r.Err != nil {
				setSendPermissionItemError(out, errs, i, r.Err)
				publishSendPermissionError(errs, published, completed, i, attempt == 0)
				continue
			}
			if r.Fence.SlotID == 0 || r.Fence.LeaderNodeID == 0 {
				setSendPermissionItemError(out, errs, i, ErrReadStaleRoute)
				publishSendPermissionError(errs, published, completed, i, attempt == 0)
				continue
			}
			routed = append(routed, routedSendPermissionRead{
				fence: r.Fence,
				pos:   j,
				read:  sendPermissionRead{Index: i, HashSlot: r.HashSlot, Read: reads[i]},
			})
		}
		sc.routed = routed
		if len(routed) > 1 {
			slices.SortFunc(routed, func(a, b routedSendPermissionRead) int {
				if c := compareSendPermissionFence(a.fence, b.fence); c != 0 {
					return c
				}
				return cmp.Compare(a.pos, b.pos)
			})
		}
		envelopes := sc.envelopes[:0]
		var readsSlab []sendPermissionRead
		if cap(sc.readsSlab) >= len(routed) {
			readsSlab = sc.readsSlab[:0]
		} else {
			readsSlab = make([]sendPermissionRead, 0, sendPermPow2Cap(len(routed), 16, sendPermScratchMaxCap))
		}
		groupsSlab := sc.groupsSlab[:0]
		var (
			curGroupStart int
			curGroupCount int
			node          uint64
			estimated     = 128
		)
		flush := func() {
			if curGroupCount > 0 {
				envelopes = append(envelopes, sendPermissionRequest{
					Format: 1,
					Groups: groupsSlab[curGroupStart : curGroupStart+curGroupCount : curGroupStart+curGroupCount],
				})
				curGroupStart += curGroupCount
				curGroupCount = 0
			}
			estimated = 128
		}
		for i := 0; i < len(routed); {
			f := routed[i].fence
			if node != f.LeaderNodeID {
				flush()
				node = f.LeaderNodeID
			}
			for i < len(routed) && routed[i].fence == f {
				read := routed[i].read
				i++
				// Reserve reply bytes as well as request bytes before allocating an envelope
				// without reflection-marshaling every read item to throwaway JSON.
				cost := 2*estimateSendPermissionReadJSONBytes(read) + 1024
				if cost > sendPermissionMaxBytes/2 {
					setSendPermissionItemError(out, errs, read.Index, metadb.ErrInvalidArgument)
					publishSendPermissionError(errs, published, completed, read.Index, false)
					continue
				}
				if estimated+cost > sendPermissionMaxBytes/2 {
					flush()
				}
				if curGroupCount == 0 || groupsSlab[curGroupStart+curGroupCount-1].Fence != f {
					startIdx := len(readsSlab)
					groupsSlab = append(groupsSlab, sendPermissionGroup{
						Fence: f,
						Reads: readsSlab[startIdx:startIdx],
					})
					curGroupCount++
					estimated += 256
				}
				readsSlab = append(readsSlab, read)
				g := &groupsSlab[curGroupStart+curGroupCount-1]
				g.Reads = readsSlab[len(readsSlab)-len(g.Reads)-1 : len(readsSlab) : len(readsSlab)]
				estimated += cost
			}
		}
		flush()
		sc.envelopes = envelopes
		sc.readsSlab = readsSlab
		sc.groupsSlab = groupsSlab
		s.permissionStage("route", "ok", routeStarted)
		if len(envelopes) == 1 {
			s.executeSendPermissionEnvelope(ctx, envelopes[0], out, errs, published, completed, attempt == 0)
		} else if len(envelopes) > 1 {
			sc.execStore = s
			sc.execCtx = ctx
			sc.execEnvelopes = envelopes
			sc.execOut = out
			sc.execErrs = errs
			sc.execPublished = published
			sc.execCompleted = completed
			sc.execAllowRetry = attempt == 0
			s.runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotPermissionBatch, len(envelopes), sc.execFn)
			sc.execStore = nil
			sc.execCtx = nil
			sc.execEnvelopes = nil
			sc.execOut = nil
			sc.execErrs = nil
			sc.execPublished = nil
			sc.execCompleted = nil
		}
		retry := pending[:0]
		for _, i := range pending {
			var itemErr error
			if errs != nil {
				itemErr = errs[i]
			} else {
				itemErr = out[i].Err
			}
			if errors.Is(itemErr, ErrReadStaleRoute) {
				retry = append(retry, i)
			}
		}
		pending = retry
	}
	if completed != nil {
		return nil
	}
	return out
}

func validateSendPermissionReply(q sendPermissionRequest, r sendPermissionReply) error {
	if r.Error != "" {
		if r.Format == 1 && r.Error == "busy" && len(r.Groups) == 0 {
			return ErrPermissionBusy
		}
		return metadb.ErrCorruptValue
	}
	if r.Format != 1 || len(q.Groups) != len(r.Groups) {
		return metadb.ErrCorruptValue
	}
	for i, g := range q.Groups {
		got := r.Groups[i]
		if got.Fence != g.Fence {
			return metadb.ErrCorruptValue
		}
		if got.Status != "ok" {
			if got.Status != "stale_route" && got.Status != "unavailable" && got.Status != "busy" {
				return metadb.ErrCorruptValue
			}
			if len(got.Results) != 0 {
				return metadb.ErrCorruptValue
			}
			continue
		}
		if len(g.Reads) != len(got.Results) {
			return metadb.ErrCorruptValue
		}
		for j, read := range g.Reads {
			if got.Results[j].Index != read.Index || got.Results[j].Kind != read.Read.Kind || !validSendPermissionFact(read.Read, got.Results[j].Fact) {
				return metadb.ErrCorruptValue
			}
		}
	}
	return nil
}

func (s *Store) callSendPermission(ctx context.Context, q sendPermissionRequest) (reply sendPermissionReply, err error) {
	return s.callSendPermissionInto(ctx, q, nil)
}

const sendPermissionBinaryFallbackCooldown = 30 * time.Second

func (s *Store) useSendPermissionBinary(peer multiraft.NodeID) bool {
	if !s.sendPermissionBinaryEnabled {
		return false
	}
	if !s.sendPermissionBinaryHasUnsupported.Load() {
		return true
	}
	s.sendPermissionBinaryMu.Lock()
	until, ok := s.sendPermissionBinaryUnsupported[peer]
	if !ok {
		s.sendPermissionBinaryMu.Unlock()
		return true
	}
	if time.Now().Before(until) {
		s.sendPermissionBinaryMu.Unlock()
		return false
	}
	delete(s.sendPermissionBinaryUnsupported, peer)
	if len(s.sendPermissionBinaryUnsupported) == 0 {
		s.sendPermissionBinaryHasUnsupported.Store(false)
	}
	s.sendPermissionBinaryMu.Unlock()
	return true
}

func (s *Store) markSendPermissionBinaryUnsupported(peer multiraft.NodeID) {
	cooldown := s.sendPermissionBinaryCooldown
	if cooldown <= 0 {
		cooldown = sendPermissionBinaryFallbackCooldown
	}
	until := time.Now().Add(cooldown)
	s.sendPermissionBinaryMu.Lock()
	if s.sendPermissionBinaryUnsupported == nil {
		s.sendPermissionBinaryUnsupported = make(map[multiraft.NodeID]time.Time, 4)
	}
	s.sendPermissionBinaryUnsupported[peer] = until
	s.sendPermissionBinaryHasUnsupported.Store(true)
	s.sendPermissionBinaryMu.Unlock()
}

func (s *Store) callSendPermissionInto(ctx context.Context, q sendPermissionRequest, scratch *sendPermReplyDecodeScratch) (reply sendPermissionReply, err error) {
	peer := multiraft.NodeID(q.Groups[0].Fence.LeaderNodeID)
	if s.cluster.IsLocal(peer) {
		s.permissionCount("local_envelopes", 1)
		return s.serveSendPermissionsInto(ctx, q, scratch)
	}
	started := s.permissionStart()
	var attempts sendtrace.PermissionAttempts
	invoked := false
	defer func() {
		duration := s.permissionStage("rpc", sendPermissionErrorClass(err), started)
		if invoked {
			attempts.RecordRPCEnvelope(started, duration, sendtrace.Result(rpctrace.ResultFor(err)))
		}
	}()
	baseCtx := ctx
	// Each physical envelope gets its own passive capture on the existing owner.
	// Shared originals receive a detached identity only after this call returns.
	attempts.AddContext(baseCtx)
	var capture *rpctrace.TerminalCapture
	if attempts.Enabled() {
		defer func() {
			if capture != nil {
				if ref, ok := sendtrace.RPCReferenceValueForTerminal(capture.Snapshot()); ok {
					attempts.RecordRPC(ref)
				}
			}
		}()
	}

	countedEnvelope := false
	if s.useSendPermissionBinary(peer) {
		rb, dst := transport.AcquireRPCRequestBuffer(estimateSendPermissionRequestBinaryBytes(q))
		encoded, encErr := appendSendPermissionRequestBinary(dst, q)
		if encErr != nil || len(encoded) > sendPermissionMaxBytes {
			rb.Release()
			return sendPermissionReply{}, metadb.ErrInvalidArgument
		}
		reqLen := len(encoded)
		reqBuf := rb.Finalize(encoded)
		s.permissionCount("node_envelopes", 1)
		countedEnvelope = true
		s.permissionCount("request_bytes", reqLen)
		callCtx := baseCtx
		if attempts.Enabled() {
			callCtx, capture = rpctrace.WithPassiveTerminalCapture(baseCtx)
		}
		invoked = true
		respBuf, callErr := callSlotRPCServiceOwnedBuffer(callCtx, s.cluster, peer, 0, sendPermissionBinaryRPCServiceID, reqBuf)
		if callErr == nil {
			defer respBuf.Release()
			body := respBuf.Bytes()
			s.permissionCount("response_bytes", len(body))
			var out sendPermissionReply
			if scratch != nil {
				scratch.groups, scratch.values, err = decodeSendPermissionReplyBinaryInto(body, &out, scratch.groups, scratch.values)
			} else {
				err = decodeSendPermissionReplyBinary(body, &out)
			}
			if err != nil {
				return out, err
			}
			return out, nil
		}
		if !errors.Is(callErr, clusternet.ErrServiceNotFound) {
			return sendPermissionReply{}, callErr
		}
		s.markSendPermissionBinaryUnsupported(peer)
	}

	rb, dst := transport.AcquireRPCRequestBuffer(estimateSendPermissionRequestJSONBytes(q))
	encoded, err := appendSendPermissionRequestJSON(dst, q)
	if err != nil || len(encoded) > sendPermissionMaxBytes {
		rb.Release()
		return sendPermissionReply{}, metadb.ErrInvalidArgument
	}
	reqLen := len(encoded)
	reqBuf := rb.Finalize(encoded)
	if !countedEnvelope {
		s.permissionCount("node_envelopes", 1)
	}
	s.permissionCount("request_bytes", reqLen)
	callCtx := baseCtx
	if attempts.Enabled() {
		callCtx, capture = rpctrace.WithPassiveTerminalCapture(baseCtx)
	}
	invoked = true
	respBuf, err := callSlotRPCServiceOwnedBuffer(callCtx, s.cluster, peer, 0, sendPermissionRPCServiceID, reqBuf)
	if err != nil {
		return sendPermissionReply{}, err
	}
	defer respBuf.Release()
	body := respBuf.Bytes()
	s.permissionCount("response_bytes", len(body))
	var out sendPermissionReply
	if scratch != nil {
		scratch.groups, scratch.values, err = decodeSendPermissionReplyJSONInto(body, &out, scratch.groups, scratch.values)
	} else {
		err = decodeSendPermissionReplyJSON(body, &out)
	}
	if err != nil {
		return out, err
	}
	return out, nil
}
func decodeSendPermissionJSON(raw []byte, out any) error {
	if len(raw) > sendPermissionMaxBytes {
		return metadb.ErrInvalidArgument
	}
	switch v := out.(type) {
	case *sendPermissionRequest:
		return decodeSendPermissionRequestJSON(raw, v)
	case *sendPermissionReply:
		return decodeSendPermissionReplyJSON(raw, v)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return metadb.ErrInvalidArgument
	}
	if d.Decode(new(any)) != io.EOF {
		return metadb.ErrInvalidArgument
	}
	return nil
}

const sendPermissionBusyReplyJSON = `{"format":1,"error":"busy","groups":[]}`

func (s *Store) handleSendPermissionRPC(ctx context.Context, raw []byte) ([]byte, error) {
	// Bound concurrent decoding as well as barrier/snapshot work. Each admitted
	// wire envelope is limited to 1 MiB before any JSON allocation.
	if len(raw) > sendPermissionMaxBytes {
		return nil, metadb.ErrInvalidArgument
	}
	err := s.acquireSendPermissionEnvelopePermit(ctx, len(raw))
	if errors.Is(err, ErrPermissionBusy) {
		return []byte(sendPermissionBusyReplyJSON), nil
	}
	if err != nil {
		return nil, err
	}
	defer s.releaseSendPermissionEnvelope()
	reqScratch := borrowSendPermReqDecodeScratch()
	defer releaseSendPermReqDecodeScratch(reqScratch)
	var q sendPermissionRequest
	reqScratch.groups, reqScratch.reads, err = decodeSendPermissionRequestJSONInto(raw, &q, reqScratch.groups, reqScratch.reads)
	if err != nil {
		return nil, err
	}
	replyScratch := borrowSendPermReplyDecodeScratch()
	defer releaseSendPermReplyDecodeScratch(replyScratch)
	r, err := s.serveAdmittedSendPermissionsInto(ctx, q, replyScratch)
	if err != nil {
		return nil, err
	}
	body, err := encodeSendPermissionReplyJSON(r)
	if err != nil {
		return nil, err
	}
	if len(body) > sendPermissionMaxBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return body, nil
}

func (s *Store) handleSendPermissionRPCOwned(ctx context.Context, raw []byte) (transport.EncodedRPCResponse, []byte, error) {
	if len(raw) > sendPermissionMaxBytes {
		return transport.EncodedRPCResponse{}, nil, metadb.ErrInvalidArgument
	}
	err := s.acquireSendPermissionEnvelopePermit(ctx, len(raw))
	if errors.Is(err, ErrPermissionBusy) {
		rb, dst := transport.AcquireRPCResponseBuffer(len(sendPermissionBusyReplyJSON))
		encoded := append(dst, sendPermissionBusyReplyJSON...)
		if enc, finalized := rb.TryFinalize(encoded); finalized {
			return enc, nil, nil
		}
		return transport.EncodedRPCResponse{}, encoded, nil
	}
	if err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	defer s.releaseSendPermissionEnvelope()
	reqScratch := borrowSendPermReqDecodeScratch()
	defer releaseSendPermReqDecodeScratch(reqScratch)
	var q sendPermissionRequest
	reqScratch.groups, reqScratch.reads, err = decodeSendPermissionRequestJSONInto(raw, &q, reqScratch.groups, reqScratch.reads)
	if err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	replyScratch := borrowSendPermReplyDecodeScratch()
	defer releaseSendPermReplyDecodeScratch(replyScratch)
	r, err := s.serveAdmittedSendPermissionsInto(ctx, q, replyScratch)
	if err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	rb, dst := transport.AcquireRPCResponseBuffer(estimateSendPermissionReplyJSONBytes(r))
	encoded, err := appendSendPermissionReplyJSON(dst, r)
	if err != nil {
		rb.Release()
		return transport.EncodedRPCResponse{}, nil, err
	}
	if len(encoded) > sendPermissionMaxBytes {
		rb.Release()
		return transport.EncodedRPCResponse{}, nil, metadb.ErrInvalidArgument
	}
	if enc, finalized := rb.TryFinalize(encoded); finalized {
		return enc, nil, nil
	}
	return transport.EncodedRPCResponse{}, encoded, nil
}

func (s *Store) handleSendPermissionBinaryRPC(ctx context.Context, raw []byte) ([]byte, error) {
	if len(raw) > sendPermissionMaxBytes {
		return nil, metadb.ErrInvalidArgument
	}
	err := s.acquireSendPermissionEnvelopePermit(ctx, len(raw))
	if errors.Is(err, ErrPermissionBusy) {
		return append([]byte(nil), sendPermissionBusyReplyBinary...), nil
	}
	if err != nil {
		return nil, err
	}
	defer s.releaseSendPermissionEnvelope()
	reqScratch := borrowSendPermReqDecodeScratch()
	defer releaseSendPermReqDecodeScratch(reqScratch)
	var q sendPermissionRequest
	reqScratch.groups, reqScratch.reads, err = decodeSendPermissionRequestBinaryInto(raw, &q, reqScratch.groups, reqScratch.reads)
	if err != nil {
		return nil, err
	}
	replyScratch := borrowSendPermReplyDecodeScratch()
	defer releaseSendPermReplyDecodeScratch(replyScratch)
	r, err := s.serveAdmittedSendPermissionsInto(ctx, q, replyScratch)
	if err != nil {
		return nil, err
	}
	body, err := encodeSendPermissionReplyBinary(r)
	if err != nil {
		return nil, err
	}
	if len(body) > sendPermissionMaxBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return body, nil
}

func (s *Store) handleSendPermissionBinaryRPCOwned(ctx context.Context, raw []byte) (transport.EncodedRPCResponse, []byte, error) {
	if len(raw) > sendPermissionMaxBytes {
		return transport.EncodedRPCResponse{}, nil, metadb.ErrInvalidArgument
	}
	err := s.acquireSendPermissionEnvelopePermit(ctx, len(raw))
	if errors.Is(err, ErrPermissionBusy) {
		rb, dst := transport.AcquireRPCResponseBuffer(len(sendPermissionBusyReplyBinary))
		encoded := append(dst, sendPermissionBusyReplyBinary...)
		if enc, finalized := rb.TryFinalize(encoded); finalized {
			return enc, nil, nil
		}
		return transport.EncodedRPCResponse{}, encoded, nil
	}
	if err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	defer s.releaseSendPermissionEnvelope()
	reqScratch := borrowSendPermReqDecodeScratch()
	defer releaseSendPermReqDecodeScratch(reqScratch)
	var q sendPermissionRequest
	reqScratch.groups, reqScratch.reads, err = decodeSendPermissionRequestBinaryInto(raw, &q, reqScratch.groups, reqScratch.reads)
	if err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	replyScratch := borrowSendPermReplyDecodeScratch()
	defer releaseSendPermReplyDecodeScratch(replyScratch)
	r, err := s.serveAdmittedSendPermissionsInto(ctx, q, replyScratch)
	if err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	rb, dst := transport.AcquireRPCResponseBuffer(estimateSendPermissionReplyBinaryBytes(r))
	encoded, err := appendSendPermissionReplyBinary(dst, r)
	if err != nil {
		rb.Release()
		return transport.EncodedRPCResponse{}, nil, err
	}
	if len(encoded) > sendPermissionMaxBytes {
		rb.Release()
		return transport.EncodedRPCResponse{}, nil, metadb.ErrInvalidArgument
	}
	if enc, finalized := rb.TryFinalize(encoded); finalized {
		return enc, nil, nil
	}
	return transport.EncodedRPCResponse{}, encoded, nil
}

// acquireSendPermissionEnvelope bounds decoding and execution for remote and
// local envelopes together. Waiting is separately bounded by count, retained
// bytes and time; queued work cannot decode or establish a read barrier until
// it owns a permit. waitBytes is the undecoded size a remote envelope keeps
// while queued; local callers pass zero because their request is already owned.
func (s *Store) acquireSendPermissionEnvelope(ctx context.Context, waitBytes int) (func(), error) {
	if err := s.acquireSendPermissionEnvelopePermit(ctx, waitBytes); err != nil {
		return nil, err
	}
	return s.releaseSendPermissionEnvelope, nil
}

func (s *Store) releaseSendPermissionEnvelope() {
	s.permissionInflight.Add(-1)
	if s.permissionObserver != nil {
		s.permissionObserver.ObserveSendPermissionInflight(-1)
	}
	s.releaseSendPermissionPermit()
}

func (s *Store) acquireSendPermissionEnvelopePermit(ctx context.Context, waitBytes int) error {
	started := s.permissionStart()
	admission := rpctrace.Begin(ctx, rpctrace.StagePermissionAdmission)
	fail := func(err error) error {
		result := rpctrace.ResultFor(err)
		if errors.Is(err, ErrPermissionBusy) {
			result = rpctrace.ResultBusy
		}
		admission.End(result)
		s.permissionStage("admission", sendPermissionErrorClass(err), started)
		return err
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	s.permissionGateMu.Lock()
	if s.permissionExecuting < sendPermissionMaxExecuting {
		s.permissionExecuting++
		s.permissionGateMu.Unlock()
	} else {
		if len(s.permissionWaiters) == sendPermissionMaxWaiting ||
			s.permissionWaitingBytes+waitBytes > sendPermissionMaxWaitingBytes {
			s.permissionGateMu.Unlock()
			return fail(ErrPermissionBusy)
		}
		waiter := &sendPermissionWaiter{ready: make(chan struct{}), bytes: waitBytes}
		s.permissionWaiters = append(s.permissionWaiters, waiter)
		s.permissionWaitingBytes += waitBytes
		s.permissionWaiting.Add(1)
		timer := time.NewTimer(sendPermissionMaxWait)
		s.permissionGateMu.Unlock()
		var err error
		select {
		case <-waiter.ready:
		case <-ctx.Done():
			err = ctx.Err()
		case <-timer.C:
			err = ErrPermissionBusy
		}
		timer.Stop()
		if err != nil {
			s.permissionGateMu.Lock()
			if waiter.granted {
				// Assignment won the race with cancellation/timeout. Return its
				// reserved execution position without decoding or reading facts.
				s.releaseSendPermissionPermitLocked()
			} else {
				for i, queued := range s.permissionWaiters {
					if queued == waiter {
						s.removeSendPermissionWaiterLocked(i)
						break
					}
				}
			}
			s.permissionGateMu.Unlock()
			return fail(err)
		}
	}
	// A cancellation racing with a free permit must return that permit without
	// decoding or beginning a new authority read.
	if err := ctx.Err(); err != nil {
		s.releaseSendPermissionPermit()
		return fail(err)
	}
	s.permissionInflight.Add(1)
	admission.End(rpctrace.ResultOK)
	s.permissionStage("admission", "ok", started)
	if s.permissionObserver != nil {
		s.permissionObserver.ObserveSendPermissionInflight(1)
	}
	return nil
}

// sendPermissionWaiter owns one bounded queue position until it is removed or
// assigned a permit. granted is protected by permissionGateMu.
type sendPermissionWaiter struct {
	ready   chan struct{}
	granted bool
	// bytes is the queued wire size charged to permissionWaitingBytes.
	bytes int
}

// removeSendPermissionWaiterLocked releases a queue position and its bytes
// before waking its owner. The queue is bounded by sendPermissionMaxWaiting and
// retains no removed pointers.
func (s *Store) removeSendPermissionWaiterLocked(index int) {
	s.permissionWaitingBytes -= s.permissionWaiters[index].bytes
	copy(s.permissionWaiters[index:], s.permissionWaiters[index+1:])
	last := len(s.permissionWaiters) - 1
	s.permissionWaiters[last] = nil
	s.permissionWaiters = s.permissionWaiters[:last]
	s.permissionWaiting.Add(-1)
}

func (s *Store) releaseSendPermissionPermit() {
	s.permissionGateMu.Lock()
	s.releaseSendPermissionPermitLocked()
	s.permissionGateMu.Unlock()
}

// releaseSendPermissionPermitLocked transfers an execution position directly to
// the oldest waiter, or frees it when none remain. New arrivals cannot observe a
// transferred permit still consuming a waiting position.
func (s *Store) releaseSendPermissionPermitLocked() {
	if len(s.permissionWaiters) == 0 {
		s.permissionExecuting--
		return
	}
	waiter := s.permissionWaiters[0]
	s.removeSendPermissionWaiterLocked(0)
	waiter.granted = true
	close(waiter.ready)
}

func (s *Store) serveSendPermissions(ctx context.Context, q sendPermissionRequest) (sendPermissionReply, error) {
	return s.serveSendPermissionsInto(ctx, q, nil)
}

func (s *Store) serveSendPermissionsInto(ctx context.Context, q sendPermissionRequest, replyScratch *sendPermReplyDecodeScratch) (sendPermissionReply, error) {
	if err := s.acquireSendPermissionEnvelopePermit(ctx, 0); err != nil {
		return sendPermissionReply{}, err
	}
	defer s.releaseSendPermissionEnvelope()
	return s.serveAdmittedSendPermissionsInto(ctx, q, replyScratch)
}

func (s *Store) serveAdmittedSendPermissions(ctx context.Context, q sendPermissionRequest) (sendPermissionReply, error) {
	return s.serveAdmittedSendPermissionsInto(ctx, q, nil)
}

func (s *Store) serveAdmittedSendPermissionsInto(ctx context.Context, q sendPermissionRequest, replyScratch *sendPermReplyDecodeScratch) (sendPermissionReply, error) {
	authority := rpctrace.Begin(ctx, rpctrace.StagePermissionAuthority)
	result := rpctrace.ResultError
	defer func() {
		if err := ctx.Err(); err != nil {
			result = rpctrace.ResultFor(err)
		}
		authority.End(result)
	}()
	out := sendPermissionReply{Format: 1}
	if q.Format != 1 || len(q.Groups) == 0 || len(q.Groups) > permissionBatchMaxReads {
		return out, metadb.ErrInvalidArgument
	}
	var seen [permissionBatchMaxReads / 64]uint64
	total := 0
	for _, g := range q.Groups {
		if len(g.Reads) == 0 {
			return out, metadb.ErrInvalidArgument
		}
		total += len(g.Reads)
		if total > permissionBatchMaxReads {
			return out, metadb.ErrInvalidArgument
		}
		for _, r := range g.Reads {
			if r.Index < 0 || r.Index >= permissionBatchMaxReads {
				return out, metadb.ErrInvalidArgument
			}
			word := r.Index / 64
			bit := uint64(1) << (r.Index % 64)
			if seen[word]&bit != 0 {
				return out, metadb.ErrInvalidArgument
			}
			seen[word] |= bit
			if _, err := permissionReadKey(r.Read); err != nil {
				return out, err
			}
		}
	}
	if replyScratch != nil && cap(replyScratch.groups) >= len(q.Groups) {
		out.Groups = replyScratch.groups[:len(q.Groups)]
		clear(out.Groups)
		replyScratch.groups = out.Groups
	} else {
		out.Groups = make([]sendPermissionGroupReply, len(q.Groups), sendPermPow2Cap(len(q.Groups), 8, sendPermScratchMaxCap))
		if replyScratch != nil {
			replyScratch.groups = out.Groups
		}
	}
	s.permissionCount("slot_groups", len(q.Groups))
	if len(q.Groups) == 1 {
		var valuesDst []sendPermissionValue
		if replyScratch != nil {
			valuesDst = replyScratch.values[:0]
		}
		var usedValues []sendPermissionValue
		out.Groups[0], usedValues = s.readSendPermissionSlotInto(ctx, q.Groups[0], valuesDst)
		if replyScratch != nil && usedValues != nil {
			replyScratch.values = usedValues
		}
	} else if batchReader, ok := s.cluster.(interface {
		ReadSlotBarriers(context.Context, []multiraft.SlotID) []error
	}); ok {
		s.serveAdmittedSendPermissionsBatchedInto(ctx, q, out.Groups, total, batchReader, replyScratch)
	} else {
		s.runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotPermissionBatch, len(q.Groups), func(i int) { out.Groups[i] = s.readSendPermissionSlot(ctx, q.Groups[i]) })
	}
	result = rpctrace.ResultOK
	if rpctrace.From(ctx) != nil {
		for _, group := range out.Groups {
			if group.Status != "ok" {
				result = rpctrace.ResultError
				break
			}
		}
	}
	return out, nil
}

// serveAdmittedSendPermissionsBatchedInto preserves every per-Slot authority,
// fresh ReadIndex/apply barrier, local-epoch ABA fence, and failure-isolation
// contract while coalescing multi-Slot heartbeats into one ReadSlotBarriers
// call and sharing one Pebble snapshot across barrier-passed local Slots.
func (s *Store) serveAdmittedSendPermissionsBatchedInto(
	ctx context.Context,
	q sendPermissionRequest,
	outGroups []sendPermissionGroupReply,
	totalReads int,
	batchReader interface {
		ReadSlotBarriers(context.Context, []multiraft.SlotID) []error
	},
	replyScratch *sendPermReplyDecodeScratch,
) {
	for gi := range q.Groups {
		outGroups[gi] = sendPermissionGroupReply{Fence: q.Groups[gi].Fence, Status: "unavailable"}
	}
	admission, ok := s.cluster.(interface {
		AcquireSendPermissionRead(context.Context) (func(), error)
	})
	if !ok {
		return
	}
	release, err := admission.AcquireSendPermissionRead(ctx)
	if err != nil || release == nil {
		return
	}
	defer release()

	router, ok := s.cluster.(sendPermissionRouter)
	if !ok {
		return
	}

	sc := borrowSendPermServeScratch()
	defer releaseSendPermServeScratch(sc)

	if cap(sc.allKeys) < totalReads {
		sc.allKeys = make([]string, 0, sendPermPow2Cap(totalReads, 16, sendPermScratchMaxCap))
	}
	allKeys := sc.allKeys[:0]
	if cap(sc.groupKeyStarts) < len(q.Groups) {
		sc.groupKeyStarts = make([]int, len(q.Groups), sendPermPow2Cap(len(q.Groups), 8, sendPermScratchMaxCap))
	} else {
		sc.groupKeyStarts = sc.groupKeyStarts[:len(q.Groups)]
	}
	groupKeyStarts := sc.groupKeyStarts
	for gi, g := range q.Groups {
		groupKeyStarts[gi] = len(allKeys)
		for _, r := range g.Reads {
			key, _ := permissionReadKey(r.Read)
			allKeys = append(allKeys, key)
		}
	}
	sc.allKeys = allKeys

	if cap(sc.preRoutes) < len(allKeys) {
		sc.preRoutes = make([]SendPermissionRoute, 0, sendPermPow2Cap(len(allKeys), 16, sendPermScratchMaxCap))
	}
	preRoutes := routeSendPermissionsInto(router, sc.preRoutes[:0], allKeys)
	sc.preRoutes = preRoutes
	if len(preRoutes) != len(allKeys) {
		for gi := range q.Groups {
			outGroups[gi].Status = "stale_route"
		}
		return
	}

	eligible := sc.eligible[:0]
	for gi, g := range q.Groups {
		start := groupKeyStarts[gi]
		gRoutes := preRoutes[start : start+len(g.Reads)]
		valid := true
		for i, r := range gRoutes {
			if r.Err != nil || !sameSendPermissionAuthority(r.Fence, g.Fence) || r.HashSlot != g.Reads[i].HashSlot || !s.cluster.IsLocal(multiraft.NodeID(r.Fence.LeaderNodeID)) || r.LocalAuthorityEpoch == 0 {
				valid = false
				break
			}
		}
		if !valid {
			outGroups[gi].Status = "stale_route"
			continue
		}
		eligible = append(eligible, sendPermEligibleGroup{
			groupIndex: gi,
			slot:       multiraft.SlotID(g.Fence.SlotID),
			keyStart:   start,
			baseline:   gRoutes,
		})
	}
	sc.eligible = eligible
	if len(eligible) == 0 {
		return
	}

	if cap(sc.slots) < len(eligible) {
		sc.slots = make([]multiraft.SlotID, len(eligible), sendPermPow2Cap(len(eligible), 8, sendPermScratchMaxCap))
	} else {
		sc.slots = sc.slots[:len(eligible)]
	}
	slots := sc.slots
	for i := range eligible {
		slots[i] = eligible[i].slot
	}
	barrierStarted := s.permissionStart()
	barrierSpan := rpctrace.Begin(ctx, rpctrace.StagePermissionBarrier)
	var barrierErrs []error
	if batchReaderInto, ok := s.cluster.(interface {
		ReadSlotBarriersInto(context.Context, []multiraft.SlotID, []error) []error
	}); ok {
		barrierErrs = batchReaderInto.ReadSlotBarriersInto(ctx, slots, sc.barrierErrs[:0])
		sc.barrierErrs = barrierErrs
	} else {
		barrierErrs = batchReader.ReadSlotBarriers(ctx, slots)
	}

	ready := sc.ready[:0]
	readyTotal := 0
	var firstBarrierErr error
	for i := range eligible {
		var bErr error
		if i < len(barrierErrs) {
			bErr = barrierErrs[i]
		} else {
			bErr = ErrReadStaleRoute
		}
		s.permissionStage("barrier", sendPermissionErrorClass(bErr), barrierStarted)
		if bErr != nil {
			if firstBarrierErr == nil {
				firstBarrierErr = bErr
			}
			continue
		}
		item := eligible[i]
		item.readOffset = readyTotal
		readyTotal += len(q.Groups[item.groupIndex].Reads)
		ready = append(ready, item)
	}
	sc.ready = ready
	if firstBarrierErr != nil {
		barrierSpan.End(rpctrace.ResultFor(firstBarrierErr))
	} else {
		barrierSpan.End(rpctrace.ResultOK)
	}
	if len(ready) == 0 {
		return
	}

	if cap(sc.flatReads) < readyTotal {
		sc.flatReads = make([]metadb.PermissionFactRead, 0, sendPermPow2Cap(readyTotal, 16, sendPermScratchMaxCap))
	}
	flatReads := sc.flatReads[:0]
	allReadyInOrder := len(ready) == len(q.Groups) && readyTotal == len(allKeys)
	var readyKeys []string
	if allReadyInOrder {
		readyKeys = allKeys
	} else {
		if cap(sc.readyKeys) < readyTotal {
			sc.readyKeys = make([]string, 0, sendPermPow2Cap(readyTotal, 16, sendPermScratchMaxCap))
		}
		readyKeys = sc.readyKeys[:0]
	}
	for _, item := range ready {
		g := q.Groups[item.groupIndex]
		if !allReadyInOrder {
			readyKeys = append(readyKeys, allKeys[item.keyStart:item.keyStart+len(g.Reads)]...)
		}
		for _, r := range g.Reads {
			kind := permissionMetadataReadKindToMeta(r.Read.Kind)
			flatReads = append(flatReads, metadb.PermissionFactRead{
				Kind:        kind,
				HashSlot:    r.HashSlot,
				ChannelID:   r.Read.ChannelID,
				ChannelType: r.Read.ChannelType,
				UID:         r.Read.UID,
			})
		}
	}
	sc.flatReads = flatReads
	if !allReadyInOrder {
		sc.readyKeys = readyKeys
	}

	if cap(sc.facts) < len(flatReads) {
		sc.facts = make([]metadb.PermissionFact, 0, sendPermPow2Cap(len(flatReads), 16, sendPermScratchMaxCap))
	}
	snapshotStarted := s.permissionStart()
	snapshotSpan := rpctrace.Begin(ctx, rpctrace.StagePermissionSnapshot)
	facts, err := s.db.ReadPermissionSnapshotInto(ctx, flatReads, sc.facts[:0])
	if err == nil {
		sc.facts = facts
	}
	snapshotSpan.End(rpctrace.ResultFor(err))
	for range ready {
		s.permissionStage("snapshot", sendPermissionErrorClass(err), snapshotStarted)
	}
	if err != nil {
		return
	}

	if cap(sc.postRoutes) < len(readyKeys) {
		sc.postRoutes = make([]SendPermissionRoute, 0, sendPermPow2Cap(len(readyKeys), 16, sendPermScratchMaxCap))
	}
	postRoutes := routeSendPermissionsInto(router, sc.postRoutes[:0], readyKeys)
	sc.postRoutes = postRoutes
	if len(postRoutes) != len(readyKeys) {
		for _, item := range ready {
			outGroups[item.groupIndex].Status = "stale_route"
		}
		return
	}
	var resultsSlab []sendPermissionValue
	if replyScratch != nil && cap(replyScratch.values) >= readyTotal {
		resultsSlab = replyScratch.values[:0]
	} else if replyScratch != nil {
		resultsSlab = make([]sendPermissionValue, 0, sendPermPow2Cap(readyTotal, 16, sendPermScratchMaxCap))
	} else {
		resultsSlab = make([]sendPermissionValue, 0, readyTotal)
	}
	for _, item := range ready {
		gi := item.groupIndex
		g := q.Groups[gi]
		gPost := postRoutes[item.readOffset : item.readOffset+len(g.Reads)]
		valid := true
		for i, r := range gPost {
			if r.Err != nil || !sameSendPermissionAuthority(r.Fence, g.Fence) || r.HashSlot != g.Reads[i].HashSlot || !s.cluster.IsLocal(multiraft.NodeID(r.Fence.LeaderNodeID)) || r.LocalAuthorityEpoch == 0 || r.LocalAuthorityEpoch != item.baseline[i].LocalAuthorityEpoch {
				valid = false
				break
			}
		}
		if !valid {
			outGroups[gi].Status = "stale_route"
			continue
		}
		gFacts := facts[item.readOffset : item.readOffset+len(g.Reads)]
		start := len(resultsSlab)
		for i, f := range gFacts {
			resultsSlab = append(resultsSlab, sendPermissionValue{Index: g.Reads[i].Index, Kind: g.Reads[i].Read.Kind, Fact: f})
		}
		end := len(resultsSlab)
		outGroups[gi].Status = "ok"
		outGroups[gi].Results = resultsSlab[start:end:end]
	}
	if replyScratch != nil {
		replyScratch.values = resultsSlab
	}
}

// estimateSendPermissionReadJSONBytes returns a zero-allocation upper bound
// (exact for standard ASCII and escaped strings) of len(json.Marshal(read)).
func estimateSendPermissionReadJSONBytes(r sendPermissionRead) int {
	// {"Index":,"HashSlot":,"Read":{"Kind":,"ChannelID":"","ChannelType":,"UID":""}} = 78 bytes.
	return 78 +
		jsonInt64Len(int64(r.Index)) +
		jsonInt64Len(int64(r.HashSlot)) +
		jsonInt64Len(int64(r.Read.Kind)) +
		jsonInt64Len(r.Read.ChannelType) +
		jsonEscapedStringLen(r.Read.ChannelID) +
		jsonEscapedStringLen(r.Read.UID)
}

func jsonInt64Len(v int64) int {
	if v == 0 {
		return 1
	}
	n := 0
	var u uint64
	if v < 0 {
		n = 1
		u = uint64(-(v + 1)) + 1
	} else {
		u = uint64(v)
	}
	for u > 0 {
		u /= 10
		n++
	}
	return n
}

func jsonEscapedStringLen(s string) int {
	n := len(s)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\\':
			n++
		case c < 0x20 || c == '<' || c == '>' || c == '&':
			n += 5
		case c == 0xe2 && i+2 < len(s) && s[i+1] == 0x80 && (s[i+2] == 0xa8 || s[i+2] == 0xa9):
			// encoding/json escapes U+2028/U+2029 (3 UTF-8 bytes) to \u2028/\u2029 (6 bytes).
			n += 3
			i += 2
		}
	}
	return n
}
func (s *Store) readSendPermissionSlot(ctx context.Context, g sendPermissionGroup) sendPermissionGroupReply {
	out, _ := s.readSendPermissionSlotInto(ctx, g, nil)
	return out
}

func (s *Store) readSendPermissionSlotInto(ctx context.Context, g sendPermissionGroup, valuesDst []sendPermissionValue) (sendPermissionGroupReply, []sendPermissionValue) {
	out := sendPermissionGroupReply{Fence: g.Fence, Status: "unavailable"}
	admission, ok := s.cluster.(interface {
		AcquireSendPermissionRead(context.Context) (func(), error)
	})
	if !ok {
		return out, valuesDst
	}
	release, err := admission.AcquireSendPermissionRead(ctx)
	if err != nil || release == nil {
		return out, valuesDst
	}
	defer release()

	router, ok := s.cluster.(sendPermissionRouter)
	if !ok {
		return out, valuesDst
	}
	sc := borrowSendPermServeScratch()
	defer releaseSendPermServeScratch(sc)
	if cap(sc.allKeys) < len(g.Reads) {
		sc.allKeys = make([]string, len(g.Reads), sendPermPow2Cap(len(g.Reads), 16, sendPermScratchMaxCap))
	} else {
		sc.allKeys = sc.allKeys[:len(g.Reads)]
	}
	keys := sc.allKeys
	for i, r := range g.Reads {
		keys[i], _ = permissionReadKey(r.Read)
	}
	if cap(sc.preRoutes) < len(keys) {
		sc.preRoutes = make([]SendPermissionRoute, 0, sendPermPow2Cap(len(keys), 16, sendPermScratchMaxCap))
	}
	// Retain the first owned route projection as the receiver-local topology
	// guard. This token is never compared with another node's observation.
	baseline := routeSendPermissionsInto(router, sc.preRoutes[:0], keys)
	sc.preRoutes = baseline
	if !s.validSendPermissionRoutes(g, baseline, nil) {
		out.Status = "stale_route"
		return out, valuesDst
	}
	barrier, ok := s.cluster.(interface {
		ReadSlotBarrier(context.Context, multiraft.SlotID) error
	})
	if !ok {
		return out, valuesDst
	}
	barrierStarted := s.permissionStart()
	barrierSpan := rpctrace.Begin(ctx, rpctrace.StagePermissionBarrier)
	if err := barrier.ReadSlotBarrier(ctx, multiraft.SlotID(g.Fence.SlotID)); err != nil {
		barrierSpan.End(rpctrace.ResultFor(err))
		s.permissionStage("barrier", sendPermissionErrorClass(err), barrierStarted)
		return out, valuesDst
	}
	barrierSpan.End(rpctrace.ResultOK)
	s.permissionStage("barrier", "ok", barrierStarted)
	if cap(sc.flatReads) < len(g.Reads) {
		sc.flatReads = make([]metadb.PermissionFactRead, len(g.Reads), sendPermPow2Cap(len(g.Reads), 16, sendPermScratchMaxCap))
	} else {
		sc.flatReads = sc.flatReads[:len(g.Reads)]
	}
	reads := sc.flatReads
	for i, r := range g.Reads {
		reads[i] = metadb.PermissionFactRead{Kind: permissionMetadataReadKindToMeta(r.Read.Kind), HashSlot: r.HashSlot, ChannelID: r.Read.ChannelID, ChannelType: r.Read.ChannelType, UID: r.Read.UID}
	}
	if cap(sc.facts) < len(reads) {
		sc.facts = make([]metadb.PermissionFact, 0, sendPermPow2Cap(len(reads), 16, sendPermScratchMaxCap))
	}
	snapshotStarted := s.permissionStart()
	snapshotSpan := rpctrace.Begin(ctx, rpctrace.StagePermissionSnapshot)
	facts, err := s.db.ReadPermissionSnapshotInto(ctx, reads, sc.facts[:0])
	if err == nil {
		sc.facts = facts
	}
	snapshotSpan.End(rpctrace.ResultFor(err))
	s.permissionStage("snapshot", sendPermissionErrorClass(err), snapshotStarted)
	if err != nil {
		return out, valuesDst
	}
	if cap(sc.postRoutes) < len(keys) {
		sc.postRoutes = make([]SendPermissionRoute, 0, sendPermPow2Cap(len(keys), 16, sendPermScratchMaxCap))
	}
	postRoutes := routeSendPermissionsInto(router, sc.postRoutes[:0], keys)
	sc.postRoutes = postRoutes
	if !s.validSendPermissionRoutes(g, postRoutes, baseline) {
		out.Status = "stale_route"
		return out, valuesDst
	}
	out.Status = "ok"
	if cap(valuesDst) >= len(facts) {
		out.Results = valuesDst[:len(facts)]
	} else {
		out.Results = make([]sendPermissionValue, len(facts), sendPermPow2Cap(len(facts), 16, sendPermScratchMaxCap))
	}
	for i, f := range facts {
		out.Results[i] = sendPermissionValue{Index: g.Reads[i].Index, Kind: g.Reads[i].Read.Kind, Fact: f}
	}
	return out, out.Results
}

func (s *Store) validSendPermissionRoutes(g sendPermissionGroup, routes, baseline []SendPermissionRoute) bool {
	if len(routes) != len(g.Reads) {
		return false
	}
	for i, r := range routes {
		if r.Err != nil || !sameSendPermissionAuthority(r.Fence, g.Fence) || r.HashSlot != g.Reads[i].HashSlot || !s.cluster.IsLocal(multiraft.NodeID(r.Fence.LeaderNodeID)) || r.LocalAuthorityEpoch == 0 {
			return false
		}
		if baseline != nil && r.LocalAuthorityEpoch != baseline[i].LocalAuthorityEpoch {
			return false
		}
	}
	return true
}

func sameSendPermissionAuthority(a, b SendPermissionFence) bool {
	return a.SlotID == b.SlotID && a.LeaderNodeID == b.LeaderNodeID &&
		a.LeaderTerm == b.LeaderTerm && a.ConfigEpoch == b.ConfigEpoch
}

// UpdateChannelInfo changes flags and optional policy in one Slot proposal.
func (s *Store) UpdateChannelInfo(ctx context.Context, q metadb.ChannelInfoMutation) (metadb.SendBanResult, error) {
	var out metadb.SendBanResult
	raw, err := metafsm.EncodeChannelInfoCommand(q)
	if err != nil {
		return out, err
	}
	data, err := proposeWithHashSlotResult(ctx, s.cluster, s.cluster.SlotForKey(q.ChannelID), hashSlotForKey(s.cluster, q.ChannelID), raw)
	if err != nil {
		return out, err
	}
	if string(data) == metafsm.ApplyResultHashSlotFenced || string(data) == metafsm.ApplyResultStaleMeta {
		return out, metadb.ErrStaleMeta
	}
	if err = json.Unmarshal(data, &out); err != nil {
		return out, err
	}
	if out.Status == "" {
		return out, metadb.ErrCorruptValue
	}
	return out, nil
}

func validSendPermissionFact(q PermissionMetadataRead, f metadb.PermissionFact) bool {
	if proof := f.PersonDirectoryFence; proof != (metadb.PersonDirectoryAppendFence{}) {
		if q.Kind != PermissionMetadataReadChannel || q.ChannelType != 1 || !f.Found || !proof.Valid() || f.Channel.DirectoryProjectionState != metadb.DirectoryProjectionReady || proof.DirectoryGeneration != f.Channel.DirectoryProjectionGeneration {
			return false
		}
	}
	switch q.Kind {
	case PermissionMetadataReadChannel:
		if f.Value || f.UserPolicy != (metadb.SendBanResult{}) {
			return false
		}
		if !f.Found {
			return f.Channel == (metadb.Channel{})
		}
		return f.Channel.ChannelID == q.ChannelID && f.Channel.ChannelType == q.ChannelType && (f.Channel.SendBan == 0 || f.Channel.SendBan == 1)
	case PermissionMetadataReadUserSendPolicy:
		if f.Channel != (metadb.Channel{}) || f.Value || f.UserPolicy.Status != "ok" || (f.UserPolicy.SendBan != 0 && f.UserPolicy.SendBan != 1) {
			return false
		}
		return f.Found || (f.UserPolicy.SendBan == 0 && f.UserPolicy.Version == 0)
	case PermissionMetadataReadAgentGroupMember:
		if f.Channel != (metadb.Channel{}) || f.UserPolicy != (metadb.SendBanResult{}) || f.Found != f.Value {
			return false
		}
		if !f.Found {
			return f.AgentMember == (metadb.AgentGroupMember{})
		}
		return f.AgentMember.ChannelID == q.ChannelID && f.AgentMember.ChannelType == q.ChannelType && f.AgentMember.UID == q.UID
	default:
		return !f.Found && f.Channel == (metadb.Channel{}) && f.UserPolicy == (metadb.SendBanResult{})
	}
}

func permissionMetadataReadKindToMeta(kind PermissionMetadataReadKind) metadb.PermissionFactKind {
	switch kind {
	case PermissionMetadataReadChannel:
		return metadb.PermissionFactChannel
	case PermissionMetadataReadSubscriberContains:
		return metadb.PermissionFactSubscriber
	case PermissionMetadataReadSubscriberHasAny:
		return metadb.PermissionFactHasSubscribers
	case PermissionMetadataReadUserSendPolicy:
		return metadb.PermissionFactUser
	case PermissionMetadataReadAgentGroupMember:
		return metadb.PermissionFactAgentGroupMember
	default:
		return 0
	}
}

func sendPermissionErrorClass(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrReadStaleRoute):
		return "stale_route"
	case errors.Is(err, ErrPermissionBusy):
		return "busy"
	case errors.Is(err, metadb.ErrInvalidArgument) || errors.Is(err, metadb.ErrCorruptValue):
		return "invalid"
	default:
		return "unavailable"
	}
}
