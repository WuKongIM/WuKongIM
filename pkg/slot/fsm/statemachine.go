package fsm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

// Compile-time interface assertion.
var _ multiraft.BatchStateMachine = (*stateMachine)(nil)
var _ multiraft.DurableAppliedStateMachine = (*stateMachine)(nil)

type migrationRuntimePhase uint8

const (
	migrationPhaseSnapshot migrationRuntimePhase = iota
	migrationPhaseDelta
	migrationPhaseSwitching
	migrationPhaseDone
)

type migrationRuntimeState struct {
	target multiraft.SlotID
	phase  migrationRuntimePhase
}

type deltaReplayKey struct {
	hashSlot    uint16
	sourceSlot  multiraft.SlotID
	sourceIndex uint64
}

type pendingForwardDelta struct {
	target multiraft.SlotID
	cmd    multiraft.Command
}

type stateMachine struct {
	db                 *metadb.DB
	slot               uint64
	ownershipMu        sync.RWMutex
	ownedHashSlotList  []uint16
	ownedHashSlots     map[uint16]struct{}
	incomingDeltaSlots map[uint16]struct{}
	ownedDigest        [32]byte
	ownedDigestValid   bool
	legacyHashSlot     uint16
	allowLegacyDefault bool
	migrations         map[uint16]migrationRuntimeState
	forwardDelta       func(context.Context, multiraft.SlotID, multiraft.Command) error
	appliedDeltaMu     sync.Mutex
	appliedDelta       map[deltaReplayKey]struct{}
	// proofEncodeMu guards the reusable proof encoding scratch buffer used by
	// stageRecoveryCheckpoint so RecoveryCheckpoint JSON encoding avoids per-apply allocations.
	proofEncodeMu  sync.Mutex
	proofEncodeBuf []byte
}

// NewStateMachine creates a state machine for the given slot.
// It returns an error if db is nil or slot is zero.
func NewStateMachine(db *metadb.DB, slot uint64) (multiraft.StateMachine, error) {
	return newStateMachine(db, slot, []uint16{uint16(slot)}, true)
}

func NewStateMachineWithHashSlots(db *metadb.DB, slot uint64, hashSlots []uint16) (multiraft.StateMachine, error) {
	return newStateMachine(db, slot, hashSlots, false)
}

func newStateMachine(db *metadb.DB, slot uint64, hashSlots []uint16, allowLegacyDefault bool) (multiraft.StateMachine, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: db must not be nil", metadb.ErrInvalidArgument)
	}
	if slot == 0 {
		return nil, fmt.Errorf("%w: slot must not be zero", metadb.ErrInvalidArgument)
	}
	if len(hashSlots) == 0 {
		return nil, fmt.Errorf("%w: hash slots must not be empty", metadb.ErrInvalidArgument)
	}
	ownedHashSlotList, ownedHashSlots := normalizeOwnedHashSlots(hashSlots)
	return &stateMachine{
		db:                 db,
		slot:               slot,
		ownedHashSlotList:  ownedHashSlotList,
		ownedHashSlots:     ownedHashSlots,
		incomingDeltaSlots: make(map[uint16]struct{}),
		legacyHashSlot:     ownedHashSlotList[0],
		allowLegacyDefault: allowLegacyDefault,
		migrations:         make(map[uint16]migrationRuntimeState),
		appliedDelta:       make(map[deltaReplayKey]struct{}),
	}, nil
}

func normalizeOwnedHashSlots(hashSlots []uint16) ([]uint16, map[uint16]struct{}) {
	normalized := append([]uint16(nil), hashSlots...)
	sort.Slice(normalized, func(i, j int) bool {
		return normalized[i] < normalized[j]
	})
	ownedHashSlots := make(map[uint16]struct{}, len(normalized))
	deduped := normalized[:0]
	for _, hashSlot := range normalized {
		if _, exists := ownedHashSlots[hashSlot]; exists {
			continue
		}
		ownedHashSlots[hashSlot] = struct{}{}
		deduped = append(deduped, hashSlot)
	}
	return append([]uint16(nil), deduped...), ownedHashSlots
}

func (m *stateMachine) UpdateOwnedHashSlots(hashSlots []uint16) {
	if m == nil {
		return
	}
	ownedHashSlotList, ownedHashSlots := normalizeOwnedHashSlots(hashSlots)
	legacyHashSlot := uint16(0)
	if len(ownedHashSlotList) > 0 {
		legacyHashSlot = ownedHashSlotList[0]
	}

	m.ownershipMu.Lock()
	m.ownedHashSlotList = ownedHashSlotList
	m.ownedHashSlots = ownedHashSlots
	m.legacyHashSlot = legacyHashSlot
	m.ownedDigestValid = false
	m.ownershipMu.Unlock()
}

func (m *stateMachine) UpdateOutgoingDeltaTargets(targets map[uint16]multiraft.SlotID) {
	if m == nil {
		return
	}
	next := make(map[uint16]migrationRuntimeState, len(targets))
	for hashSlot, target := range targets {
		if target == 0 {
			continue
		}
		next[hashSlot] = migrationRuntimeState{
			target: target,
			phase:  migrationPhaseDelta,
		}
	}

	m.ownershipMu.Lock()
	m.migrations = next
	m.ownershipMu.Unlock()
}

func (m *stateMachine) UpdateIncomingDeltaHashSlots(hashSlots []uint16) {
	if m == nil {
		return
	}
	_, incoming := normalizeOwnedHashSlots(hashSlots)
	m.ownershipMu.Lock()
	m.incomingDeltaSlots = incoming
	m.ownedDigestValid = false
	m.ownershipMu.Unlock()
}

func (m *stateMachine) SetDeltaForwarder(fn func(context.Context, multiraft.SlotID, multiraft.Command) error) {
	if m == nil {
		return
	}
	m.ownershipMu.Lock()
	m.forwardDelta = fn
	m.ownershipMu.Unlock()
}

// Apply delegates to ApplyBatch with a single-element slice.
func (m *stateMachine) Apply(ctx context.Context, cmd multiraft.Command) ([]byte, error) {
	results, err := m.ApplyBatch(ctx, []multiraft.Command{cmd})
	if err != nil {
		return nil, err
	}
	return results[0], nil
}

func (m *stateMachine) ApplyBatch(ctx context.Context, cmds []multiraft.Command) ([][]byte, error) {
	wb := m.db.NewWriteBatch()
	defer wb.Close()

	results := make([][]byte, len(cmds))
	var appliedCommandsStack [8]command
	var appliedCommands []command
	if len(cmds) <= len(appliedCommandsStack) {
		appliedCommands = appliedCommandsStack[:len(cmds)]
	} else {
		appliedCommands = make([]command, len(cmds))
	}
	var pendingDeltaKeys []deltaReplayKey
	var pendingForwardDeltas []pendingForwardDelta
	var migrationMaintenance bool
	var pendingDeltaRecords map[metadb.AppliedHashSlotDelta]struct{}
	var pendingMigrationStates map[uint16]metadb.HashSlotMigrationState
commandLoop:
	for i, cmd := range cmds {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if cmd.SlotID != multiraft.SlotID(m.slot) {
			return nil, metadb.ErrInvalidArgument
		}
		hashSlot, err := m.resolveHashSlot(cmd)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve hash slot slot=%d command_hash_slot=%d command_type=%d", err, m.slot, cmd.HashSlot, commandTypeForDiagnostics(cmd.Data))
		}

		decoded, err := decodeCommand(cmd.Data)
		if err != nil {
			return nil, err
		}
		migrationMaintenance = migrationMaintenance || isMigrationMaintenanceCommand(decoded)
		applyHashSlots := commandApplyHashSlots(decoded, hashSlot)
		if _, ok := decoded.(scopedHashSlotCommand); ok {
			if err := m.validateCommandHashSlots(applyHashSlots); err != nil {
				return nil, fmt.Errorf("%w: validate command hash slots slot=%d command_hash_slot=%d command_type=%d", err, m.slot, cmd.HashSlot, commandTypeForDiagnostics(cmd.Data))
			}
		}
		if !isMigrationMaintenanceCommand(decoded) {
			for _, applyHashSlot := range applyHashSlots {
				fenced, err := m.isHashSlotFenced(ctx, applyHashSlot, pendingMigrationStates)
				if err != nil {
					return nil, err
				}
				if fenced {
					results[i] = applyResultHashSlotFencedBytes
					continue commandLoop
				}
			}
		}
		if ack, ok := decoded.(*ackMigrationOutboxCmd); ok {
			if err := m.applyMigrationOutboxAck(ctx, wb, hashSlot, ack, &pendingMigrationStates); err != nil {
				return nil, err
			}
			results[i] = applyResultOKBytes
			continue
		}
		if cleanup, ok := decoded.(*cleanupMigrationOutboxCmd); ok {
			if err := m.applyMigrationOutboxCleanup(ctx, wb, hashSlot, cleanup, pendingMigrationStates); err != nil {
				return nil, err
			}
			results[i] = applyResultOKBytes
			continue
		}
		var (
			shouldMarkAppliedDelta bool
			appliedDeltaKey        deltaReplayKey
			appliedDeltaRecord     metadb.AppliedHashSlotDelta
		)
		if applyDelta, ok := decoded.(*applyDeltaCmd); ok {
			appliedDeltaKey = deltaReplayKey{
				hashSlot:    hashSlot,
				sourceSlot:  applyDelta.SourceSlotID,
				sourceIndex: applyDelta.SourceIndex,
			}
			appliedDeltaRecord = metadb.AppliedHashSlotDelta{
				HashSlot:    hashSlot,
				SourceSlot:  uint64(applyDelta.SourceSlotID),
				SourceIndex: applyDelta.SourceIndex,
			}
			if _, ok := pendingDeltaRecords[appliedDeltaRecord]; ok {
				results[i] = applyResultOKBytes
				continue
			}
			applied, err := m.db.HasAppliedHashSlotDelta(ctx, appliedDeltaRecord)
			if err != nil {
				return nil, err
			}
			if applied {
				results[i] = applyResultOKBytes
				continue
			}
			shouldMarkAppliedDelta = true
		}
		if err := decoded.apply(wb, hashSlot); err != nil {
			if isStaleMetaResult(decoded, err) {
				// Staging may still remember a task that an earlier command in
				// this batch completes. Resolve against the committed prefix,
				// discarding any operations the rejected command already staged.
				_ = wb.Close()
				return m.applySplitBatchAfterStaleResult(ctx, cmds)
			}
			return nil, fmt.Errorf("%w: apply command slot=%d hash_slot=%d command_type=%d", err, m.slot, hashSlot, commandTypeForDiagnostics(cmd.Data))
		}
		if err := replayFormat1Policy(wb, hashSlot, decoded, cmd.Data); err != nil {
			return nil, err
		}
		if shouldMarkAppliedDelta {
			if err := wb.MarkAppliedHashSlotDelta(appliedDeltaRecord); err != nil {
				return nil, err
			}
			if pendingDeltaRecords == nil {
				pendingDeltaRecords = make(map[metadb.AppliedHashSlotDelta]struct{})
			}
			pendingDeltaRecords[appliedDeltaRecord] = struct{}{}
			pendingDeltaKeys = append(pendingDeltaKeys, appliedDeltaKey)
		}
		pendingForwards, err := m.stageMigrationMaintenanceForHashSlots(ctx, wb, cmd, hashSlot, applyHashSlots, decoded, &pendingMigrationStates)
		if err != nil {
			return nil, fmt.Errorf("%w: stage migration maintenance slot=%d hash_slot=%d command_type=%d", err, m.slot, hashSlot, commandTypeForDiagnostics(cmd.Data))
		}
		pendingForwardDeltas = append(pendingForwardDeltas, pendingForwards...)
		appliedCommands[i] = decoded
	}
	if len(cmds) > 0 && cmds[len(cmds)-1].Index > 0 {
		last := cmds[len(cmds)-1]
		var err error
		if migrationMaintenance {
			// Legacy migration commands can address non-owned partitions.
			// Keep global invalidation even if the final entry is ordinary.
			err = wb.SetSlotAppliedIndex(m.slot, last.Index)
		} else {
			err = m.stageRecoveryCheckpoint(wb, last)
		}
		if err != nil {
			return nil, err
		}
	}

	started := time.Now()
	err := wb.Commit()
	multiraft.ObserveProposalStage(ctx, "meta_create_slot_fsm_commit", err, time.Since(started))
	if err != nil {
		if isStaleMetaCommitError(err) {
			// Logical rejection occurs before physical commit. Release its staged
			// operations before rebuilding smaller, ordered batches.
			_ = wb.Close()
			return m.applySplitBatchAfterStaleResult(ctx, cmds)
		}
		return nil, err
	}
	m.markAppliedDeltas(pendingDeltaKeys)
	m.forwardCommittedDeltas(ctx, pendingForwardDeltas)
	for i, decoded := range appliedCommands {
		if decoded != nil {
			// Conditional mutation outcomes are resolved while the batch commits.
			results[i] = commandApplyResult(decoded)
			// Observe a real durable resolution, including a definite conflict,
			// separately from a caller that already abandoned its proposal future.
			if will, ok := decoded.(*mqttWillCASCmd); ok && will.payload.Will.Stage == metadb.MQTTWillExecuting && will.payload.Will.DispatchStage == metadb.MQTTWillDispatchStarted && will.payload.Will.ExecutionGeneration == 1 {
				// gofail: var wkMQTTWillStartedFSMComplete bool
				// _ = wkMQTTWillStartedFSMComplete
			}
			// Count durable second-generation resolution, including conflict,
			// without interpreting the abandoned caller as a dispatch grant.
			if will, ok := decoded.(*mqttWillCASCmd); ok && will.payload.Will.Stage == metadb.MQTTWillExecuting && will.payload.Will.DispatchStage == metadb.MQTTWillDispatchStarted && will.payload.Will.ExecutionGeneration == 2 {
				completeMatch := ""
				// gofail: var wkMQTTWillSecondCompleteMatch string
				// completeMatch = wkMQTTWillSecondCompleteMatch
				if will.payload.Will.Key.ClientID == completeMatch {
					// gofail: var wkMQTTWillSecondFSMComplete bool
					// _ = wkMQTTWillSecondFSMComplete
				}
			}
		}
	}
	return results, nil
}

// commitStaleAppliedIndex durably records a commit-time conditional no-op so
// recovery does not replay an already-resolved Raft entry.
func (m *stateMachine) commitStaleAppliedIndex(ctx context.Context, cmd multiraft.Command) error {
	if cmd.Index == 0 {
		return nil
	}
	wb := m.db.NewWriteBatch()
	defer wb.Close()
	if err := m.stageRecoveryCheckpoint(wb, cmd); err != nil {
		return err
	}
	started := time.Now()
	err := wb.Commit()
	multiraft.ObserveProposalStage(ctx, "meta_create_slot_fsm_stale_watermark_commit", err, time.Since(started))
	return err
}

// DurableAppliedIndex returns the last command index committed atomically with
// Slot FSM state.
func (m *stateMachine) DurableAppliedIndex(ctx context.Context) (uint64, error) {
	if m == nil || m.db == nil {
		return 0, metadb.ErrInvalidArgument
	}
	return m.db.SlotAppliedIndex(ctx, m.slot)
}

var (
	// Capacity-isolated immutable byte slices for standard FSM apply statuses
	// avoid per-command heap allocations while ensuring append() by any caller
	// allocates a fresh backing array.
	applyResultOKBytes             = []byte(ApplyResultOK)[:len(ApplyResultOK):len(ApplyResultOK)]
	applyResultHashSlotFencedBytes = []byte(ApplyResultHashSlotFenced)[:len(ApplyResultHashSlotFenced):len(ApplyResultHashSlotFenced)]
	applyResultStaleMetaBytes      = []byte(ApplyResultStaleMeta)[:len(ApplyResultStaleMeta):len(ApplyResultStaleMeta)]
)

func commandApplyResult(decoded command) []byte {
	if result, ok := decoded.(resultCommand); ok {
		return result.applyResult()
	}
	return applyResultOKBytes
}

func commandApplyHashSlots(decoded command, envelopeHashSlot uint16) []uint16 {
	if scoped, ok := decoded.(scopedHashSlotCommand); ok {
		hashSlots := scoped.applyHashSlots(envelopeHashSlot)
		if len(hashSlots) > 0 {
			return hashSlots
		}
	}
	return []uint16{envelopeHashSlot}
}

func (m *stateMachine) validateCommandHashSlots(hashSlots []uint16) error {
	if m == nil {
		return nil
	}
	m.ownershipMu.RLock()
	defer m.ownershipMu.RUnlock()
	for _, hashSlot := range hashSlots {
		if _, ok := m.ownedHashSlots[hashSlot]; !ok {
			return metadb.ErrInvalidArgument
		}
	}
	return nil
}

// applySplitBatchAfterStaleResult isolates conditional conflicts while keeping
// healthy replay ranges batched. The left half must finish durably before the
// right half observes its state; never parallelize these Raft-ordered writes.
// Only logical rejections before physical commit enter this path. Single-entry
// conflicts retain their durable no-op watermark after all staged writes close.
func (m *stateMachine) applySplitBatchAfterStaleResult(ctx context.Context, cmds []multiraft.Command) ([][]byte, error) {
	if len(cmds) == 1 {
		if err := m.commitStaleAppliedIndex(ctx, cmds[0]); err != nil {
			return nil, err
		}
		return [][]byte{applyResultStaleMetaBytes}, nil
	}
	middle := len(cmds) / 2
	left, err := m.ApplyBatch(ctx, cmds[:middle])
	if err != nil {
		return nil, err
	}
	right, err := m.ApplyBatch(ctx, cmds[middle:])
	if err != nil {
		return nil, err
	}
	return append(left, right...), nil
}

func isStaleMetaResult(cmd command, err error) bool {
	switch cmd.(type) {
	case *advanceChannelRetentionThroughSeqCmd:
		// Missing runtime metadata means the proposal was based on an observation
		// that is no longer current, so it is reported as the same stale no-op.
		return errors.Is(err, metadb.ErrStaleMeta) || errors.Is(err, metadb.ErrNotFound)
	case *createChannelMigrationTaskCmd:
		return errors.Is(err, metadb.ErrAlreadyExists)
	case *createChannelMigrationTaskWithRuntimeGuardCmd:
		return errors.Is(err, metadb.ErrStaleMeta) || errors.Is(err, metadb.ErrNotFound) || errors.Is(err, metadb.ErrAlreadyExists)
	case *claimChannelMigrationTaskCmd,
		*advanceChannelMigrationTaskCmd,
		*setChannelWriteFenceCmd,
		*resetChannelWriteFenceToPreCutoverCmd,
		*commitChannelLeaderTransferCmd,
		*addChannelLearnerCmd,
		*promoteLearnerAndRemoveReplicaCmd,
		*clearChannelWriteFenceCmd,
		*abortChannelMigrationCmd:
		return errors.Is(err, metadb.ErrStaleMeta) || errors.Is(err, metadb.ErrNotFound)
	case *addSubscribersCmd, *removeSubscribersCmd:
		return errors.Is(err, metadb.ErrStaleMeta)
	default:
		return false
	}
}

func isStaleMetaCommitError(err error) bool {
	return errors.Is(err, metadb.ErrStaleMeta) ||
		errors.Is(err, metadb.ErrNotFound) ||
		errors.Is(err, metadb.ErrAlreadyExists)
}

func commandTypeForDiagnostics(data []byte) uint8 {
	if len(data) < 2 || data[0] != commandVersion {
		return 0
	}
	return data[1]
}

func isMigrationMaintenanceCommand(decoded command) bool {
	switch decoded.(type) {
	case *applyDeltaCmd, *enterFenceCmd, *ackMigrationOutboxCmd, *cleanupMigrationOutboxCmd:
		return true
	default:
		return false
	}
}

func (m *stateMachine) resolveHashSlot(cmd multiraft.Command) (uint16, error) {
	if isApplyDeltaCommandData(cmd.Data) {
		decoded, err := decodeCommand(cmd.Data)
		if err != nil {
			return 0, err
		}
		applyDelta, ok := decoded.(*applyDeltaCmd)
		if !ok || applyDelta.HashSlot != cmd.HashSlot {
			return 0, metadb.ErrInvalidArgument
		}
		return applyDelta.HashSlot, nil
	}

	m.ownershipMu.RLock()
	defer m.ownershipMu.RUnlock()

	hashSlot := cmd.HashSlot
	if hashSlot == 0 && m.allowLegacyDefault {
		hashSlot = m.legacyHashSlot
	}
	if _, ok := m.ownedHashSlots[hashSlot]; ok {
		return hashSlot, nil
	}
	if isSourceMigrationMaintenanceCommandData(cmd.Data) {
		return hashSlot, nil
	}
	return 0, metadb.ErrInvalidArgument
}

func (m *stateMachine) isHashSlotFenced(ctx context.Context, hashSlot uint16, pendingStates map[uint16]metadb.HashSlotMigrationState) (bool, error) {
	if m == nil {
		return false, nil
	}
	state, ok := pendingStates[hashSlot]
	if !ok {
		var err error
		state, err = m.db.LoadHashSlotMigrationState(ctx, hashSlot)
		if errors.Is(err, metadb.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	if state.SourceSlot != m.slot || state.FenceIndex == 0 {
		return false, nil
	}
	m.ownershipMu.RLock()
	migration, ok := m.migrations[hashSlot]
	m.ownershipMu.RUnlock()
	if ok && migration.target != 0 && uint64(migration.target) != state.TargetSlot {
		return false, nil
	}
	return true, nil
}

func setPendingMigrationState(pendingStates *map[uint16]metadb.HashSlotMigrationState, hashSlot uint16, state metadb.HashSlotMigrationState) {
	if *pendingStates == nil {
		*pendingStates = make(map[uint16]metadb.HashSlotMigrationState)
	}
	(*pendingStates)[hashSlot] = state
}

func (m *stateMachine) applyMigrationOutboxAck(ctx context.Context, wb *metadb.WriteBatch, hashSlot uint16, ack *ackMigrationOutboxCmd, pendingStates *map[uint16]metadb.HashSlotMigrationState) error {
	if m == nil || ack == nil {
		return nil
	}
	if ack.HashSlot != hashSlot || uint64(ack.SourceSlot) != m.slot || ack.TargetSlot == 0 || ack.SourceIndex == 0 {
		return metadb.ErrInvalidArgument
	}
	state, ok := (*pendingStates)[hashSlot]
	if !ok {
		var err error
		state, err = m.db.LoadHashSlotMigrationState(ctx, hashSlot)
		if errors.Is(err, metadb.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	if state.SourceSlot != uint64(ack.SourceSlot) || state.TargetSlot != uint64(ack.TargetSlot) || ack.SourceIndex > state.LastOutboxIndex {
		return nil
	}
	if ack.SourceIndex > state.LastAckedIndex {
		state.LastAckedIndex = ack.SourceIndex
	}
	if err := wb.UpsertHashSlotMigrationState(state); err != nil {
		return err
	}
	if err := wb.DeleteHashSlotMigrationOutbox(hashSlot, uint64(ack.SourceSlot), uint64(ack.TargetSlot), ack.SourceIndex); err != nil {
		return err
	}
	setPendingMigrationState(pendingStates, hashSlot, state)
	return nil
}

func (m *stateMachine) applyMigrationOutboxCleanup(ctx context.Context, wb *metadb.WriteBatch, hashSlot uint16, cleanup *cleanupMigrationOutboxCmd, pendingStates map[uint16]metadb.HashSlotMigrationState) error {
	if m == nil || cleanup == nil {
		return nil
	}
	if cleanup.HashSlot != hashSlot || uint64(cleanup.SourceSlot) != m.slot || cleanup.TargetSlot == 0 || cleanup.ThroughIndex == 0 {
		return metadb.ErrInvalidArgument
	}
	state, ok := pendingStates[hashSlot]
	if !ok {
		var err error
		state, err = m.db.LoadHashSlotMigrationState(ctx, hashSlot)
		if err != nil && !errors.Is(err, metadb.ErrNotFound) {
			return err
		}
	}
	if state.SourceSlot == uint64(cleanup.SourceSlot) && state.TargetSlot == uint64(cleanup.TargetSlot) && state.LastOutboxIndex != 0 && state.LastOutboxIndex <= cleanup.ThroughIndex {
		if err := wb.DeleteHashSlotMigrationState(hashSlot); err != nil {
			return err
		}
		delete(pendingStates, hashSlot)
	}
	return wb.DeleteHashSlotMigrationOutboxThrough(hashSlot, uint64(cleanup.SourceSlot), uint64(cleanup.TargetSlot), cleanup.ThroughIndex)
}

func (m *stateMachine) stageMigrationMaintenanceForHashSlots(ctx context.Context, wb *metadb.WriteBatch, cmd multiraft.Command, envelopeHashSlot uint16, hashSlots []uint16, decoded command, pendingStates *map[uint16]metadb.HashSlotMigrationState) ([]pendingForwardDelta, error) {
	if fence, ok := decoded.(*enterFenceCmd); ok {
		pending, ok, err := m.stageMigrationFence(ctx, wb, cmd, envelopeHashSlot, fence, pendingStates)
		if err != nil || !ok {
			return nil, err
		}
		return []pendingForwardDelta{pending}, nil
	}
	var pending []pendingForwardDelta
	for _, hashSlot := range hashSlots {
		next, ok, err := m.stageMigrationOutbox(ctx, wb, cmd, hashSlot, decoded, pendingStates)
		if err != nil {
			return nil, err
		}
		if ok {
			pending = append(pending, next)
		}
	}
	return pending, nil
}

func (m *stateMachine) stageMigrationFence(ctx context.Context, wb *metadb.WriteBatch, cmd multiraft.Command, hashSlot uint16, fence *enterFenceCmd, pendingStates *map[uint16]metadb.HashSlotMigrationState) (pendingForwardDelta, bool, error) {
	if m == nil {
		return pendingForwardDelta{}, false, nil
	}
	migration, ok := m.migrationForFence(hashSlot, fence.Target)
	if !ok || migration.target == 0 {
		return pendingForwardDelta{}, false, metadb.ErrInvalidArgument
	}

	state, err := m.loadOrCreateMigrationState(ctx, wb, hashSlot, migration, *pendingStates)
	if err != nil {
		return pendingForwardDelta{}, false, err
	}
	if state.FenceIndex != 0 {
		return pendingForwardDelta{}, false, nil
	}

	state.Phase = uint8(migrationPhaseSwitching)
	state.FenceIndex = cmd.Index
	if cmd.Index > state.LastOutboxIndex {
		state.LastOutboxIndex = cmd.Index
	}
	row := metadb.HashSlotMigrationOutboxRow{
		HashSlot:    hashSlot,
		SourceSlot:  uint64(m.slot),
		TargetSlot:  uint64(migration.target),
		SourceIndex: cmd.Index,
		Data:        append([]byte(nil), cmd.Data...),
	}
	if err := wb.UpsertHashSlotMigrationOutbox(row); err != nil {
		return pendingForwardDelta{}, false, err
	}
	if err := wb.UpsertHashSlotMigrationState(state); err != nil {
		return pendingForwardDelta{}, false, err
	}
	setPendingMigrationState(pendingStates, hashSlot, state)

	if migration.phase < migrationPhaseDelta {
		return pendingForwardDelta{}, false, nil
	}
	forwardCmd := multiraft.Command{
		SlotID:   multiraft.SlotID(m.slot),
		HashSlot: hashSlot,
		Index:    cmd.Index,
		Term:     cmd.Term,
		Data:     append([]byte(nil), cmd.Data...),
	}
	return pendingForwardDelta{target: migration.target, cmd: forwardCmd}, true, nil
}

func (m *stateMachine) migrationForFence(hashSlot uint16, target multiraft.SlotID) (migrationRuntimeState, bool) {
	m.ownershipMu.RLock()
	migration, ok := m.migrations[hashSlot]
	m.ownershipMu.RUnlock()
	if ok && migration.target != 0 && migration.phase >= migrationPhaseDelta {
		return migration, true
	}
	if target == 0 {
		return migrationRuntimeState{}, false
	}
	return migrationRuntimeState{target: target, phase: migrationPhaseSnapshot}, true
}

func (m *stateMachine) stageMigrationOutbox(ctx context.Context, wb *metadb.WriteBatch, cmd multiraft.Command, hashSlot uint16, decoded command, pendingStates *map[uint16]metadb.HashSlotMigrationState) (pendingForwardDelta, bool, error) {
	if m == nil {
		return pendingForwardDelta{}, false, nil
	}
	if _, ok := decoded.(*applyDeltaCmd); ok {
		return pendingForwardDelta{}, false, nil
	}

	m.ownershipMu.RLock()
	migration, ok := m.migrations[hashSlot]
	m.ownershipMu.RUnlock()

	if !ok || (migration.phase != migrationPhaseDelta && migration.phase != migrationPhaseSwitching) {
		return pendingForwardDelta{}, false, nil
	}

	state, err := m.loadOrCreateMigrationState(ctx, wb, hashSlot, migration, *pendingStates)
	if err != nil {
		return pendingForwardDelta{}, false, err
	}

	row := metadb.HashSlotMigrationOutboxRow{
		HashSlot:    hashSlot,
		SourceSlot:  uint64(m.slot),
		TargetSlot:  uint64(migration.target),
		SourceIndex: cmd.Index,
		Data:        append([]byte(nil), cmd.Data...),
	}
	if err := wb.UpsertHashSlotMigrationOutbox(row); err != nil {
		return pendingForwardDelta{}, false, err
	}
	state.Phase = uint8(migration.phase)
	if cmd.Index > state.LastOutboxIndex {
		state.LastOutboxIndex = cmd.Index
	}
	if err := wb.UpsertHashSlotMigrationState(state); err != nil {
		return pendingForwardDelta{}, false, err
	}
	setPendingMigrationState(pendingStates, hashSlot, state)

	forwardCmd := multiraft.Command{
		SlotID:   cmd.SlotID,
		HashSlot: hashSlot,
		Index:    cmd.Index,
		Term:     cmd.Term,
		Data:     append([]byte(nil), cmd.Data...),
	}
	return pendingForwardDelta{target: migration.target, cmd: forwardCmd}, true, nil
}

func (m *stateMachine) loadOrCreateMigrationState(ctx context.Context, wb *metadb.WriteBatch, hashSlot uint16, migration migrationRuntimeState, pendingStates map[uint16]metadb.HashSlotMigrationState) (metadb.HashSlotMigrationState, error) {
	state, ok := pendingStates[hashSlot]
	if !ok {
		var err error
		state, err = m.db.LoadHashSlotMigrationState(ctx, hashSlot)
		if errors.Is(err, metadb.ErrNotFound) {
			state = metadb.HashSlotMigrationState{
				HashSlot:   hashSlot,
				SourceSlot: uint64(m.slot),
				TargetSlot: uint64(migration.target),
			}
		} else if err != nil {
			return metadb.HashSlotMigrationState{}, err
		}
	}
	if state.SourceSlot != uint64(m.slot) || state.TargetSlot != uint64(migration.target) {
		if err := wb.DeleteHashSlotMigrationState(hashSlot); err != nil {
			return metadb.HashSlotMigrationState{}, err
		}
		if err := wb.DeleteAllHashSlotMigrationOutbox(hashSlot); err != nil {
			return metadb.HashSlotMigrationState{}, err
		}
		state = metadb.HashSlotMigrationState{
			HashSlot:   hashSlot,
			SourceSlot: uint64(m.slot),
			TargetSlot: uint64(migration.target),
		}
	}
	return state, nil
}

func (m *stateMachine) forwardCommittedDeltas(ctx context.Context, pending []pendingForwardDelta) {
	if m == nil || len(pending) == 0 {
		return
	}
	m.ownershipMu.RLock()
	forwardDelta := m.forwardDelta
	m.ownershipMu.RUnlock()
	if forwardDelta == nil {
		return
	}
	for _, delta := range pending {
		_ = forwardDelta(ctx, delta.target, delta.cmd)
	}
}

// RestoreStartupSnapshot installs verified data before the Slot becomes
// discoverable. Runtime snapshot replacement retains the atomic Restore path.
func (m *stateMachine) RestoreStartupSnapshot(ctx context.Context, snap multiraft.Snapshot, reader io.ReadSeeker, size int64, report func(multiraft.RecoveryProgress)) error {
	if !m.recoveryIsolated() {
		return metadb.ErrInvalidArgument
	}
	m.ownershipMu.RLock()
	hashSlots := m.runtimeSnapshotHashSlotsLocked()
	m.ownershipMu.RUnlock()
	return m.db.MetaDB().RestoreStartupSnapshot(ctx, m.slot, snap.Index, hashSlots, reader, size, func(p metadb.SnapshotRestoreProgress) {
		if report != nil {
			report(multiraft.RecoveryProgress{Stage: p.Stage, Bytes: p.Bytes, TotalBytes: p.TotalBytes, Entries: p.Entries, TotalEntries: p.TotalEntries})
		}
	})
}

func (m *stateMachine) Restore(ctx context.Context, snap multiraft.Snapshot) error {
	m.ownershipMu.RLock()
	hashSlots := m.runtimeSnapshotHashSlotsLocked()
	m.ownershipMu.RUnlock()
	if err := m.db.ImportHashSlotSnapshot(ctx, metadb.SlotSnapshot{
		HashSlots: hashSlots,
		Data:      snap.Data,
	}); err != nil {
		return err
	}
	if snap.Index == 0 {
		return nil
	}
	wb := m.db.NewWriteBatch()
	defer wb.Close()
	if err := wb.SetSlotAppliedIndex(m.slot, snap.Index); err != nil {
		return err
	}
	return wb.Commit()
}

func (m *stateMachine) Snapshot(ctx context.Context) (multiraft.Snapshot, error) {
	return m.SnapshotWithPrefix(ctx, 0)
}

// SnapshotWithPrefix exports the owned hash-slot snapshot with prefixLen
// leading zero bytes reserved so Multi-Raft can stamp its envelope header in
// place without copying the full snapshot payload.
func (m *stateMachine) SnapshotWithPrefix(ctx context.Context, prefixLen int) (multiraft.Snapshot, error) {
	m.ownershipMu.RLock()
	hashSlots := m.runtimeSnapshotHashSlotsLocked()
	m.ownershipMu.RUnlock()

	snap, err := m.db.ExportHashSlotSnapshotWithPrefix(ctx, hashSlots, prefixLen)
	if err != nil {
		return multiraft.Snapshot{}, err
	}
	// ExportHashSlotSnapshotWithPrefix allocates a fresh caller-owned slice.
	return multiraft.Snapshot{
		Data: snap.Data,
	}, nil
}

type pinnedMetaSnapshot struct {
	pinned *metadb.PinnedHashSlotSnapshot
}

var _ multiraft.ReusablePinnedSnapshot = (*pinnedMetaSnapshot)(nil)

func (p *pinnedMetaSnapshot) MaterializeWithPrefix(ctx context.Context, prefixLen int) (multiraft.Snapshot, error) {
	return p.MaterializeWithPrefixInto(ctx, prefixLen, nil)
}

func (p *pinnedMetaSnapshot) MaterializeWithPrefixInto(ctx context.Context, prefixLen int, dst []byte) (multiraft.Snapshot, error) {
	if p == nil || p.pinned == nil {
		return multiraft.Snapshot{}, metadb.ErrInvalidArgument
	}
	snap, err := p.pinned.ExportWithPrefixInto(ctx, prefixLen, dst)
	if err != nil {
		return multiraft.Snapshot{}, err
	}
	return multiraft.Snapshot{Data: snap.Data}, nil
}

func (p *pinnedMetaSnapshot) Close() error {
	if p == nil || p.pinned == nil {
		return nil
	}
	return p.pinned.Close()
}

// PinSnapshot captures a point-in-time MetaDB snapshot of the currently owned
// hash slots without holding hash-slot locks across payload serialization.
func (m *stateMachine) PinSnapshot(ctx context.Context) (multiraft.PinnedSnapshot, error) {
	m.ownershipMu.RLock()
	hashSlots := m.runtimeSnapshotHashSlotsLocked()
	m.ownershipMu.RUnlock()

	pinned, err := m.db.PinHashSlotSnapshot(ctx, hashSlots)
	if err != nil {
		return nil, err
	}
	return &pinnedMetaSnapshot{pinned: pinned}, nil
}

var (
	_ multiraft.PrefixSnapshotStateMachine       = (*stateMachine)(nil)
	_ multiraft.PinnedSnapshotStateMachine       = (*stateMachine)(nil)
	_ multiraft.BorrowedApplyCommandStateMachine = (*stateMachine)(nil)
)

// SupportsBorrowedApplyCommandData reports that Apply and ApplyBatch decode and
// commit Command.Data synchronously and defensively copy any forwarded deltas,
// so Multi-Raft may back applied normal entries with a pooled storageWork slab.
func (m *stateMachine) SupportsBorrowedApplyCommandData() bool {
	return true
}

func (m *stateMachine) ExportHashSlotSnapshot(ctx context.Context, hashSlot uint16) (metadb.SlotSnapshot, error) {
	return m.db.ExportHashSlotSnapshot(ctx, []uint16{hashSlot})
}

// OpenHashSlotSnapshot pins and streams one currently owned logical hash slot.
func (m *stateMachine) OpenHashSlotSnapshot(ctx context.Context, hashSlot uint16) (io.ReadCloser, error) {
	m.ownershipMu.RLock()
	_, owned := m.ownedHashSlots[hashSlot]
	m.ownershipMu.RUnlock()
	if !owned {
		return nil, metadb.ErrInvalidArgument
	}
	return m.db.OpenBackupHashSlotSnapshot(ctx, []uint16{hashSlot})
}

func (m *stateMachine) ImportHashSlotSnapshot(ctx context.Context, snap metadb.SlotSnapshot) error {
	if err := m.db.ImportHashSlotSnapshotPreservingMigrationMeta(ctx, snap); err != nil {
		return err
	}
	m.addIncomingDeltaHashSlots(snap.HashSlots)
	return nil
}

func (m *stateMachine) addIncomingDeltaHashSlots(hashSlots []uint16) {
	if m == nil || len(hashSlots) == 0 {
		return
	}
	m.ownershipMu.Lock()
	defer m.ownershipMu.Unlock()
	if m.incomingDeltaSlots == nil {
		m.incomingDeltaSlots = make(map[uint16]struct{}, len(hashSlots))
	}
	for _, hashSlot := range hashSlots {
		m.incomingDeltaSlots[hashSlot] = struct{}{}
	}
	m.ownedDigestValid = false
}

func (m *stateMachine) ListHashSlotMigrationOutbox(ctx context.Context, hashSlot uint16, sourceSlot, targetSlot, afterSourceIndex uint64, limit int) ([]metadb.HashSlotMigrationOutboxRow, error) {
	if m == nil {
		return nil, metadb.ErrInvalidArgument
	}
	return m.db.ListHashSlotMigrationOutbox(ctx, hashSlot, sourceSlot, targetSlot, afterSourceIndex, limit)
}

func (m *stateMachine) LoadHashSlotMigrationState(ctx context.Context, hashSlot uint16) (metadb.HashSlotMigrationState, error) {
	if m == nil {
		return metadb.HashSlotMigrationState{}, metadb.ErrInvalidArgument
	}
	return m.db.LoadHashSlotMigrationState(ctx, hashSlot)
}

func (m *stateMachine) ListHashSlotMigrationStates(ctx context.Context) ([]metadb.HashSlotMigrationState, error) {
	if m == nil {
		return nil, metadb.ErrInvalidArgument
	}
	return m.db.ListHashSlotMigrationStates(ctx)
}

func (m *stateMachine) AckHashSlotMigrationOutbox(ctx context.Context, hashSlot uint16, sourceSlot, targetSlot, sourceIndex uint64) error {
	if m == nil {
		return metadb.ErrInvalidArgument
	}
	state, err := m.db.LoadHashSlotMigrationState(ctx, hashSlot)
	if err != nil {
		return err
	}
	if state.SourceSlot != sourceSlot || state.TargetSlot != targetSlot || sourceIndex == 0 || sourceIndex > state.LastOutboxIndex {
		return metadb.ErrInvalidArgument
	}
	if sourceIndex > state.LastAckedIndex {
		state.LastAckedIndex = sourceIndex
	}

	wb := m.db.NewWriteBatch()
	defer wb.Close()
	if err := wb.UpsertHashSlotMigrationState(state); err != nil {
		return err
	}
	if err := wb.DeleteHashSlotMigrationOutbox(hashSlot, sourceSlot, targetSlot, sourceIndex); err != nil {
		return err
	}
	return wb.Commit()
}

func (m *stateMachine) CleanupHashSlotMigrationOutbox(ctx context.Context, hashSlot uint16, sourceSlot, targetSlot, throughIndex uint64) error {
	if m == nil {
		return metadb.ErrInvalidArgument
	}
	if throughIndex == 0 {
		return metadb.ErrInvalidArgument
	}

	wb := m.db.NewWriteBatch()
	defer wb.Close()

	state, err := m.db.LoadHashSlotMigrationState(ctx, hashSlot)
	if err == nil && state.SourceSlot == sourceSlot && state.TargetSlot == targetSlot && state.LastOutboxIndex != 0 && state.LastOutboxIndex <= throughIndex {
		if err := wb.DeleteHashSlotMigrationState(hashSlot); err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, metadb.ErrNotFound) {
		return err
	}
	if err := wb.DeleteHashSlotMigrationOutboxThrough(hashSlot, sourceSlot, targetSlot, throughIndex); err != nil {
		return err
	}
	return wb.Commit()
}

func isApplyDeltaCommandData(data []byte) bool {
	return len(data) >= 2 && data[0] == commandVersion && data[1] == cmdTypeApplyDelta
}

func isSourceMigrationMaintenanceCommandData(data []byte) bool {
	if len(data) < 2 || data[0] != commandVersion {
		return false
	}
	return data[1] == cmdTypeEnterFence || data[1] == cmdTypeAckMigrationOutbox || data[1] == cmdTypeCleanupMigrationOutbox
}

func (m *stateMachine) runtimeSnapshotHashSlotsLocked() []uint16 {
	if m == nil {
		return nil
	}
	if len(m.incomingDeltaSlots) == 0 {
		return m.ownedHashSlotList
	}
	hashSlots := make([]uint16, 0, len(m.ownedHashSlotList)+len(m.incomingDeltaSlots))
	hashSlots = append(hashSlots, m.ownedHashSlotList...)
	for hashSlot := range m.incomingDeltaSlots {
		hashSlots = append(hashSlots, hashSlot)
	}
	normalized, _ := normalizeOwnedHashSlots(hashSlots)
	return normalized
}

func (m *stateMachine) markAppliedDeltas(keys []deltaReplayKey) {
	if m == nil || len(keys) == 0 {
		return
	}
	m.appliedDeltaMu.Lock()
	defer m.appliedDeltaMu.Unlock()
	for _, key := range keys {
		m.appliedDelta[key] = struct{}{}
	}
}

// NewStateMachineFactory returns a factory function suitable for Slot runtime composition.
func NewStateMachineFactory(db *metadb.DB) func(slotID multiraft.SlotID) (multiraft.StateMachine, error) {
	return func(slotID multiraft.SlotID) (multiraft.StateMachine, error) {
		return NewStateMachine(db, uint64(slotID))
	}
}

func NewHashSlotStateMachineFactory(db *metadb.DB) func(slotID multiraft.SlotID, hashSlots []uint16) (multiraft.StateMachine, error) {
	return func(slotID multiraft.SlotID, hashSlots []uint16) (multiraft.StateMachine, error) {
		return NewStateMachineWithHashSlots(db, uint64(slotID), hashSlots)
	}
}
