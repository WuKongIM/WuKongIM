package proxy

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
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

// cohortExecContext is embedded inside sendPermissionCohort so cohort execution
// avoids context.WithCancel, context.WithDeadline, cancel closures, and eager
// Done() channel allocations while preserving exact cancellation, deadline, and
// CloseSendPermissionReads timer draining semantics.
type cohortExecContext struct {
	store    *Store
	state    atomic.Uint32
	armed    atomic.Bool
	mu       sync.Mutex
	deadline time.Time
	done     chan struct{}
	closed   bool
	timer    *cohortExecTimer
	notify   func()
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
	pt.arm(c, remaining)
	return true
}

func (c *cohortExecContext) Done() <-chan struct{} {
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
	if c.notify != nil {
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
	c.notify = notify
	c.mu.Unlock()
	return true, false
}

// DetachCancelNotify unregisters the wake callback before the caller recycles
// its completion state.
func (c *cohortExecContext) DetachCancelNotify() {
	c.mu.Lock()
	c.notify = nil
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
	c.mu.Lock()
	pt := c.timer
	c.timer = nil
	notify := c.notify
	c.notify = nil
	if notify != nil {
		notify()
	}
	if !c.closed && c.done != nil {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()
	if pt != nil {
		c.store.releasePermissionExecTimer(pt)
	}
}

// sendPermissionCohort owns only a sealed batch's fresh raw facts, never policy
// decisions or a reusable result. All mutable ownership fields use the Store mu.
type sendPermissionCohort struct {
	// Arrival cutoff is checked under admission, even if timer scheduling lags.
	collectUntil  time.Time
	execCtx       cohortExecContext
	cancelFn      context.CancelFunc
	seal          chan struct{}
	done          chan struct{}
	inlineMembers [4]*sendPermissionCohortMember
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
	c.execCtx.cancel()
}

type sendPermissionCohortMember struct {
	// done publishes this member; cohort remains nil while it waits in FIFO.
	done        chan struct{}
	cohort      *sendPermissionCohort
	prev, next  *sendPermissionCohortMember
	ctx         context.Context
	inlineReads [4]PermissionMetadataRead
	reads       []PermissionMetadataRead
	results     []PermissionMetadataReadResult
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
	charged  bool
}

// ReadSendPermissionMetadataBatch reads an idle one/two-fact request immediately
// and collects concurrent callers in a bounded short window. Full execution
// retains ready callers in the same owned-data budget. Seal always precedes
// fresh barriers; late arrivals cannot consume an already executing result.
func (s *Store) ReadSendPermissionMetadataBatch(ctx context.Context, reads []PermissionMetadataRead) []PermissionMetadataReadResult {
	return s.ReadSendPermissionMetadataBatchInto(ctx, reads, nil)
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
	m := &sendPermissionCohortMember{ctx: ctx, done: make(chan struct{}), bytes: cost, live: true, charged: true}
	var owned []PermissionMetadataRead
	if len(reads) <= len(m.inlineReads) {
		owned = m.inlineReads[:len(reads)]
	} else {
		owned = make([]PermissionMetadataRead, len(reads))
	}
	for i, r := range reads {
		r.UID = strings.Clone(r.UID)
		r.ChannelID = strings.Clone(r.ChannelID)
		owned[i] = r
	}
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
	select {
	case <-m.done:
	case <-ctx.Done():
	}
	s.permissionCohortMu.Lock()
	m.returned = true
	c = m.cohort
	last := false
	if c == nil {
		// Pending work has never borrowed its inputs; drop them before refund.
		if m.charged {
			s.removeSendPermissionPendingLocked(m)
			s.dropSendPermissionPendingLocked(m)
		}
	} else {
		if m.live {
			m.live = false
			c.live--
		}
		last = c.live == 0 && !c.finished
		if last {
			c.cancel()
			s.sealSendPermissionCohortLocked(c)
		}
	}
	var results []PermissionMetadataReadResult
	ownsResults := false
	if m.published || (c != nil && c.finished) {
		results = m.results
		m.results = nil
		ownsResults = results != nil
	}
	if c != nil && c.finished {
		s.releaseSendPermissionCohortMemberLocked(m)
	}
	s.permissionCohortMu.Unlock()
	// The last canceled member owns the real execution join, even if its
	// provider ignores cancellation. Other live members keep that owner alive.
	if last {
		<-c.done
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

// newSendPermissionCohortLocked registers ownership before any launch or Close.
// A zero cutoff is an already-ready batch and never creates a collection timer.
func (s *Store) newSendPermissionCohortLocked(cutoff time.Time) *sendPermissionCohort {
	c := &sendPermissionCohort{
		execCtx:      cohortExecContext{store: s},
		seal:         make(chan struct{}),
		done:         make(chan struct{}),
		collectUntil: cutoff,
	}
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
	goruntimeregistry.SafeGo(goruntimeregistry.Default(), goruntimeregistry.TaskSlotPermissionBatch, func() {
		defer s.permissionCohortWG.Done()
		s.runSendPermissionCohort(c)
	})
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
	m.reads = nil
	m.inlineReads = [4]PermissionMetadataRead{}
	s.releaseSendPermissionCohortMemberLocked(m)
	close(m.done)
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
	close(c.seal)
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

func (s *Store) releasePermissionExecTimer(pt *cohortExecTimer) {
	if pt == nil {
		return
	}
	if !pt.disarm() {
		return
	}
	s.permissionExecTimerMu.Lock()
	if !s.permissionExecTimersClosed && len(s.permissionExecTimers) < sendPermissionCohortMaxActive {
		s.permissionExecTimers = append(s.permissionExecTimers, pt)
		s.permissionExecTimerMu.Unlock()
		return
	}
	s.permissionExecTimerMu.Unlock()
	pt.stopForClose()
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
	if !s.permissionCohortClosed && len(s.permissionResultSlices) < sendPermissionCohortMaxActive {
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
	defer c.execCtx.cancel()
	var execution context.Context = &c.execCtx
	var attempts sendtrace.PermissionAttempts
	var unique []PermissionMetadataRead
	// Reverse links cost one entry per original input (at most 4096), so
	// publication visits only the members consuming that fact, not all calls.
	type destination struct {
		member *sendPermissionCohortMember
		index  int
	}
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
				close(m.done)
			} else {
				abandoned = memberResults
			}
			m.reads = nil
			m.inlineReads = [4]PermissionMetadataRead{}
			unique = nil
			m.ctx = nil
			if m.returned {
				if m.results != nil {
					abandoned = m.results
					m.results = nil
				}
				s.releaseSendPermissionCohortMemberLocked(m)
			}
			if !m.published {
				m.published = true
				close(m.done)
			}
			c.finished = true
			c.members = nil
			c.inlineMembers = [4]*sendPermissionCohortMember{}
			delete(s.permissionCohorts, c)
			s.permissionCohortOwned("cohorts", -1)
			c.cancel()
			close(c.done)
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
				close(m.done)
			}
		})
		var abandoned []PermissionMetadataReadResult
		s.permissionCohortMu.Lock()
		m.reads = nil
		m.inlineReads = [4]PermissionMetadataRead{}
		unique = nil
		m.ctx = nil
		if m.returned {
			abandoned = m.results
			m.results = nil
			s.releaseSendPermissionCohortMemberLocked(m)
		}
		if !m.published {
			m.published = true
			close(m.done)
		}
		c.finished = true
		c.members = nil
		c.inlineMembers = [4]*sendPermissionCohortMember{}
		delete(s.permissionCohorts, c)
		s.permissionCohortOwned("cohorts", -1)
		c.cancel()
		close(c.done)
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

	unique = make([]PermissionMetadataRead, 0, c.inputs)
	indexes := make(map[PermissionMetadataRead]int, c.inputs)
	// Store reverse links as a flat intrusive singly-linked list indexed by
	// unique fact index, eliminating one slice allocation per unique fact.
	type destNode struct {
		dest destination
		next int32
	}
	destNodes := make([]destNode, 0, c.inputs)
	destHeads := make([]int32, 0, c.inputs)
	results := make([][]PermissionMetadataReadResult, len(members))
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
			destNodes = append(destNodes, destNode{
				dest: destination{member: m, index: i},
				next: destHeads[index],
			})
			destHeads[index] = nodeIdx
		}
	}
	// Selected members keep their input/context ownership until the reader
	// joins. Assemble outside the shared admission lock; install only references
	// and counters under it before any result callbacks can run.
	s.permissionCohortMu.Lock()
	for i, m := range members {
		m.results = results[i]
		m.pending = len(results[i])
	}
	results = nil
	s.permissionCohortMu.Unlock()
	s.permissionCount("cohorts", 1)
	s.permissionCount("cohort_requests", len(members))
	s.permissionCount("cohort_facts", len(unique))
	// This existing reader retains per-Slot routing, independent failures and
	// the one stale-group retry. No cache or additional RPC retry is introduced.
	execution = attempts.WithContext(execution)
	s.readSendPermissionMetadataProgress(execution, unique, func(index int, fact PermissionMetadataReadResult) {
		s.permissionCohortMu.Lock()
		defer s.permissionCohortMu.Unlock()
		for nodeIdx := destHeads[index]; nodeIdx >= 0; nodeIdx = destNodes[nodeIdx].next {
			target := destNodes[nodeIdx].dest
			m := target.member
			if m.returned || m.ctx.Err() != nil {
				continue
			}
			m.results[target.index] = fact
			m.pending--
			if m.pending == 0 {
				m.published = true
				close(m.done)
			}
		}
	})
	var abandoned [][]PermissionMetadataReadResult
	s.permissionCohortMu.Lock()
	for _, m := range members {
		m.reads = nil
		m.inlineReads = [4]PermissionMetadataRead{}
	}
	// Early publication does not refund shared physical ownership. Drop all
	// borrowed DTO/consumer references after the reader joins, before refunds.
	unique, indexes, destNodes, destHeads = nil, nil, nil, nil
	for _, m := range members {
		m.ctx = nil
		if m.returned {
			if m.results != nil {
				abandoned = append(abandoned, m.results)
				m.results = nil
			}
			s.releaseSendPermissionCohortMemberLocked(m)
		}
		if !m.published {
			m.published = true
			close(m.done)
		}
	}
	c.finished = true
	c.members = nil
	c.inlineMembers = [4]*sendPermissionCohortMember{}
	delete(s.permissionCohorts, c)
	s.permissionCohortOwned("cohorts", -1)
	c.cancel()
	close(c.done)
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
	timers := s.permissionTimers
	s.permissionTimers = nil
	clear(s.permissionResultSlices)
	s.permissionResultSlices = nil
	s.permissionCohortMu.Unlock()
	for _, t := range timers {
		if t != nil {
			t.Stop()
		}
	}
	s.permissionCohortWG.Wait()
}
