package multiraft

import (
	"context"
	"errors"
	"fmt"
	"sort"

	raft "go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

func (r *Runtime) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	slots := make([]*slot, 0, len(r.slots))
	var completions []futureCompletion
	for _, g := range r.slots {
		slots = append(slots, g)
		g.mu.Lock()
		g.closed = true
		g.cancelAsyncCompactionLocked()
		completions = append(completions, g.failPendingLocked(ErrRuntimeClosed)...)
		g.mu.Unlock()
	}
	close(r.stopCh)
	r.mu.Unlock()
	dispatchFutureCompletions(completions)

	r.openWG.Wait()
	r.wg.Wait()
	r.closeReadWaves()
	r.closeReadBarrierPool()

	for _, g := range slots {
		var applyQueue *applyQueue
		if r.apply != nil {
			applyQueue = r.apply.closeSlot(g.id)
		}
		g.mu.Lock()
		g.waitIdleLocked()
		g.mu.Unlock()
		g.retireStorageCompletions()
		if r.apply != nil {
			r.apply.waitQueueRetired(g.id, applyQueue)
		}
	}
	r.compactionWG.Wait()
	r.drainCompactionSnapshotBufs()
	if r.apply != nil {
		r.apply.close()
	}
	if r.storage != nil {
		r.storage.close()
	}

	r.mu.Lock()
	r.slots = make(map[SlotID]*slot)
	r.mu.Unlock()
	return nil
}

func (r *Runtime) OpenSlot(ctx context.Context, opts SlotOptions) error {
	if err := validateSlotOptions(opts); err != nil {
		return err
	}

	if err := r.reserveOpen(opts.ID); err != nil {
		return err
	}
	defer r.finishOpen(opts.ID)
	g, err := newSlot(ctx, r.opts.NodeID, r.opts.Logger, r.opts.Raft, opts, r.opts.Observer, r.apply)
	if err != nil {
		return err
	}
	g.runtime = r
	g.readBarrierTracing = r.opts.ReadBarrierTracing
	r.attachStorage(g)

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.closed {
		return ErrRuntimeClosed
	}
	if _, exists := r.slots[opts.ID]; exists {
		return ErrSlotExists
	}
	r.slots[opts.ID] = g
	r.ensureWorkersForSlotsLocked()
	return nil
}

func (r *Runtime) BootstrapSlot(ctx context.Context, req BootstrapSlotRequest) error {
	if err := validateSlotOptions(req.Slot); err != nil {
		return err
	}
	if req.Campaign && !containsNodeID(req.Voters, r.opts.NodeID) {
		return fmt.Errorf("%w: local campaign node %d is not an initial voter", ErrInvalidOptions, r.opts.NodeID)
	}

	if err := r.reserveOpen(req.Slot.ID); err != nil {
		return err
	}
	defer r.finishOpen(req.Slot.ID)
	g, err := newSlot(ctx, r.opts.NodeID, r.opts.Logger, r.opts.Raft, req.Slot, r.opts.Observer, r.apply)
	if err != nil {
		return err
	}
	g.runtime = r
	g.readBarrierTracing = r.opts.ReadBarrierTracing
	r.attachStorage(g)

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrRuntimeClosed
	}
	if _, exists := r.slots[req.Slot.ID]; exists {
		r.mu.Unlock()
		return ErrSlotExists
	}
	r.slots[req.Slot.ID] = g
	if len(req.Voters) > 0 {
		peers := make([]raft.Peer, 0, len(req.Voters))
		for _, id := range req.Voters {
			peers = append(peers, raft.Peer{ID: uint64(id)})
		}
		if err := g.rawNode.Bootstrap(peers); err != nil {
			delete(r.slots, req.Slot.ID)
			r.mu.Unlock()
			return err
		}
		if req.Campaign || (len(req.Voters) == 1 && req.Voters[0] == r.opts.NodeID) {
			g.requestCampaignAfterReady()
		}
	}
	r.ensureWorkersForSlotsLocked()
	r.mu.Unlock()

	r.scheduler.enqueue(req.Slot.ID)
	return nil
}

func containsNodeID(nodeIDs []NodeID, target NodeID) bool {
	for _, nodeID := range nodeIDs {
		if nodeID == target {
			return true
		}
	}
	return false
}

func (r *Runtime) CloseSlot(ctx context.Context, slotID SlotID) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrRuntimeClosed
	}
	g, ok := r.slots[slotID]
	if !ok {
		r.mu.Unlock()
		return ErrSlotNotFound
	}
	g.mu.Lock()
	g.closed = true
	g.cancelAsyncCompactionLocked()
	completions := g.failPendingLocked(ErrSlotClosed)
	delete(r.slots, slotID)
	r.opening[slotID] = struct{}{}
	r.openWG.Add(1)
	defer r.finishOpen(slotID)
	r.mu.Unlock()
	g.mu.Unlock()
	r.removeDeferredCompaction(slotID)
	dispatchFutureCompletions(completions)
	var applyQueue *applyQueue
	if r.apply != nil {
		applyQueue = r.apply.closeSlot(slotID)
	}
	g.mu.Lock()
	g.waitIdleLocked()
	g.mu.Unlock()
	g.retireStorageCompletions()
	if r.apply != nil {
		r.apply.waitQueueRetired(slotID, applyQueue)
	}
	return nil
}

// ReloadSlot rebuilds one idle local Raft group from its durable storage.
// Maintenance restore calls this only after every replica has installed a
// replacement snapshot, so the in-memory Raft snapshot and FSM caches cannot
// retain the pre-restore generation.
func (r *Runtime) ReloadSlot(ctx context.Context, slotID SlotID) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrRuntimeClosed
	}
	current, ok := r.slots[slotID]
	if !ok {
		r.mu.Unlock()
		return ErrSlotNotFound
	}
	current.mu.Lock()
	current.closed = true
	current.cancelAsyncCompactionLocked()
	completions := current.failPendingLocked(ErrSlotClosed)
	delete(r.slots, slotID)
	r.opening[slotID] = struct{}{}
	r.openWG.Add(1)
	defer r.finishOpen(slotID)
	r.mu.Unlock()
	current.mu.Unlock()
	r.removeDeferredCompaction(slotID)
	dispatchFutureCompletions(completions)

	var applyQueue *applyQueue
	if r.apply != nil {
		applyQueue = r.apply.closeSlot(slotID)
	}
	current.mu.Lock()
	current.waitIdleLocked()
	current.mu.Unlock()
	current.retireStorageCompletions()
	if r.apply != nil {
		r.apply.waitQueueRetired(slotID, applyQueue)
	}

	replacement, err := newSlot(
		ctx,
		r.opts.NodeID,
		r.opts.Logger,
		r.opts.Raft,
		SlotOptions{
			ClusterID:    current.clusterID,
			ID:           slotID,
			Storage:      current.storage,
			StateMachine: current.stateMachine,
		},
		r.opts.Observer,
		r.apply,
	)
	if err != nil {
		return err
	}
	replacement.runtime = r
	replacement.readBarrierTracing = r.opts.ReadBarrierTracing
	r.attachStorage(replacement)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrRuntimeClosed
	}
	if _, exists := r.slots[slotID]; exists {
		r.mu.Unlock()
		return ErrSlotExists
	}
	r.slots[slotID] = replacement
	r.ensureWorkersForSlotsLocked()
	r.mu.Unlock()
	r.scheduler.enqueue(slotID)
	return nil
}

func (r *Runtime) Step(ctx context.Context, msg Envelope) error {
	if raft.IsLocalMsgTarget(msg.Message.From) || raft.IsLocalMsgTarget(msg.Message.To) {
		return ErrInvalidOptions
	}
	switch msg.Message.Type {
	case raftpb.MsgStorageAppend, raftpb.MsgStorageAppendResp, raftpb.MsgStorageApply, raftpb.MsgStorageApplyResp:
		return ErrInvalidOptions
	}
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return ErrRuntimeClosed
	}
	g, ok := r.slots[msg.SlotID]
	r.mu.RUnlock()
	if !ok {
		return ErrSlotNotFound
	}

	if err := g.enqueueRequest(msg.Message); err != nil {
		return err
	}
	r.scheduler.enqueue(msg.SlotID)
	return nil
}

func (r *Runtime) Propose(ctx context.Context, slotID SlotID, data []byte) (Future, error) {
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return nil, ErrRuntimeClosed
	}
	g, ok := r.slots[slotID]
	r.mu.RUnlock()
	if !ok {
		return nil, ErrSlotNotFound
	}

	fut := newFuture(proposalStageObserversFromContext(ctx))
	if err := g.enqueueControl(controlAction{
		kind:          controlPropose,
		data:          append([]byte(nil), data...),
		proposalClass: ProposalClassFromContext(ctx),
		future:        fut,
	}); err != nil {
		return nil, err
	}
	r.scheduler.enqueue(slotID)
	return fut, nil
}

func (r *Runtime) ChangeConfig(ctx context.Context, slotID SlotID, change ConfigChange) (Future, error) {
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return nil, ErrRuntimeClosed
	}
	g, ok := r.slots[slotID]
	r.mu.RUnlock()
	if !ok {
		return nil, ErrSlotNotFound
	}

	fut := newFuture(nil)
	if err := g.enqueueControl(controlAction{
		kind:   controlConfigChange,
		change: change,
		future: fut,
	}); err != nil {
		return nil, err
	}
	r.scheduler.enqueue(slotID)
	return fut, nil
}

func (r *Runtime) TransferLeadership(ctx context.Context, slotID SlotID, target NodeID) error {
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return ErrRuntimeClosed
	}
	g, ok := r.slots[slotID]
	r.mu.RUnlock()
	if !ok {
		return ErrSlotNotFound
	}

	if err := g.enqueueControl(controlAction{
		kind:   controlTransferLeader,
		target: target,
	}); err != nil {
		return err
	}
	r.scheduler.enqueue(slotID)
	return nil
}

// PreferredLeaderTransferDecision is the bounded result of one fresh strict
// preferred-leader safety check.
type PreferredLeaderTransferDecision string

const (
	PreferredLeaderTransferStaleIntent       PreferredLeaderTransferDecision = "stale_intent"
	PreferredLeaderTransferVoterMismatch     PreferredLeaderTransferDecision = "voter_mismatch"
	PreferredLeaderTransferJointConfig       PreferredLeaderTransferDecision = "joint_config"
	PreferredLeaderTransferInProgress        PreferredLeaderTransferDecision = "transfer_in_progress"
	PreferredLeaderTransferPreferredInactive PreferredLeaderTransferDecision = "preferred_inactive"
	PreferredLeaderTransferPreferredLagging  PreferredLeaderTransferDecision = "preferred_lagging"
	PreferredLeaderTransferStarted           PreferredLeaderTransferDecision = "transfer_started"
)

// PreferredLeaderTransferResult reports one strict check together with the
// fresh Raft leader and term observed by the owning Slot worker.
type PreferredLeaderTransferResult struct {
	// Decision is the bounded safety-check or transfer-started outcome.
	Decision PreferredLeaderTransferDecision
	// ObservedLeaderID is the leader in the worker's fresh RawNode status.
	ObservedLeaderID NodeID
	// ObservedTerm is the term paired with ObservedLeaderID.
	ObservedTerm uint64
	// RaftObserved distinguishes a fresh no-leader observation from paths that
	// returned before the owning Slot worker inspected RawNode status.
	RaftObserved bool
}

// PreferredLeaderTransferGuard linearizes Controller-intent invalidation with
// the final nonblocking Raft TransferLeader call. ExecuteIfCurrent must run the
// supplied action under the same guard used by the owner to invalidate the
// generation before applying newer intent. Implementations must invoke the
// action synchronously at most once, return promptly, and must not call back
// into Runtime or Slot APIs; the Slot worker waits for this method to return.
type PreferredLeaderTransferGuard interface {
	// Context is canceled when the guarded Controller-intent generation expires.
	Context() context.Context
	// ExecuteIfCurrent invokes action only while this generation is current.
	ExecuteIfCurrent(func()) bool
}

// TryTransferLeadershipToPreferred transfers leadership only when the caller's
// observed leader, term, and voter set still match, no transfer is already in
// progress, and the exact preferred voter is recently active and replicated
// through the current commit index. It never falls back to a different voter.
func (r *Runtime) TryTransferLeadershipToPreferred(
	ctx context.Context,
	slotID SlotID,
	expectedLeader NodeID,
	expectedTerm uint64,
	expectedVoters []NodeID,
	preferred NodeID,
	guard PreferredLeaderTransferGuard,
) (PreferredLeaderTransferResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return PreferredLeaderTransferResult{}, err
	}
	if guard == nil || guard.Context() == nil || guard.Context().Err() != nil {
		return PreferredLeaderTransferResult{Decision: PreferredLeaderTransferStaleIntent}, nil
	}
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return PreferredLeaderTransferResult{}, ErrRuntimeClosed
	}
	g, ok := r.slots[slotID]
	r.mu.RUnlock()
	if !ok {
		return PreferredLeaderTransferResult{}, ErrSlotNotFound
	}

	request := strictLeaderTransferRequest{
		ctx:            ctx,
		expectedLeader: expectedLeader,
		expectedTerm:   expectedTerm,
		expectedVoters: append([]NodeID(nil), expectedVoters...),
		target:         preferred,
		guard:          guard,
		resp:           make(chan strictLeaderTransferResponse, 1),
	}
	if err := g.enqueueControl(controlAction{kind: controlTransferLeader, strictTransfer: &request}); err != nil {
		return PreferredLeaderTransferResult{}, err
	}
	r.scheduler.enqueue(slotID)

	select {
	case response := <-request.resp:
		return response.result, response.err
	case <-ctx.Done():
		if request.cancel(ctx.Err()) {
			return PreferredLeaderTransferResult{}, ctx.Err()
		}
		// Crossing into executing commits only the already-fenced, non-blocking
		// RawNode transfer call. Wait for that result instead of reporting a
		// timeout no-op after the action has been issued.
		response := <-request.resp
		return response.result, response.err
	}
}

// ExpectLeaderTransfer marks an externally planned Slot leader transfer so observers can classify the next matching change.
func (r *Runtime) ExpectLeaderTransfer(ctx context.Context, slotID SlotID, target NodeID) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return ErrRuntimeClosed
	}
	g, ok := r.slots[slotID]
	r.mu.RUnlock()
	if !ok {
		return ErrSlotNotFound
	}
	g.expectLeaderTransfer(target)
	return nil
}

// CompactLog manually snapshots one local Slot and compacts its applied Raft entries.
func (r *Runtime) CompactLog(ctx context.Context, slotID SlotID) (LogCompactionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return LogCompactionResult{}, ErrRuntimeClosed
	}
	g, ok := r.slots[slotID]
	r.mu.RUnlock()
	if !ok {
		return LogCompactionResult{}, ErrSlotNotFound
	}

	req := logCompactionRequest{
		ctx:  ctx,
		resp: make(chan logCompactionResponse, 1),
	}
	if err := g.enqueueControl(controlAction{kind: controlCompactLog, compact: &req}); err != nil {
		return LogCompactionResult{}, err
	}
	r.scheduler.enqueue(slotID)

	select {
	case resp := <-req.resp:
		return resp.result, resp.err
	case <-ctx.Done():
		return LogCompactionResult{}, ctx.Err()
	}
}

// InstallExternalStateSnapshot persists the current FSM state at the exact
// applied Raft boundary even when ordinary log compaction is disabled or a
// snapshot already exists at that index. Maintenance restore uses this after
// replacing state outside the proposal path so restart cannot replay older
// state over the restored data.
func (r *Runtime) InstallExternalStateSnapshot(
	ctx context.Context,
	slotID SlotID,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return ErrRuntimeClosed
	}
	g, ok := r.slots[slotID]
	r.mu.RUnlock()
	if !ok {
		return ErrSlotNotFound
	}

	req := logCompactionRequest{
		ctx:      ctx,
		external: true,
		resp:     make(chan logCompactionResponse, 1),
	}
	if err := g.enqueueControl(controlAction{
		kind: controlCompactLog, compact: &req,
	}); err != nil {
		return err
	}
	r.scheduler.enqueue(slotID)

	select {
	case resp := <-req.resp:
		return resp.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// CaptureHashSlotSnapshot opens a pinned logical snapshot only while this
// worker is the leader in expectedLeaderTerm.
func (r *Runtime) CaptureHashSlotSnapshot(
	ctx context.Context,
	slotID SlotID,
	hashSlot uint16,
	expectedLeaderTerm uint64,
) (CapturedHashSlotSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CapturedHashSlotSnapshot{}, err
	}
	if expectedLeaderTerm == 0 {
		return CapturedHashSlotSnapshot{}, ErrNotLeader
	}
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return CapturedHashSlotSnapshot{}, ErrRuntimeClosed
	}
	g, ok := r.slots[slotID]
	r.mu.RUnlock()
	if !ok {
		return CapturedHashSlotSnapshot{}, ErrSlotNotFound
	}
	request := hashSlotSnapshotRequest{
		ctx:                ctx,
		hashSlot:           hashSlot,
		expectedLeaderTerm: expectedLeaderTerm,
		resp:               make(chan hashSlotSnapshotResponse, 1),
	}
	if err := g.enqueueControl(controlAction{kind: controlCaptureHashSlotSnapshot, backupSnapshot: &request}); err != nil {
		return CapturedHashSlotSnapshot{}, err
	}
	r.scheduler.enqueue(slotID)
	select {
	case response := <-request.resp:
		return response.result, response.err
	case <-ctx.Done():
		if request.finish(hashSlotSnapshotResponse{err: ctx.Err()}) {
			return CapturedHashSlotSnapshot{}, ctx.Err()
		}
		response := <-request.resp
		return response.result, response.err
	}
}

// LeaderSummary captures the scalar leadership view of one Slot without cloning
// membership slices or replication progress maps.
type LeaderSummary struct {
	SlotID SlotID
	// NodeID identifies the local Multi-Raft node owning this Slot observation.
	NodeID   NodeID
	LeaderID NodeID
	Term     uint64
	Role     Role
}

// LeaderSummary returns the current scalar leadership view of slotID without
// allocating membership or progress copies.
func (r *Runtime) LeaderSummary(slotID SlotID) (LeaderSummary, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.closed {
		return LeaderSummary{}, ErrRuntimeClosed
	}
	g, ok := r.slots[slotID]
	if !ok {
		return LeaderSummary{}, ErrSlotNotFound
	}
	summary, err := g.leaderSummary()
	if errors.Is(err, ErrSlotClosed) {
		return LeaderSummary{}, ErrSlotNotFound
	}
	return summary, err
}

func (r *Runtime) Status(slotID SlotID) (Status, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.closed {
		return Status{}, ErrRuntimeClosed
	}
	g, ok := r.slots[slotID]
	if !ok {
		return Status{}, ErrSlotNotFound
	}
	st, err := g.statusSnapshot()
	if errors.Is(err, ErrSlotClosed) {
		return Status{}, ErrSlotNotFound
	}
	return st, err
}

// FreshStatus reads one full Raft status on the owning Slot worker. Ordinary
// ticks keep using allocation-light BasicStatus refreshes.
func (r *Runtime) FreshStatus(ctx context.Context, slotID SlotID) (Status, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return Status{}, ErrRuntimeClosed
	}
	g, ok := r.slots[slotID]
	r.mu.RUnlock()
	if !ok {
		return Status{}, ErrSlotNotFound
	}
	request := freshStatusRequest{
		ctx:  ctx,
		resp: make(chan freshStatusResponse, 1),
	}
	if err := g.enqueueControl(controlAction{kind: controlFreshStatus, freshStatus: &request}); err != nil {
		return Status{}, err
	}
	r.scheduler.enqueue(slotID)
	select {
	case response := <-request.resp:
		return response.status, response.err
	case <-ctx.Done():
		if request.finish(freshStatusResponse{err: ctx.Err()}) {
			return Status{}, ctx.Err()
		}
		response := <-request.resp
		return response.status, response.err
	}
}

func (r *Runtime) Slots() []SlotID {
	r.mu.RLock()
	defer r.mu.RUnlock()

	ids := make([]SlotID, 0, len(r.slots))
	for id := range r.slots {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func validateSlotOptions(opts SlotOptions) error {
	if opts.ID == 0 || opts.Storage == nil || opts.StateMachine == nil {
		return ErrInvalidOptions
	}
	return nil
}

// reserveOpen fences duplicate and concurrent constructors before Restore.
func (r *Runtime) reserveOpen(id SlotID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ErrRuntimeClosed
	}
	if _, ok := r.slots[id]; ok {
		return ErrSlotExists
	}
	if _, ok := r.opening[id]; ok {
		return ErrSlotExists
	}
	if r.opening == nil {
		r.opening = make(map[SlotID]struct{})
	}
	r.opening[id] = struct{}{}
	r.openWG.Add(1)
	return nil
}
func (r *Runtime) finishOpen(id SlotID) {
	r.mu.Lock()
	delete(r.opening, id)
	r.mu.Unlock()
	r.openWG.Done()
}

func (r *Runtime) attachStorage(g *slot) {
	g.storagePipeline = r.storage
	g.storageNotify = func() { r.scheduler.enqueue(g.id) }
}
