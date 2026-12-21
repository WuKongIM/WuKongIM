package cluster

import (
	"context"
	"encoding/binary"
	"errors"
	"time"

	clusterchannels "github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/propose"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	metafsm "github.com/WuKongIM/WuKongIM/pkg/slot/fsm"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

const (
	defaultSlotStageMetaCreateSubmit = "meta_create_slot_propose_submit"
	defaultSlotStageMetaCreateWait   = "meta_create_slot_propose_wait"
	// slotProposalEnvelopeSize is [hashSlot:2][createdAtMS:8] before the Slot FSM command.
	slotProposalEnvelopeSize = 10
)

type defaultSlotRuntime interface {
	Propose(context.Context, multiraft.SlotID, []byte) (multiraft.Future, error)
	Status(multiraft.SlotID) (multiraft.Status, error)
}

// defaultSlotProposer adapts cluster propose payloads to Multi-Raft Slot proposals.
type defaultSlotProposer struct {
	// runtime is the local Slot Multi-Raft runtime.
	runtime defaultSlotRuntime
	// acquireAdmission linearizes ordinary Slot proposal admission against the
	// one-way source fence. The returned release must cover the runtime enqueue.
	acquireAdmission func() (release func(), err error)
	// contentEpoch reads the non-restored Controller epoch while admission is held.
	contentEpoch func(context.Context) (uint64, error)
	// metaCreateObserver receives one result at this authoritative proposal boundary.
	metaCreateObserver clusterchannels.MetaCreateObserver
	// leaderCoalescer optionally merges concurrent local and forwarded
	// person-directory Slot batch proposals arriving at this Slot leader.
	leaderCoalescer *personDirectorySlotCoalescer
}

type leaderSummaryReader interface {
	LeaderSummary(multiraft.SlotID) (multiraft.LeaderSummary, error)
}

// IsLocalLeader reports whether the local default Slot runtime leads slotID.
func (p defaultSlotProposer) IsLocalLeader(slotID uint32) bool {
	if p.runtime == nil {
		return false
	}
	if reader, ok := p.runtime.(leaderSummaryReader); ok {
		summary, err := reader.LeaderSummary(multiraft.SlotID(slotID))
		return err == nil && summary.Role == multiraft.RoleLeader
	}
	status, err := p.runtime.Status(multiraft.SlotID(slotID))
	return err == nil && status.Role == multiraft.RoleLeader
}

// Propose submits one decoded cluster Slot command to the local Multi-Raft runtime.
func (p defaultSlotProposer) Propose(ctx context.Context, slotID uint32, payload []byte) error {
	if p.leaderCoalescer == nil && p.runtime == nil {
		return propose.ErrInvalidRequest
	}
	hashSlot, command, err := propose.DecodePayloadView(payload)
	if err != nil {
		return err
	}
	return p.ProposeCommand(ctx, slotID, hashSlot, command)
}

// ProposeResult submits one decoded cluster Slot command and returns FSM apply bytes.
func (p defaultSlotProposer) ProposeResult(ctx context.Context, slotID uint32, payload []byte) ([]byte, error) {
	if p.runtime == nil {
		return nil, propose.ErrInvalidRequest
	}
	hashSlot, command, err := propose.DecodePayloadView(payload)
	if err != nil {
		return nil, err
	}
	return p.ProposeCommandResult(ctx, slotID, hashSlot, command)
}

// ProposeCommand submits an already-unwrapped command for hashSlot to local slotID.
func (p defaultSlotProposer) ProposeCommand(ctx context.Context, slotID uint32, hashSlot uint16, command []byte) error {
	if p.leaderCoalescer != nil {
		if kind := personDirCoalesceKindFromCommand(command); kind != personDirCoalesceNone {
			return p.leaderCoalescer.submitEncoded(ctx, kind, slotID, hashSlot, command)
		}
	}
	_, err := p.proposeCommand(ctx, slotID, hashSlot, command, false)
	return err
}

// ProposeCommandResult submits an already-unwrapped command for hashSlot to local slotID and returns FSM apply bytes.
func (p defaultSlotProposer) ProposeCommandResult(ctx context.Context, slotID uint32, hashSlot uint16, command []byte) ([]byte, error) {
	return p.proposeCommand(ctx, slotID, hashSlot, command, true)
}

func (p defaultSlotProposer) propose(ctx context.Context, slotID uint32, payload []byte, wantResult bool) ([]byte, error) {
	if p.runtime == nil {
		return nil, propose.ErrInvalidRequest
	}
	hashSlot, command, err := propose.DecodePayloadView(payload)
	if err != nil {
		return nil, err
	}
	return p.proposeCommand(ctx, slotID, hashSlot, command, wantResult)
}

func (p defaultSlotProposer) proposeCommand(ctx context.Context, slotID uint32, hashSlot uint16, command []byte, wantResult bool) ([]byte, error) {
	if p.runtime == nil {
		return nil, propose.ErrInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var err error
	metaCreate := metafsm.IsCreateChannelRuntimeMetaCommand(command)
	metaCreateCount := 0
	if metaCreate {
		metaCreateCount, err = metafsm.CreateChannelRuntimeMetaBatchCommandSize(command)
		if err != nil {
			return nil, err
		}
	}
	if observer := propose.StageObserverFromContext(ctx); observer != nil {
		ctx = multiraft.WithProposalStageObserver(ctx, defaultSlotProposalStageObserver{observer: observer})
	}
	if propose.ProposalClassFromContext(ctx) == propose.ProposalClassBackground {
		ctx = multiraft.WithProposalClass(ctx, multiraft.ProposalClassBackground)
	}
	release := func() {}
	if p.acquireAdmission != nil {
		release, err = p.acquireAdmission()
		if err != nil {
			return nil, err
		}
		if release == nil {
			release = func() {}
		}
	}
	if expected, edit, decodeErr := metafsm.MessageUpdateCommandEpoch(command); edit {
		if decodeErr != nil {
			release()
			return nil, decodeErr
		}
		if p.contentEpoch != nil {
			epoch, epochErr := p.contentEpoch(ctx)
			if epochErr != nil {
				release()
				return nil, epochErr
			}
			if expected != epoch {
				release()
				return []byte(`{"Status":"content_epoch_conflict"}`), nil
			}
		}
	}
	started := time.Now()
	future, err := p.runtime.Propose(ctx, multiraft.SlotID(slotID), multiraftPayload(hashSlot, command))
	release()
	propose.ObserveStage(ctx, defaultSlotStageMetaCreateSubmit, err, time.Since(started))
	if err != nil {
		return nil, mapMultiraftProposeError(err)
	}
	completionObserved := false
	if metaCreate && p.metaCreateObserver != nil {
		if completionFuture, ok := future.(multiraft.CompletionFuture); ok {
			completionObserved = completionFuture.ObserveCompletion(defaultSlotMetaCreateCompletionObserver{
				slotID:        slotID,
				expectedCount: metaCreateCount,
				observer:      p.metaCreateObserver,
			})
		}
	}
	started = time.Now()
	result, err := future.Wait(ctx)
	propose.ObserveStage(ctx, defaultSlotStageMetaCreateWait, err, time.Since(started))
	if err == nil {
		if applyErr := mapSlotApplyResult(command, result.Data); applyErr != nil {
			if !completionObserved {
				p.observeMetaCreateBatch(slotID, metaCreateCount, clusterchannels.MetaCreateError)
			}
			return nil, applyErr
		}
	}
	if err != nil {
		if !completionObserved && (ctx.Err() == nil || !errors.Is(err, ctx.Err())) {
			p.observeMetaCreateBatch(slotID, metaCreateCount, clusterchannels.MetaCreateError)
		}
		return nil, mapMultiraftProposeError(err)
	}
	if metaCreate && !completionObserved {
		defaultSlotMetaCreateCompletionObserver{
			slotID: slotID, expectedCount: metaCreateCount, observer: p.metaCreateObserver,
		}.ObserveFutureCompletion(result, nil)
	}
	if metaCreate {
		results, decodeErr := metafsm.DecodeCreateChannelRuntimeMetaBatchResult(result.Data)
		if decodeErr != nil {
			return nil, decodeErr
		}
		if len(results) != metaCreateCount {
			return nil, metadb.ErrCorruptValue
		}
	}
	if !wantResult {
		return nil, nil
	}
	return append([]byte(nil), result.Data...), nil
}

type defaultSlotMetaCreateCompletionObserver struct {
	slotID        uint32
	expectedCount int
	observer      clusterchannels.MetaCreateObserver
}

func (o defaultSlotMetaCreateCompletionObserver) ObserveFutureCompletion(result multiraft.Result, err error) {
	if o.observer == nil {
		return
	}
	if err != nil {
		o.observeRepeated(clusterchannels.MetaCreateError)
		return
	}
	results, decodeErr := metafsm.DecodeCreateChannelRuntimeMetaBatchResult(result.Data)
	if decodeErr != nil || len(results) != o.expectedCount {
		o.observeRepeated(clusterchannels.MetaCreateError)
		return
	}
	for _, result := range results {
		observed := clusterchannels.MetaCreateAlreadyExisting
		if result.Created {
			observed = clusterchannels.MetaCreateCreated
		}
		o.observer.ObserveChannelMetaCreate(o.slotID, observed)
	}
}

func (o defaultSlotMetaCreateCompletionObserver) observeRepeated(result clusterchannels.MetaCreateResult) {
	for i := 0; i < o.expectedCount; i++ {
		o.observer.ObserveChannelMetaCreate(o.slotID, result)
	}
}

func (p defaultSlotProposer) observeMetaCreateBatch(slotID uint32, count int, result clusterchannels.MetaCreateResult) {
	if p.metaCreateObserver == nil {
		return
	}
	for i := 0; i < count; i++ {
		p.metaCreateObserver.ObserveChannelMetaCreate(slotID, result)
	}
}

// multiraftPayload converts cluster's propose envelope into Multi-Raft's hash-slot envelope.
func multiraftPayload(hashSlot uint16, command []byte) []byte {
	return multiraftPayloadWithCreatedAt(hashSlot, time.Now().UTC().UnixMilli(), command)
}

func multiraftPayloadWithCreatedAt(hashSlot uint16, createdAtMS int64, command []byte) []byte {
	out := make([]byte, slotProposalEnvelopeSize+len(command))
	binary.BigEndian.PutUint16(out[:2], hashSlot)
	binary.BigEndian.PutUint64(out[2:slotProposalEnvelopeSize], uint64(createdAtMS))
	copy(out[slotProposalEnvelopeSize:], command)
	return out
}

// mapMultiraftProposeError preserves the public propose package error contract.
func mapMultiraftProposeError(err error) error {
	switch {
	case errors.Is(err, multiraft.ErrNotLeader):
		return propose.ErrNotLeader
	case errors.Is(err, multiraft.ErrBackgroundProposalThrottled):
		return propose.ErrBackgroundProposalThrottled
	case errors.Is(err, multiraft.ErrProposalBackpressure):
		return propose.ErrProposalBackpressure
	default:
		return err
	}
}

func mapSlotApplyResult(command []byte, result []byte) error {
	switch string(result) {
	case metafsm.ApplyResultStaleMeta:
		if !metafsm.IsChannelMigrationCommand(command) {
			return nil
		}
		return metadb.ErrStaleMeta
	default:
		return nil
	}
}

var _ propose.SlotRuntime = defaultSlotProposer{}
var _ propose.ResultSlotRuntime = defaultSlotProposer{}
var _ propose.DirectSlotRuntime = defaultSlotProposer{}

type defaultSlotProposalStageObserver struct {
	observer propose.StageObserver
}

func (o defaultSlotProposalStageObserver) ObserveProposalStage(stage string, result string, d time.Duration) {
	if o.observer != nil {
		o.observer.ObserveChannelAppendStage(stage, result, d)
	}
}
