package proxy

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
)

const (
	// Collect paced concurrent callers before spending a fresh barrier. The idle
	// fast path stays immediate; execution and ownership limits stay independent.
	sendPermissionCohortWindow        = 5 * time.Millisecond
	sendPermissionCohortMaxCalls      = 64
	sendPermissionCohortMaxActive     = 64
	sendPermissionCohortMaxOwnedCalls = 1024
	sendPermissionCohortMaxOwnedBytes = 16 << 20
	// Background embedding callers cannot retain a worker indefinitely. Normal
	// SEND callers carry their own deadline, which always wins when earlier.
	sendPermissionCohortMaxExecution = 30 * time.Second
	maxPooledPermissionResultCap     = 8
	maxPooledPermissionResultSlices  = 512

	cohortExecActive   uint32 = 0
	cohortExecCanceled uint32 = 1
	cohortExecExpired  uint32 = 2
)

var closedCohortExecDone = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

type cohortExecTimer struct {
	mu     sync.Mutex
	t      *time.Timer
	target *cohortExecContext
}

func (pt *cohortExecTimer) arm(target *cohortExecContext, d time.Duration) {
	pt.mu.Lock()
	pt.target = target
	if pt.t == nil {
		pt.t = time.AfterFunc(d, pt.fire)
	} else {
		pt.t.Reset(d)
	}
	pt.mu.Unlock()
}

func (pt *cohortExecTimer) disarm() bool {
	pt.mu.Lock()
	stopped := pt.t != nil && pt.t.Stop()
	pt.target = nil
	pt.mu.Unlock()
	return stopped
}

func (pt *cohortExecTimer) stopForClose() {
	pt.mu.Lock()
	if pt.t != nil {
		pt.t.Stop()
	}
	pt.target = nil
	pt.mu.Unlock()
}

func (pt *cohortExecTimer) fire() {
	pt.mu.Lock()
	target := pt.target
	pt.target = nil
	pt.mu.Unlock()
	if target != nil {
		target.terminate(cohortExecExpired)
	}
}

type cohortCancelNotifySlot struct {
	token uint64
	fn    func()
}

// cohortExecContext is embedded inside sendPermissionCohort so cohort execution
// avoids context.WithCancel, context.WithDeadline, cancel closures, and eager
// Done() channel allocations while preserving exact cancellation, deadline, and
// CloseSendPermissionReads timer draining semantics. Cohorts whose Done() was
// observed or whose armed timer was not cleanly disarmed retire instead of
// resetting in place so late context readers never observe a zeroed state.
type cohortExecContext struct {
	store               *Store
	state               atomic.Uint32
	armed               atomic.Bool
	doneObserved        atomic.Bool
	timerArmed          atomic.Bool
	timerStoppedCleanly atomic.Bool
	mu                  sync.Mutex
	deadline            time.Time
	done                chan struct{}
	closed              bool
	timer               *cohortExecTimer
	nextToken           uint64
	legacyNotifyToken   uint64
	notifiesInline      [8]cohortCancelNotifySlot
	notifiesCount       int
	notifiesOverflow    []cohortCancelNotifySlot
}

func (c *cohortExecContext) setDeadline(d time.Time) {
	c.mu.Lock()
	c.deadline = d
	c.mu.Unlock()
}

func (c *cohortExecContext) Deadline() (time.Time, bool) {
	c.mu.Lock()
	d := c.deadline
	c.mu.Unlock()
	return d, !d.IsZero()
}

func (c *cohortExecContext) Value(any) any {
	return nil
}

func (c *cohortExecContext) Err() error {
	switch c.state.Load() {
	case cohortExecCanceled:
		return context.Canceled
	case cohortExecExpired:
		return context.DeadlineExceeded
	}
	c.mu.Lock()
	d := c.deadline
	c.mu.Unlock()
	if !d.IsZero() && !time.Now().Before(d) {
		c.terminate(cohortExecExpired)
		return c.errFromState()
	}
	return nil
}

func (c *cohortExecContext) errFromState() error {
	switch c.state.Load() {
	case cohortExecCanceled:
		return context.Canceled
	case cohortExecExpired:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (c *cohortExecContext) armTimerLocked() bool {
	if c.timer != nil || c.deadline.IsZero() {
		return true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(cohortExecActive, cohortExecExpired)
		return false
	}
	pt := c.store.acquirePermissionExecTimer()
	c.timer = pt
	c.timerArmed.Store(true)
	pt.arm(c, remaining)
	return true
}

func (c *cohortExecContext) Done() <-chan struct{} {
	c.doneObserved.Store(true)
	if c.state.Load() != cohortExecActive {
		return closedCohortExecDone
	}
	c.mu.Lock()
	if c.done != nil {
		ch := c.done
		c.mu.Unlock()
		return ch
	}
	c.armed.Store(true)
	if c.state.Load() != cohortExecActive {
		c.done = closedCohortExecDone
		c.closed = true
		c.mu.Unlock()
		return closedCohortExecDone
	}
	if !c.armTimerLocked() {
		c.done = closedCohortExecDone
		c.closed = true
		c.mu.Unlock()
		return closedCohortExecDone
	}
	done := make(chan struct{})
	c.done = done
	c.mu.Unlock()
	return done
}

func (c *cohortExecContext) insertNotifyLocked(notify func()) uint64 {
	c.nextToken++
	tok := c.nextToken
	entry := cohortCancelNotifySlot{token: tok, fn: notify}
	if c.notifiesCount < len(c.notifiesInline) {
		c.notifiesInline[c.notifiesCount] = entry
		c.notifiesCount++
		return tok
	}
	c.notifiesOverflow = append(c.notifiesOverflow, entry)
	return tok
}

func (c *cohortExecContext) removeNotifyLocked(token uint64) {
	if token == 0 {
		return
	}
	for i := 0; i < c.notifiesCount; i++ {
		if c.notifiesInline[i].token == token {
			last := c.notifiesCount - 1
			c.notifiesInline[i] = c.notifiesInline[last]
			c.notifiesInline[last] = cohortCancelNotifySlot{}
			c.notifiesCount = last
			return
		}
	}
	for i := range c.notifiesOverflow {
		if c.notifiesOverflow[i].token == token {
			last := len(c.notifiesOverflow) - 1
			c.notifiesOverflow[i] = c.notifiesOverflow[last]
			c.notifiesOverflow[last] = cohortCancelNotifySlot{}
			c.notifiesOverflow = c.notifiesOverflow[:last]
			return
		}
	}
}

// InstallLocalTimerNotifyToken registers one independent non-blocking wake
// callback without allocating a Done() channel, allowing concurrent local
// ReadBarriers and remote RPC fanout on the same cohort execution context.
func (c *cohortExecContext) InstallLocalTimerNotifyToken(notify func()) (parentDone <-chan struct{}, token uint64, installed bool, alreadyDone bool) {
	if notify == nil {
		return nil, 0, false, false
	}
	if c.state.Load() != cohortExecActive {
		return nil, 0, false, true
	}
	c.mu.Lock()
	c.armed.Store(true)
	if c.state.Load() != cohortExecActive {
		c.mu.Unlock()
		return nil, 0, false, true
	}
	if !c.armTimerLocked() {
		c.mu.Unlock()
		return nil, 0, false, true
	}
	tok := c.insertNotifyLocked(notify)
	c.mu.Unlock()
	return nil, tok, true, false
}

// DetachLocalTimerNotifyToken unregisters a previously installed wake callback
// before the caller recycles its completion state.
func (c *cohortExecContext) DetachLocalTimerNotifyToken(token uint64) {
	if token == 0 {
		return
	}
	c.mu.Lock()
	c.removeNotifyLocked(token)
	c.mu.Unlock()
}

// InstallCancelNotify registers one non-blocking wake callback without
// allocating a Done() channel.
func (c *cohortExecContext) InstallCancelNotify(notify func()) (installed bool, alreadyDone bool) {
	if notify == nil {
		return false, false
	}
	if c.state.Load() != cohortExecActive {
		return false, true
	}
	c.mu.Lock()
	if c.legacyNotifyToken != 0 {
		c.mu.Unlock()
		return false, false
	}
	c.armed.Store(true)
	if c.state.Load() != cohortExecActive {
		c.mu.Unlock()
		return false, true
	}
	if !c.armTimerLocked() {
		c.mu.Unlock()
		return false, true
	}
	c.legacyNotifyToken = c.insertNotifyLocked(notify)
	c.mu.Unlock()
	return true, false
}

// DetachCancelNotify unregisters the wake callback before the caller recycles
// its completion state.
func (c *cohortExecContext) DetachCancelNotify() {
	c.mu.Lock()
	tok := c.legacyNotifyToken
	c.legacyNotifyToken = 0
	c.removeNotifyLocked(tok)
	c.mu.Unlock()
}

func (c *cohortExecContext) cancel() {
	c.terminate(cohortExecCanceled)
}

func (c *cohortExecContext) terminate(next uint32) {
	c.state.CompareAndSwap(cohortExecActive, next)
	if !c.armed.Load() {
		return
	}
	var stackFns [8]func()
	stackCount := 0
	var overflowFns []cohortCancelNotifySlot
	c.mu.Lock()
	store := c.store
	pt := c.timer
	c.timer = nil
	for i := 0; i < c.notifiesCount; i++ {
		if fn := c.notifiesInline[i].fn; fn != nil {
			stackFns[stackCount] = fn
			stackCount++
		}
		c.notifiesInline[i] = cohortCancelNotifySlot{}
	}
	c.notifiesCount = 0
	c.legacyNotifyToken = 0
	if len(c.notifiesOverflow) > 0 {
		overflowFns = c.notifiesOverflow
		c.notifiesOverflow = nil
	}
	if !c.closed && c.done != nil {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()
	for i := 0; i < stackCount; i++ {
		stackFns[i]()
		stackFns[i] = nil
	}
	for i := range overflowFns {
		if overflowFns[i].fn != nil {
			overflowFns[i].fn()
			overflowFns[i].fn = nil
		}
	}
	if pt != nil {
		if store.releasePermissionExecTimer(pt) {
			c.timerStoppedCleanly.Store(true)
		}
	}
}

// canRecycle reports whether this embedded context has no remaining external
// readers (no Done() channel was observed and any armed exec timer was stopped
// before firing) so the owning cohort can be safely reset and pooled.
func (c *cohortExecContext) canRecycle() bool {
	if c.doneObserved.Load() {
		return false
	}
	if c.state.Load() != cohortExecCanceled {
		return false
	}
	if c.timerArmed.Load() && !c.timerStoppedCleanly.Load() {
		return false
	}
	return true
}

// sendPermissionCohort owns only a sealed batch's fresh raw facts, never policy
// decisions or a reusable result. All mutable ownership fields use the Store mu.
type sendPermissionCohort struct {
	// Arrival cutoff is checked under admission, even if timer scheduling lags.
	collectUntil  time.Time
	execCtx       *cohortExecContext
	cancelFn      context.CancelFunc
	seal          chan struct{}
	done          chan struct{}
	inlineMembers [sendPermissionCohortMaxCalls]*sendPermissionCohortMember
	members       []*sendPermissionCohortMember
	inputs        int
	live          int
	sealed        bool
	finished      bool
}

func (c *sendPermissionCohort) cancel() {
	if c.cancelFn != nil {
		c.cancelFn()
		return
	}
	if c.execCtx != nil {
		c.execCtx.cancel()
	}
}

type permissionLocalTimerCancelNotifier interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

type permissionCancelNotifier interface {
	InstallCancelNotify(notify func()) (installed bool, alreadyDone bool)
	DetachCancelNotify()
}

type sendPermissionCohortMember struct {
	// done publishes this member (buffered cap 1 when pooled); cohort remains nil while it waits in FIFO.
	done chan struct{}
	// cancelCh and cancelWakeFn are pre-allocated once per pooled member so
	// waiting on InstallLocalTimerNotify/InstallCancelNotify never allocates.
	cancelCh     chan struct{}
	cancelWakeFn func()
	cohort       *sendPermissionCohort
	prev, next   *sendPermissionCohortMember
	ctx          context.Context
	inlineReads  [8]PermissionMetadataRead
	reads        []PermissionMetadataRead
	results      []PermissionMetadataReadResult
	// pending counts this caller's original inputs, including duplicates.
	pending   int
	published bool
	// Credits cover copied inputs, aligned results, indexes/dedup and strings.
	// Pending cancellation drops them immediately; selected callers keep them
	// until their already-started worker joins. Fixed cohort/context overhead,
	// allocator overhead, borrowed contexts and raw RPC/DB heap are separate.
	bytes    int
	live     bool
	returned bool
	retired  bool
	charged  bool
}

func (m *sendPermissionCohortMember) signalDone() {
	select {
	case m.done <- struct{}{}:
	default:
	}
}

// clonePermissionReadsInto copies reads into dst while detaching all non-empty
const (
	sendPermStringInternSets = 16384
	sendPermStringInternWays = 4
	// sendPermStringInternMaxBytes caps interned permission identity strings.
	// 256 bytes covers derived __wk_internal_memberlist__/{allow,deny}/<type>/<base64(channelID)>
	// keys for raw channel IDs up to ~165 bytes (which exceeded the prior 96-byte cap at >=46 bytes)
	// while still refusing oversized keys.
	sendPermStringInternMaxBytes = 256
)

type sendPermInternSet struct {
	ways   [sendPermStringInternWays]atomic.Pointer[string]
	seen   [sendPermStringInternWays]atomic.Uint64
	victim atomic.Uint32
}

// sendPermStringInternTable caches detached immutable UID/ChannelID strings
// for shared send-permission cohorts using 4-way set-associative 2-hit
// admission (65,536 bounded slots across 16,384 sets) so high-cardinality warm
// SEND lookups avoid per-call arena copies and hash-bucket ping-pong while
// never pinning oversized caller buffers or letting one-shot identities evict
// hot entries.
var sendPermStringInternTable [sendPermStringInternSets]sendPermInternSet

func internPermissionReadString(s string) (string, bool) {
	if len(s) == 0 || len(s) > sendPermStringInternMaxBytes {
		return "", false
	}
	var h uint64 = 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	// Avalanche low bits so sequential ASCII suffixes distribute evenly across sets.
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	if h == 0 {
		h = 1
	}
	set := &sendPermStringInternTable[h&(sendPermStringInternSets-1)]
	emptyWay := -1
	for i := 0; i < sendPermStringInternWays; i++ {
		p := set.ways[i].Load()
		if p == nil {
			if emptyWay < 0 {
				emptyWay = i
			}
			continue
		}
		if *p == s {
			return *p, true
		}
	}
	seenHit := false
	emptySeen := -1
	for i := 0; i < sendPermStringInternWays; i++ {
		v := set.seen[i].Load()
		if v == h {
			seenHit = true
			break
		}
		if v == 0 && emptySeen < 0 {
			emptySeen = i
		}
	}
	if !seenHit {
		slot := emptySeen
		if slot < 0 {
			slot = int(set.victim.Add(1) & (sendPermStringInternWays - 1))
		}
		set.seen[slot].Store(h)
		return "", false
	}
	detached := strings.Clone(s)
	way := emptyWay
	if way < 0 {
		way = int(set.victim.Add(1) & (sendPermStringInternWays - 1))
	}
	set.ways[way].Store(&detached)
	return detached, true
}

// internPermissionReadBytes looks up or admits a detached immutable string for
// raw byte input using sendPermStringInternTable. Warm hits perform zero
// allocations; one-shot cold keys return ("", false) without evicting warm ways.
func internPermissionReadBytes(b []byte) (string, bool) {
	if len(b) == 0 || len(b) > sendPermStringInternMaxBytes {
		return "", false
	}
	var h uint64 = 14695981039346656037
	for _, c := range b {
		h ^= uint64(c)
		h *= 1099511628211
	}
	// Avalanche low bits so sequential ASCII suffixes distribute evenly across sets.
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	if h == 0 {
		h = 1
	}
	set := &sendPermStringInternTable[h&(sendPermStringInternSets-1)]
	emptyWay := -1
	for i := 0; i < sendPermStringInternWays; i++ {
		p := set.ways[i].Load()
		if p == nil {
			if emptyWay < 0 {
				emptyWay = i
			}
			continue
		}
		if *p == string(b) {
			return *p, true
		}
	}
	seenHit := false
	emptySeen := -1
	for i := 0; i < sendPermStringInternWays; i++ {
		v := set.seen[i].Load()
		if v == h {
			seenHit = true
			break
		}
		if v == 0 && emptySeen < 0 {
			emptySeen = i
		}
	}
	if !seenHit {
		slot := emptySeen
		if slot < 0 {
			slot = int(set.victim.Add(1) & (sendPermStringInternWays - 1))
		}
		set.seen[slot].Store(h)
		return "", false
	}
	detached := string(b)
	way := emptyWay
	if way < 0 {
		way = int(set.victim.Add(1) & (sendPermStringInternWays - 1))
	}
	set.ways[way].Store(&detached)
	return detached, true
}

// clonePermissionReadsInto detaches UID and ChannelID strings from caller
// backing buffers. Warm repeated identities reuse bounded detached strings at
// 0 allocs/op; cold or oversized strings pack into one contiguous owned string.
func clonePermissionReadsInto(dst, reads []PermissionMetadataRead) {
	if len(reads) == 0 {
		return
	}
	const inlineReadSlots = 8
	const maxDedupStrings = 16
	var (
		stackSpans [inlineReadSlots][4]int
		spans      [][4]int
		stackBuf   [256]byte
		buf        = stackBuf[:0]
		uniqSrc    [maxDedupStrings]string
		uniqOff    [maxDedupStrings]int
		uniqLen    int
	)
	if len(reads) <= len(stackSpans) {
		spans = stackSpans[:len(reads)]
	} else {
		spans = make([][4]int, len(reads))
	}
	pack := func(s string) (int, int) {
		if len(s) == 0 {
			return 0, 0
		}
		for k := 0; k < uniqLen; k++ {
			if uniqSrc[k] == s {
				return uniqOff[k], len(s)
			}
		}
		off := len(buf)
		buf = append(buf, s...)
		if uniqLen < len(uniqSrc) {
			uniqSrc[uniqLen] = s
			uniqOff[uniqLen] = off
			uniqLen++
		}
		return off, len(s)
	}
	for i, r := range reads {
		var uOff, uLen, cOff, cLen int
		if len(r.UID) > 0 {
			if interned, ok := internPermissionReadString(r.UID); ok {
				r.UID = interned
			} else {
				uOff, uLen = pack(r.UID)
			}
		}
		if len(r.ChannelID) > 0 {
			if interned, ok := internPermissionReadString(r.ChannelID); ok {
				r.ChannelID = interned
			} else {
				cOff, cLen = pack(r.ChannelID)
			}
		}
		dst[i] = r
		spans[i] = [4]int{uOff, uLen, cOff, cLen}
	}
	if len(buf) == 0 {
		return
	}
	packed := string(buf)
	for i := range reads {
		sp := spans[i]
		if sp[1] > 0 {
			dst[i].UID = packed[sp[0] : sp[0]+sp[1]]
		}
		if sp[3] > 0 {
			dst[i].ChannelID = packed[sp[2] : sp[2]+sp[3]]
		}
	}
}

type cohortDest struct {
	member *sendPermissionCohortMember
	index  int
}

type cohortDestNode struct {
	dest cohortDest
	next int32
}

type sendPermCohortRunScratch struct {
	unique    []PermissionMetadataRead
	indexes   map[PermissionMetadataRead]int
	destNodes []cohortDestNode
	destHeads []int32
	results   [][]PermissionMetadataReadResult
	// store and publishFn bind the cohort progress callback once per pooled
	// scratch instance, eliminating per-cohort closure and slice-header escapes.
	store     *Store
	publishFn func(int, PermissionMetadataReadResult)
}

func (sc *sendPermCohortRunScratch) publishProgress(index int, fact PermissionMetadataReadResult) {
	s := sc.store
	s.permissionCohortMu.Lock()
	defer s.permissionCohortMu.Unlock()
	destNodes := sc.destNodes
	for nodeIdx := sc.destHeads[index]; nodeIdx >= 0; nodeIdx = destNodes[nodeIdx].next {
		target := destNodes[nodeIdx].dest
		m := target.member
		if m.returned || m.ctx.Err() != nil {
			continue
		}
		m.results[target.index] = fact
		m.pending--
		if m.pending == 0 {
			m.published = true
			m.signalDone()
		}
	}
}

func newSendPermCohortRunScratch() *sendPermCohortRunScratch {
	sc := &sendPermCohortRunScratch{
		unique:    make([]PermissionMetadataRead, 0, 32),
		indexes:   make(map[PermissionMetadataRead]int, 32),
		destNodes: make([]cohortDestNode, 0, 32),
		destHeads: make([]int32, 0, 32),
		results:   make([][]PermissionMetadataReadResult, 0, 16),
	}
	sc.publishFn = sc.publishProgress
	return sc
}

var sendPermCohortRunScratchPool = sync.Pool{
	New: func() any {
		return newSendPermCohortRunScratch()
	},
}

func borrowSendPermCohortRunScratch(inputs, members int) *sendPermCohortRunScratch {
	return (*Store)(nil).borrowSendPermCohortRunScratch(inputs, members)
}

func releaseSendPermCohortRunScratch(sc *sendPermCohortRunScratch) {
	(*Store)(nil).releaseSendPermCohortRunScratch(sc)
}

func (s *Store) borrowSendPermCohortRunScratch(inputs, members int) *sendPermCohortRunScratch {
	var sc *sendPermCohortRunScratch
	if s != nil {
		s.permissionRouteScratchMu.Lock()
		if n := len(s.permissionCohortRunScratchFree); n > 0 {
			sc = s.permissionCohortRunScratchFree[n-1]
			s.permissionCohortRunScratchFree[n-1] = nil
			s.permissionCohortRunScratchFree = s.permissionCohortRunScratchFree[:n-1]
		}
		s.permissionRouteScratchMu.Unlock()
	}
	if sc == nil {
		if s != nil {
			sc = newSendPermCohortRunScratch()
		} else {
			sc = sendPermCohortRunScratchPool.Get().(*sendPermCohortRunScratch)
		}
	}
	inputCap := sendPermPow2Cap(inputs, 32, sendPermScratchMaxCap)
	if cap(sc.unique) < inputs {
		sc.unique = make([]PermissionMetadataRead, 0, inputCap)
	} else {
		sc.unique = sc.unique[:0]
	}
	if sc.indexes == nil {
		sc.indexes = make(map[PermissionMetadataRead]int, inputCap)
	}
	if cap(sc.destNodes) < inputs {
		sc.destNodes = make([]cohortDestNode, 0, inputCap)
	} else {
		sc.destNodes = sc.destNodes[:0]
	}
	if cap(sc.destHeads) < inputs {
		sc.destHeads = make([]int32, 0, inputCap)
	} else {
		sc.destHeads = sc.destHeads[:0]
	}
	if cap(sc.results) < members {
		sc.results = make([][]PermissionMetadataReadResult, members, sendPermPow2Cap(members, 16, sendPermissionCohortMaxCalls))
	} else {
		sc.results = sc.results[:members]
		clear(sc.results)
	}
	return sc
}

func (s *Store) releaseSendPermCohortRunScratch(sc *sendPermCohortRunScratch) {
	if sc == nil {
		return
	}
	sc.store = nil
	if cap(sc.unique) > sendPermScratchMaxCap {
		sc.unique = nil
	} else {
		clear(sc.unique)
		sc.unique = sc.unique[:0]
	}
	if len(sc.indexes) > sendPermScratchMaxCap {
		sc.indexes = nil
	} else {
		clear(sc.indexes)
	}
	if cap(sc.destNodes) > sendPermScratchMaxCap {
		sc.destNodes = nil
	} else {
		clear(sc.destNodes)
		sc.destNodes = sc.destNodes[:0]
	}
	if cap(sc.destHeads) > sendPermScratchMaxCap {
		sc.destHeads = nil
	} else {
		sc.destHeads = sc.destHeads[:0]
	}
	if cap(sc.results) > sendPermissionCohortMaxCalls {
		sc.results = nil
	} else {
		clear(sc.results)
		sc.results = sc.results[:0]
	}
	if s != nil {
		s.permissionRouteScratchMu.Lock()
		if !s.permissionRouteScratchClosed && len(s.permissionCohortRunScratchFree) < sendPermissionCohortMaxActive {
			s.permissionCohortRunScratchFree = append(s.permissionCohortRunScratchFree, sc)
		}
		s.permissionRouteScratchMu.Unlock()
		return
	}
	sendPermCohortRunScratchPool.Put(sc)
}

type sendPermissionDirectCancel struct {
	cancel context.CancelFunc
}

// ReadSendPermissionMetadataBatch reads an idle one/two-fact request immediately
// and collects concurrent callers in a bounded short window. Full execution
// retains ready callers in the same owned-data budget. Seal always precedes
// fresh barriers; late arrivals cannot consume an already executing result.
func (s *Store) ReadSendPermissionMetadataBatch(ctx context.Context, reads []PermissionMetadataRead) []PermissionMetadataReadResult {
	return s.ReadSendPermissionMetadataBatchInto(ctx, reads, nil)
}

// ReadSendPermissionMetadataBatchDirect executes an already-batched fresh Slot
// metadata read immediately without entering the gateway send-permission cohort
// collection window or consuming gateway cohort capacity. Callers (such as
// person-directory preparation fence verification) still run full fresh Slot
// ReadIndex barriers and join cleanly on CloseSendPermissionReads.
func (s *Store) ReadSendPermissionMetadataBatchDirect(ctx context.Context, reads []PermissionMetadataRead) []PermissionMetadataReadResult {
	fail := func(err error) []PermissionMetadataReadResult {
		return permissionMetadataErrorResults(make([]PermissionMetadataReadResult, len(reads)), err)
	}
	if len(reads) == 0 {
		return nil
	}
	if s == nil || s.cluster == nil || s.db == nil || len(reads) > permissionBatchMaxReads {
		return fail(metadb.ErrInvalidArgument)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	valid := false
	for _, r := range reads {
		if _, err := permissionReadKey(r); err == nil {
			valid = true
			break
		}
	}
	if !valid {
		return fail(metadb.ErrInvalidArgument)
	}
	var execution context.Context
	var cancel context.CancelFunc
	if d, ok := ctx.Deadline(); ok && !d.After(time.Now().Add(sendPermissionCohortMaxExecution)) {
		execution, cancel = context.WithCancel(ctx)
	} else {
		execution, cancel = context.WithTimeout(ctx, sendPermissionCohortMaxExecution)
	}
	entry := &sendPermissionDirectCancel{cancel: cancel}
	s.permissionCohortMu.Lock()
	if s.permissionCohortClosed {
		s.permissionCohortMu.Unlock()
		cancel()
		return fail(context.Canceled)
	}
	if s.permissionDirectCancels == nil {
		s.permissionDirectCancels = make(map[*sendPermissionDirectCancel]struct{})
	}
	s.permissionDirectCancels[entry] = struct{}{}
	s.permissionCohortWG.Add(1)
	s.permissionCohortMu.Unlock()
	defer func() {
		cancel()
		s.permissionCohortMu.Lock()
		delete(s.permissionDirectCancels, entry)
		s.permissionCohortMu.Unlock()
		s.permissionCohortWG.Done()
	}()
	out := s.readSendPermissionMetadataBatchInto(execution, reads, nil)
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	return out
}

// ReadSendPermissionMetadataBatchInto is identical to
// ReadSendPermissionMetadataBatch, reusing dst when it has sufficient capacity.
func (s *Store) ReadSendPermissionMetadataBatchInto(ctx context.Context, reads []PermissionMetadataRead, dst []PermissionMetadataReadResult) []PermissionMetadataReadResult {
	allocOut := func() []PermissionMetadataReadResult {
		if cap(dst) >= len(reads) {
			out := dst[:len(reads)]
			clear(out)
			return out
		}
		return make([]PermissionMetadataReadResult, len(reads))
	}
	fail := func(err error) []PermissionMetadataReadResult {
		return permissionMetadataErrorResults(allocOut(), err)
	}
	if len(reads) == 0 {
		return nil
	}
	if s == nil || s.cluster == nil || s.db == nil || len(reads) > permissionBatchMaxReads {
		return fail(metadb.ErrInvalidArgument)
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	cost := 256
	valid := false
	for _, r := range reads {
		if _, err := permissionReadKey(r); err == nil {
			valid = true
		}
		// Reserve before copying or constructing maps. 1024 bytes per input
		// conservatively covers both aligned arrays and shared execution DTOs.
		n := len(r.UID) + len(r.ChannelID)
		if n > sendPermissionCohortMaxOwnedBytes/2 || cost > sendPermissionCohortMaxOwnedBytes-1024-2*n {
			return fail(ErrPermissionBusy)
		}
		cost += 1024 + 2*n
	}
	if !valid {
		return fail(metadb.ErrInvalidArgument)
	}
	s.permissionCohortMu.Lock()
	window := s.permissionCohortWindow
	if window == 0 {
		window = sendPermissionCohortWindow
	}
	if s.permissionCohortClosed {
		s.permissionCohortMu.Unlock()
		return fail(context.Canceled)
	}
	c := s.permissionCollecting
	if c != nil && !time.Now().Before(c.collectUntil) {
		s.sealSendPermissionCohortLocked(c)
		c = nil
	}
	if s.permissionCohortRequests == sendPermissionCohortMaxOwnedCalls || s.permissionCohortBytes+cost > sendPermissionCohortMaxOwnedBytes {
		// Capture every satisfied guard under the same ownership lock. The value
		// must survive later returns without retaining the Store or any identities.
		snapshot := PermissionAdmissionRejection{
			ActiveCohorts: len(s.permissionCohorts), OwnedCalls: s.permissionCohortRequests,
			OwnedBytes: s.permissionCohortBytes, RequestBytes: cost,
		}
		if s.permissionCohortRequests == sendPermissionCohortMaxOwnedCalls {
			snapshot.Reasons |= 2
		}
		if s.permissionCohortBytes+cost > sendPermissionCohortMaxOwnedBytes {
			snapshot.Reasons |= 4
		}
		s.permissionCohortMu.Unlock()
		s.permissionCount("cohort_busy", 1)
		return fail(&permissionAdmissionRejectionError{snapshot: snapshot})
	}
	if c != nil && c.inputs+len(reads) > permissionBatchMaxReads {
		s.sealSendPermissionCohortLocked(c)
		c = nil
	}
	// A new arrival must not bypass older ready members.
	queued := s.permissionPendingHead != nil || c == nil && len(s.permissionCohorts) == sendPermissionCohortMaxActive
	fresh := c == nil && !queued
	// Ordinary sequential SENDs have two distinct mandatory facts. With no
	// concurrent work there is nothing to share, so keep bounded ownership but
	// avoid a timer, worker, copied inputs and result realignment. An explicit
	// test collection window continues to exercise the shared-cohort path.
	if fresh && len(s.permissionCohorts) == 0 && s.permissionCohortWindow == 0 &&
		(len(reads) == 1 || len(reads) == 2 && reads[0] != reads[1]) {
		var execution context.Context
		var cancel context.CancelFunc
		if d, ok := ctx.Deadline(); ok && !d.After(time.Now().Add(sendPermissionCohortMaxExecution)) {
			execution, cancel = context.WithCancel(ctx)
		} else {
			execution, cancel = context.WithTimeout(ctx, sendPermissionCohortMaxExecution)
		}
		c = &sendPermissionCohort{cancelFn: cancel, sealed: true}
		if s.permissionCohorts == nil {
			s.permissionCohorts = make(map[*sendPermissionCohort]struct{})
		}
		s.permissionCohorts[c] = struct{}{}
		s.permissionCohortWG.Add(1)
		s.permissionCohortRequests++
		s.permissionCohortBytes += cost
		s.permissionCohortOwned("cohorts", 1)
		s.permissionCohortOwned("calls", 1)
		s.permissionCohortOwned("budget_bytes", cost)
		s.permissionCohortMu.Unlock()
		defer func() {
			cancel()
			s.permissionCohortMu.Lock()
			delete(s.permissionCohorts, c)
			s.permissionCohortRequests--
			s.permissionCohortBytes -= cost
			s.permissionCohortOwned("cohorts", -1)
			s.permissionCohortOwned("calls", -1)
			s.permissionCohortOwned("budget_bytes", -cost)
			next := s.dispatchSendPermissionReadyLocked()
			s.permissionCohortMu.Unlock()
			s.startSendPermissionCohort(next)
			s.permissionCohortWG.Done()
		}()
		s.permissionCount("cohorts", 1)
		s.permissionCount("cohort_requests", 1)
		s.permissionCount("cohort_facts", len(reads))
		// Borrowed inputs remain caller-owned until this synchronous reader joins.
		// Close cancels this sealed owner and waits on the same ownership group.
		out := s.readSendPermissionMetadataBatchInto(execution, reads, dst)
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		return out
	}
	if fresh {
		c = s.newSendPermissionCohortLocked(time.Now().Add(window))
		s.permissionCollecting = c
	}
	m := s.acquireSendPermissionCohortMemberLocked(ctx, cost)
	var owned []PermissionMetadataRead
	if len(reads) <= len(m.inlineReads) {
		owned = m.inlineReads[:len(reads)]
	} else {
		owned = make([]PermissionMetadataRead, len(reads))
	}
	clonePermissionReadsInto(owned, reads)
	m.reads = owned
	if queued {
		m.prev = s.permissionPendingTail
		if m.prev == nil {
			s.permissionPendingHead = m
		} else {
			m.prev.next = m
		}
		s.permissionPendingTail = m
	} else {
		s.assignSendPermissionMemberLocked(c, m)
	}
	s.permissionCohortRequests++
	s.permissionCohortBytes += cost
	s.permissionCohortOwned("calls", 1)
	s.permissionCohortOwned("budget_bytes", cost)
	if !queued && (len(c.members) == sendPermissionCohortMaxCalls || c.inputs == permissionBatchMaxReads) {
		s.sealSendPermissionCohortLocked(c)
	}
	s.permissionCohortMu.Unlock()
	if fresh {
		s.startSendPermissionCohort(c)
	}
	waitDone := false
	select {
	case <-m.done:
		waitDone = true
	default:
	}
	if !waitDone {
		if ltn, ok := ctx.(permissionLocalTimerCancelNotifier); ok && m.cancelCh != nil {
			select {
			case <-m.cancelCh:
			default:
			}
			parentDone, installed, alreadyDone := ltn.InstallLocalTimerNotify(m.cancelWakeFn)
			if alreadyDone {
				waitDone = true
			} else if installed {
				select {
				case <-m.done:
				case <-m.cancelCh:
				case <-parentDone:
				}
				ltn.DetachLocalTimerNotify()
				waitDone = true
			}
		}
	}
	if !waitDone {
		if cn, ok := ctx.(permissionCancelNotifier); ok && m.cancelCh != nil {
			select {
			case <-m.cancelCh:
			default:
			}
			installed, alreadyDone := cn.InstallCancelNotify(m.cancelWakeFn)
			if alreadyDone {
				waitDone = true
			} else if installed {
				select {
				case <-m.done:
				case <-m.cancelCh:
				}
				cn.DetachCancelNotify()
				waitDone = true
			}
		}
	}
	if !waitDone {
		select {
		case <-m.done:
		case <-ctx.Done():
		}
	}
	s.permissionCohortMu.Lock()
	m.returned = true
	c = m.cohort
	var waitCohortDone chan struct{}
	var results []PermissionMetadataReadResult
	ownsResults := false
	if c == nil {
		if m.retired {
			// Either the cohort finished (and detached m.cohort) or pending drop
			// already completed; claim any published results and retire m.
			if m.published {
				results = m.results
				m.results = nil
				ownsResults = results != nil
			}
			s.releaseSendPermissionCohortMemberLocked(m)
			s.recycleSendPermissionCohortMemberLocked(m)
		} else if m.charged {
			// Pending work has never borrowed its inputs; drop them before refund.
			s.removeSendPermissionPendingLocked(m)
			s.dropSendPermissionPendingLocked(m)
		}
	} else {
		if m.live {
			m.live = false
			c.live--
		}
		if c.live == 0 && !c.finished {
			c.cancel()
			s.sealSendPermissionCohortLocked(c)
			if c.done == nil {
				c.done = make(chan struct{})
			}
			waitCohortDone = c.done
		}
		if m.published {
			results = m.results
			m.results = nil
			ownsResults = results != nil
		}
	}
	s.permissionCohortMu.Unlock()
	// The last canceled member owns the real execution join, even if its
	// provider ignores cancellation. Other live members keep that owner alive.
	if waitCohortDone != nil {
		<-waitCohortDone
	}
	if err := ctx.Err(); err != nil {
		if ownsResults {
			s.releasePermissionResultSlice(results)
		}
		return fail(err)
	}
	if len(results) == 0 {
		if ownsResults {
			s.releasePermissionResultSlice(results)
		}
		return fail(context.Canceled)
	}
	if cap(dst) >= len(results) {
		out := dst[:len(results)]
		copy(out, results)
		if ownsResults {
			s.releasePermissionResultSlice(results)
		}
		return out
	}
	return results
}

func (s *Store) acquireSendPermissionCohortMemberLocked(ctx context.Context, cost int) *sendPermissionCohortMember {
	var m *sendPermissionCohortMember
	if n := len(s.permissionMembers); n > 0 {
		m = s.permissionMembers[n-1]
		s.permissionMembers[n-1] = nil
		s.permissionMembers = s.permissionMembers[:n-1]
	} else if v := s.permissionMemberOverflowPool.Get(); v != nil {
		m = v.(*sendPermissionCohortMember)
	} else {
		m = &sendPermissionCohortMember{
			done:     make(chan struct{}, 1),
			cancelCh: make(chan struct{}, 1),
		}
		m.cancelWakeFn = func() {
			select {
			case m.cancelCh <- struct{}{}:
			default:
			}
		}
	}
	m.ctx = ctx
	m.bytes = cost
	m.live = true
	m.charged = true
	return m
}

func (s *Store) recycleSendPermissionCohortMemberLocked(m *sendPermissionCohortMember) {
	if m == nil || !m.returned || !m.retired {
		return
	}
	done := m.done
	cancelCh := m.cancelCh
	cancelWakeFn := m.cancelWakeFn
	select {
	case <-done:
	default:
	}
	if cancelCh != nil {
		select {
		case <-cancelCh:
		default:
		}
	}
	*m = sendPermissionCohortMember{done: done, cancelCh: cancelCh, cancelWakeFn: cancelWakeFn}
	if !s.permissionCohortClosed {
		if len(s.permissionMembers) < sendPermissionCohortMaxActive*2 {
			s.permissionMembers = append(s.permissionMembers, m)
		} else {
			s.permissionMemberOverflowPool.Put(m)
		}
	}
}

func (s *Store) recycleSendPermissionCohortLocked(c *sendPermissionCohort) {
	if c == nil || c.done != nil || s.permissionCohortClosed {
		return
	}
	execCtx := c.execCtx
	if execCtx != nil && execCtx.canRecycle() && len(s.permissionExecCtxPool) < sendPermissionCohortMaxActive {
		*execCtx = cohortExecContext{}
		s.permissionExecCtxPool = append(s.permissionExecCtxPool, execCtx)
	}
	if len(s.permissionCohortPool) >= sendPermissionCohortMaxActive {
		return
	}
	seal := c.seal
	if seal != nil {
		select {
		case <-seal:
		default:
		}
	}
	*c = sendPermissionCohort{seal: seal}
	s.permissionCohortPool = append(s.permissionCohortPool, c)
}

// newSendPermissionCohortLocked registers ownership before any launch or Close.
// A zero cutoff is an already-ready batch and never creates a collection timer.
func (s *Store) newSendPermissionCohortLocked(cutoff time.Time) *sendPermissionCohort {
	var c *sendPermissionCohort
	if n := len(s.permissionCohortPool); n > 0 {
		c = s.permissionCohortPool[n-1]
		s.permissionCohortPool[n-1] = nil
		s.permissionCohortPool = s.permissionCohortPool[:n-1]
	} else {
		c = &sendPermissionCohort{seal: make(chan struct{}, 1)}
	}
	var execCtx *cohortExecContext
	if n := len(s.permissionExecCtxPool); n > 0 {
		execCtx = s.permissionExecCtxPool[n-1]
		s.permissionExecCtxPool[n-1] = nil
		s.permissionExecCtxPool = s.permissionExecCtxPool[:n-1]
	} else {
		execCtx = &cohortExecContext{}
	}
	execCtx.store = s
	c.execCtx = execCtx
	c.collectUntil = cutoff
	c.members = c.inlineMembers[:0]
	if s.permissionCohorts == nil {
		s.permissionCohorts = make(map[*sendPermissionCohort]struct{})
	}
	s.permissionCohorts[c] = struct{}{}
	s.permissionCohortWG.Add(1)
	s.permissionCohortOwned("cohorts", 1)
	return c
}

func (s *Store) startSendPermissionCohort(c *sendPermissionCohort) {
	if c == nil {
		return
	}
	s.permissionCohortWorkers.dispatch(s, c)
}

func (s *Store) assignSendPermissionMemberLocked(c *sendPermissionCohort, m *sendPermissionCohortMember) {
	m.cohort = c
	c.members = append(c.members, m)
	c.inputs += len(m.reads)
	c.live++
}

// removeSendPermissionPendingLocked unlinks a caller without scanning or keeping
// canceled history. The caller still owns its reservation until references drop.
func (s *Store) removeSendPermissionPendingLocked(m *sendPermissionCohortMember) {
	if m.prev == nil {
		s.permissionPendingHead = m.next
	} else {
		m.prev.next = m.next
	}
	if m.next == nil {
		s.permissionPendingTail = m.prev
	} else {
		m.next.prev = m.prev
	}
	m.prev, m.next = nil, nil
}

func (s *Store) dropSendPermissionPendingLocked(m *sendPermissionCohortMember) {
	m.live = false
	m.retired = true
	m.reads = nil
	m.inlineReads = [8]PermissionMetadataRead{}
	s.releaseSendPermissionCohortMemberLocked(m)
	if !m.published {
		m.published = true
		m.signalDone()
	}
	if m.returned {
		s.recycleSendPermissionCohortMemberLocked(m)
	}
}

// dispatchSendPermissionReadyLocked fills one newly freed physical owner with
// the FIFO prefix. Ready callers never wait for another collection timer and
// deduplication cannot weaken the original-input limit or skip a large head.
func (s *Store) dispatchSendPermissionReadyLocked() *sendPermissionCohort {
	if s.permissionCohortClosed || len(s.permissionCohorts) >= sendPermissionCohortMaxActive {
		return nil
	}
	var c *sendPermissionCohort
	for m := s.permissionPendingHead; m != nil; m = s.permissionPendingHead {
		if m.ctx.Err() != nil {
			s.removeSendPermissionPendingLocked(m)
			s.dropSendPermissionPendingLocked(m)
			continue
		}
		if c != nil && (len(c.members) == sendPermissionCohortMaxCalls || c.inputs+len(m.reads) > permissionBatchMaxReads) {
			break
		}
		s.removeSendPermissionPendingLocked(m)
		if c == nil {
			c = s.newSendPermissionCohortLocked(time.Time{})
		}
		s.assignSendPermissionMemberLocked(c, m)
	}
	if c != nil {
		s.sealSendPermissionCohortLocked(c)
	}
	return c
}

// sealSendPermissionCohortLocked closes membership before any authority read.
func (s *Store) sealSendPermissionCohortLocked(c *sendPermissionCohort) {
	if c.sealed {
		return
	}
	c.sealed = true
	if s.permissionCollecting == c {
		s.permissionCollecting = nil
	}
	if c.seal != nil {
		select {
		case c.seal <- struct{}{}:
		default:
		}
	}
}

func (s *Store) acquirePermissionTimer(d time.Duration) *time.Timer {
	s.permissionCohortMu.Lock()
	if n := len(s.permissionTimers); n > 0 {
		t := s.permissionTimers[n-1]
		s.permissionTimers[n-1] = nil
		s.permissionTimers = s.permissionTimers[:n-1]
		s.permissionCohortMu.Unlock()
		t.Reset(d)
		return t
	}
	s.permissionCohortMu.Unlock()
	return time.NewTimer(d)
}

func (s *Store) releasePermissionTimer(t *time.Timer) {
	if t == nil {
		return
	}
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
	s.permissionCohortMu.Lock()
	if !s.permissionCohortClosed && len(s.permissionTimers) < sendPermissionCohortMaxActive {
		s.permissionTimers = append(s.permissionTimers, t)
	}
	s.permissionCohortMu.Unlock()
}

func (s *Store) acquirePermissionExecTimer() *cohortExecTimer {
	s.permissionExecTimerMu.Lock()
	if n := len(s.permissionExecTimers); n > 0 {
		pt := s.permissionExecTimers[n-1]
		s.permissionExecTimers[n-1] = nil
		s.permissionExecTimers = s.permissionExecTimers[:n-1]
		s.permissionExecTimerMu.Unlock()
		return pt
	}
	s.permissionExecTimerMu.Unlock()
	return &cohortExecTimer{}
}

func (s *Store) releasePermissionExecTimer(pt *cohortExecTimer) bool {
	if pt == nil {
		return false
	}
	if !pt.disarm() {
		return false
	}
	s.permissionExecTimerMu.Lock()
	if !s.permissionExecTimersClosed && len(s.permissionExecTimers) < sendPermissionCohortMaxActive {
		s.permissionExecTimers = append(s.permissionExecTimers, pt)
		s.permissionExecTimerMu.Unlock()
		return true
	}
	s.permissionExecTimerMu.Unlock()
	pt.stopForClose()
	return true
}

func (s *Store) acquirePermissionResultSlice(n int) []PermissionMetadataReadResult {
	if n <= 0 {
		return nil
	}
	if n > maxPooledPermissionResultCap {
		return make([]PermissionMetadataReadResult, n)
	}
	s.permissionCohortMu.Lock()
	if k := len(s.permissionResultSlices); k > 0 {
		sl := s.permissionResultSlices[k-1]
		s.permissionResultSlices[k-1] = nil
		s.permissionResultSlices = s.permissionResultSlices[:k-1]
		s.permissionCohortMu.Unlock()
		return sl[:n]
	}
	s.permissionCohortMu.Unlock()
	return make([]PermissionMetadataReadResult, n, maxPooledPermissionResultCap)
}

func (s *Store) releasePermissionResultSlice(sl []PermissionMetadataReadResult) {
	if cap(sl) == 0 || cap(sl) > maxPooledPermissionResultCap {
		return
	}
	full := sl[:cap(sl)]
	clear(full)
	s.permissionCohortMu.Lock()
	if !s.permissionCohortClosed && len(s.permissionResultSlices) < maxPooledPermissionResultSlices {
		s.permissionResultSlices = append(s.permissionResultSlices, full[:0])
	}
	s.permissionCohortMu.Unlock()
}

func (s *Store) runSendPermissionCohort(c *sendPermissionCohort) {
	if !c.collectUntil.IsZero() {
		if d := time.Until(c.collectUntil); d > 0 {
			timer := s.acquirePermissionTimer(d)
			select {
			case <-timer.C:
			case <-c.seal:
			}
			s.releasePermissionTimer(timer)
		}
	}
	s.permissionCohortMu.Lock()
	s.sealSendPermissionCohortLocked(c)
	members := c.members
	deadline := time.Now().Add(sendPermissionCohortMaxExecution)
	latest := time.Time{}
	noDeadline := false
	for _, m := range members {
		if m.ctx.Err() != nil {
			continue
		}
		if d, ok := m.ctx.Deadline(); ok {
			if d.After(latest) {
				latest = d
			}
		} else {
			noDeadline = true
		}
	}
	if !noDeadline && !latest.IsZero() && latest.Before(deadline) {
		deadline = latest
	}
	s.permissionCohortMu.Unlock()
	c.execCtx.setDeadline(deadline)
	cohortRecycled := false
	defer func() {
		if !cohortRecycled {
			c.execCtx.cancel()
		}
	}()
	var execution context.Context = c.execCtx
	var attempts sendtrace.PermissionAttempts
	var unique []PermissionMetadataRead
	// Single-member fast path: skip map + [][]destination overhead for the
	// common idle 1-member cohort while still deduplicating within the member.
	if len(members) == 1 {
		m := members[0]
		var (
			memberResults []PermissionMetadataReadResult
			dupMap        []int
			hasDup        bool
		)
		if m.ctx.Err() == nil {
			attempts.AddContext(m.ctx)
			memberResults = s.acquirePermissionResultSlice(len(m.reads))
			if len(m.reads) <= 8 {
				unique = m.reads
				for i := 1; i < len(m.reads); i++ {
					for j := 0; j < i; j++ {
						if m.reads[j] == m.reads[i] {
							hasDup = true
							break
						}
					}
					if hasDup {
						break
					}
				}
			} else {
				hasDup = true
			}
			if hasDup {
				unique = make([]PermissionMetadataRead, 0, len(m.reads))
				dupMap = make([]int, len(m.reads))
				indexes := make(map[PermissionMetadataRead]int, len(m.reads))
				for i, r := range m.reads {
					idx, ok := indexes[r]
					if !ok {
						idx = len(unique)
						indexes[r] = idx
						unique = append(unique, r)
					}
					dupMap[i] = idx
				}
			}
		}
		s.permissionCount("cohorts", 1)
		s.permissionCount("cohort_requests", 1)
		s.permissionCount("cohort_facts", len(unique))
		execution = attempts.WithContext(execution)
		if len(unique) > 0 && !hasDup {
			// Single non-duplicate member owns its entire aligned slice: write
			// directly into memberResults without allocating a per-fact callback
			// closure or locking permissionCohortMu per fact.
			memberResults = s.readSendPermissionMetadataBatchInto(execution, unique, memberResults)
			var abandoned []PermissionMetadataReadResult
			s.permissionCohortMu.Lock()
			if !m.returned && m.ctx.Err() == nil {
				m.results = memberResults
				m.published = true
				m.signalDone()
			} else {
				abandoned = memberResults
			}
			m.retired = true
			m.cohort = nil
			m.reads = nil
			m.inlineReads = [8]PermissionMetadataRead{}
			unique = nil
			m.ctx = nil
			if !m.published {
				m.published = true
				m.signalDone()
			}
			if m.returned {
				if m.results != nil {
					abandoned = m.results
					m.results = nil
				}
				s.releaseSendPermissionCohortMemberLocked(m)
				s.recycleSendPermissionCohortMemberLocked(m)
			}
			c.finished = true
			c.members = nil
			clear(c.inlineMembers[:])
			delete(s.permissionCohorts, c)
			s.permissionCohortOwned("cohorts", -1)
			c.cancel()
			if c.done != nil {
				close(c.done)
			} else {
				cohortRecycled = true
				s.recycleSendPermissionCohortLocked(c)
			}
			next := s.dispatchSendPermissionReadyLocked()
			s.permissionCohortMu.Unlock()
			if abandoned != nil {
				s.releasePermissionResultSlice(abandoned)
			}
			if next != nil {
				s.startSendPermissionCohort(next)
			}
			return
		}
		s.permissionCohortMu.Lock()
		m.results = memberResults
		m.pending = len(memberResults)
		s.permissionCohortMu.Unlock()
		s.readSendPermissionMetadataProgress(execution, unique, func(index int, fact PermissionMetadataReadResult) {
			s.permissionCohortMu.Lock()
			defer s.permissionCohortMu.Unlock()
			if m.returned || m.ctx.Err() != nil {
				return
			}
			if !hasDup {
				m.results[index] = fact
				m.pending--
			} else {
				for origIdx, uIdx := range dupMap {
					if uIdx == index {
						m.results[origIdx] = fact
						m.pending--
					}
				}
			}
			if m.pending == 0 {
				m.published = true
				m.signalDone()
			}
		})
		var abandoned []PermissionMetadataReadResult
		s.permissionCohortMu.Lock()
		m.retired = true
		m.cohort = nil
		m.reads = nil
		m.inlineReads = [8]PermissionMetadataRead{}
		unique = nil
		m.ctx = nil
		if !m.published {
			m.published = true
			m.signalDone()
		}
		if m.returned {
			abandoned = m.results
			m.results = nil
			s.releaseSendPermissionCohortMemberLocked(m)
			s.recycleSendPermissionCohortMemberLocked(m)
		}
		c.finished = true
		c.members = nil
		clear(c.inlineMembers[:])
		delete(s.permissionCohorts, c)
		s.permissionCohortOwned("cohorts", -1)
		c.cancel()
		if c.done != nil {
			close(c.done)
		} else {
			cohortRecycled = true
			s.recycleSendPermissionCohortLocked(c)
		}
		next := s.dispatchSendPermissionReadyLocked()
		s.permissionCohortMu.Unlock()
		if abandoned != nil {
			s.releasePermissionResultSlice(abandoned)
		}
		if next != nil {
			s.startSendPermissionCohort(next)
		}
		return
	}

	sc := s.borrowSendPermCohortRunScratch(c.inputs, len(members))
	unique = sc.unique
	indexes := sc.indexes
	// Store reverse links as a flat intrusive singly-linked list indexed by
	// unique fact index, eliminating one slice allocation per unique fact.
	destNodes := sc.destNodes
	destHeads := sc.destHeads
	results := sc.results
	for memberIndex, m := range members {
		if m.ctx.Err() != nil {
			continue
		}
		attempts.AddContext(m.ctx)
		results[memberIndex] = s.acquirePermissionResultSlice(len(m.reads))
		for i, r := range m.reads {
			index, ok := indexes[r]
			if !ok {
				index = len(unique)
				indexes[r] = index
				unique = append(unique, r)
				destHeads = append(destHeads, -1)
			}
			nodeIdx := int32(len(destNodes))
			destNodes = append(destNodes, cohortDestNode{
				dest: cohortDest{member: m, index: i},
				next: destHeads[index],
			})
			destHeads[index] = nodeIdx
		}
	}
	sc.unique = unique
	sc.destNodes = destNodes
	sc.destHeads = destHeads
	// Selected members keep their input/context ownership until the reader
	// joins. Assemble outside the shared admission lock; install only references
	// and counters under it before any result callbacks can run.
	s.permissionCohortMu.Lock()
	for i, m := range members {
		m.results = results[i]
		m.pending = len(results[i])
	}
	s.permissionCohortMu.Unlock()
	s.permissionCount("cohorts", 1)
	s.permissionCount("cohort_requests", len(members))
	s.permissionCount("cohort_facts", len(unique))
	// This existing reader retains per-Slot routing, independent failures and
	// the one stale-group retry. No cache or additional RPC retry is introduced.
	execution = attempts.WithContext(execution)
	sc.store = s
	s.readSendPermissionMetadataProgress(execution, unique, sc.publishFn)
	var abandoned [][]PermissionMetadataReadResult
	// Early publication does not refund shared physical ownership. Drop all
	// borrowed DTO/consumer references after the reader joins, before refunds.
	unique, indexes, destNodes, destHeads, results = nil, nil, nil, nil, nil
	s.releaseSendPermCohortRunScratch(sc)
	s.permissionCohortMu.Lock()
	for _, m := range members {
		m.retired = true
		m.cohort = nil
		m.reads = nil
		m.inlineReads = [8]PermissionMetadataRead{}
		m.ctx = nil
		if !m.published {
			m.published = true
			m.signalDone()
		}
		if m.returned {
			if m.results != nil {
				abandoned = append(abandoned, m.results)
				m.results = nil
			}
			s.releaseSendPermissionCohortMemberLocked(m)
			s.recycleSendPermissionCohortMemberLocked(m)
		}
	}
	c.finished = true
	c.members = nil
	clear(c.inlineMembers[:])
	delete(s.permissionCohorts, c)
	s.permissionCohortOwned("cohorts", -1)
	c.cancel()
	if c.done != nil {
		close(c.done)
	} else {
		cohortRecycled = true
		s.recycleSendPermissionCohortLocked(c)
	}
	next := s.dispatchSendPermissionReadyLocked()
	s.permissionCohortMu.Unlock()
	for _, sl := range abandoned {
		s.releasePermissionResultSlice(sl)
	}
	s.startSendPermissionCohort(next)
}

func (s *Store) releaseSendPermissionCohortMemberLocked(m *sendPermissionCohortMember) {
	if !m.charged {
		return
	}
	m.charged = false
	m.ctx = nil
	m.cohort = nil
	s.permissionCohortRequests--
	s.permissionCohortBytes -= m.bytes
	s.permissionCohortOwned("calls", -1)
	s.permissionCohortOwned("budget_bytes", -m.bytes)
}

// CloseSendPermissionReads closes admission, drops pending members, cancels
// every collecting or executing read, and joins workers before their transport/storage dependencies
// close. Repeated calls are safe; a Node restart creates a fresh Store.
func (s *Store) CloseSendPermissionReads() {
	if s == nil {
		return
	}
	s.permissionExecTimerMu.Lock()
	s.permissionExecTimersClosed = true
	execTimers := s.permissionExecTimers
	s.permissionExecTimers = nil
	s.permissionExecTimerMu.Unlock()
	for _, pt := range execTimers {
		if pt != nil {
			pt.stopForClose()
		}
	}
	s.permissionCohortMu.Lock()
	s.permissionCohortClosed = true
	for m := s.permissionPendingHead; m != nil; m = s.permissionPendingHead {
		s.removeSendPermissionPendingLocked(m)
		s.dropSendPermissionPendingLocked(m)
	}
	for c := range s.permissionCohorts {
		c.cancel()
		s.sealSendPermissionCohortLocked(c)
	}
	for entry := range s.permissionDirectCancels {
		entry.cancel()
	}
	timers := s.permissionTimers
	s.permissionTimers = nil
	clear(s.permissionResultSlices)
	s.permissionResultSlices = nil
	clear(s.permissionMembers)
	s.permissionMembers = nil
	for s.permissionMemberOverflowPool.Get() != nil {
	}
	clear(s.permissionCohortPool)
	s.permissionCohortPool = nil
	clear(s.permissionExecCtxPool)
	s.permissionExecCtxPool = nil
	s.permissionCohortMu.Unlock()
	for _, t := range timers {
		if t != nil {
			t.Stop()
		}
	}
	s.permissionCohortWG.Wait()
	s.permissionCohortWorkers.close()
	s.permissionBatchWorkers.close()
	s.runtimeMetaBatchWorkers.close()
	s.permissionRouteScratchMu.Lock()
	s.permissionRouteScratchClosed = true
	clear(s.permissionRouteScratchFree)
	s.permissionRouteScratchFree = nil
	clear(s.permissionCohortRunScratchFree)
	s.permissionCohortRunScratchFree = nil
	s.permissionRouteScratchMu.Unlock()
}
