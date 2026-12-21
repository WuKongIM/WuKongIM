package channelappend

import (
	"context"
	"errors"
	"sync"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
)

const (
	channelTypePerson uint8 = 1
	channelTypeThread uint8 = 13
)

const (
	idempotencyFNV64aOffset = 14695981039346656037
	idempotencyFNV64aPrime  = 1099511628211
)

// preparedSend is one validated send item ready to enter the channel pending queue.
type preparedSend struct {
	// Index is the original item index inside the submitted batch.
	Index int
	// Context is the normalized per-item context used by later append attempts.
	Context context.Context
	// Deadline bounds future durable append for this item.
	Deadline time.Time
	// Command is the canonical send command after request/person channel normalization.
	Command SendCommand
	// ServerTimestampMS is the server timestamp assigned exactly once during prepare.
	ServerTimestampMS int64
	// serverAllocatedMessageID proves Command.MessageID came from ports.messageID during this preparation.
	serverAllocatedMessageID bool
	future                   *Future
}

type preparePorts struct {
	// commandChannels applies the deployment suffix without process-global state.
	commandChannels runtimechannelid.CommandCodec
	messageID       MessageIDAllocator
	authorizer      Authorizer
	idempotency     IdempotencyStore
	senderFence     SenderFenceValidator
	clock           Clock
}

type prepareOutcome struct {
	itemCount        int
	results          []SendBatchItemResult
	prepared         []preparedSend
	realtime         []preparedSend
	canonicalResults []canonicalTerminalResult
}

type allowAllAuthorizer struct{}

func (allowAllAuthorizer) AuthorizeSend(context.Context, SendCommand) (Decision, error) {
	return Decision{Allowed: true, Reason: ReasonSuccess}, nil
}

func prepareBatch(runtimeCtx context.Context, items []SendBatchItem, ports preparePorts, lookupIdempotency bool) prepareOutcome {
	outcome, _ := prepareBatchInto(nil, runtimeCtx, items, ports, lookupIdempotency)
	return outcome
}

// prepareBatchInto appends durable prepared items into preparedDst (owned by
// the caller's reusable scratch buffer) and returns both the prepareOutcome
// (with outcome.prepared capped to its exact subslice) and the updated backing
// buffer so single-writer passes avoid per-batch []preparedSend allocations.
func prepareBatchInto(preparedDst []preparedSend, runtimeCtx context.Context, items []SendBatchItem, ports preparePorts, lookupIdempotency bool) (prepareOutcome, []preparedSend) {
	var results []SendBatchItemResult
	start := len(preparedDst)
	if cap(preparedDst)-start < len(items) {
		next := make([]preparedSend, start, start+len(items))
		copy(next, preparedDst)
		preparedDst = next
	}
	var realtime []preparedSend
	var canonicalResults []canonicalTerminalResult

	for i, item := range items {
		ctx := item.Context
		if ctx == nil {
			ctx = context.Background()
		}
		effectCtx, dual := acquireItemContext(runtimeCtx, ctx)
		next, done := prepareSend(effectCtx, item.Command, ports, lookupIdempotency)
		releaseItemContext(dual)
		next.setItemMetadata(i, ctx, item.Deadline)
		if done {
			if results == nil {
				results = make([]SendBatchItemResult, len(items))
			}
			results[i] = SendBatchItemResult{
				Result:             next.result,
				Err:                next.err,
				PayloadNotRetained: item.Command.PayloadLease != nil,
			}
			if next.canonicalResult {
				canonicalResults = append(canonicalResults, canonicalTerminalResult{
					index:   i,
					command: next.command,
				})
			}
			continue
		}
		if next.realtime {
			realtime = append(realtime, next.item)
			continue
		}
		preparedDst = append(preparedDst, next.item)
	}

	end := len(preparedDst)
	var prepared []preparedSend
	if end > start {
		prepared = preparedDst[start:end:end]
	}
	return prepareOutcome{
		itemCount:        len(items),
		results:          results,
		prepared:         prepared,
		realtime:         realtime,
		canonicalResults: canonicalResults,
	}, preparedDst
}

type canonicalTerminalResult struct {
	index   int
	command SendCommand
}

func resolveThreadChannelForAppend(fromUID, channelID string, normalizePerson bool, codec runtimechannelid.CommandCodec) (string, runtimechannelid.ThreadChannel, error) {
	if codec.IsCommandChannel(channelID) {
		return "", runtimechannelid.ThreadChannel{}, ErrInvalidCommand
	}
	var (
		canonical string
		parsed    runtimechannelid.ThreadChannel
		err       error
	)
	if normalizePerson {
		canonical, parsed, err = runtimechannelid.NormalizeThreadChannelForUser(fromUID, channelID)
	} else {
		canonical, parsed, err = runtimechannelid.CanonicalizeThreadChannel(channelID)
	}
	if err != nil {
		return "", runtimechannelid.ThreadChannel{}, err
	}
	if codec.IsCommandChannel(parsed.ParentChannelID) {
		return "", runtimechannelid.ThreadChannel{}, ErrInvalidCommand
	}
	return canonical, parsed, nil
}

func preparedCommandMatchesTarget(target AuthorityTarget, cmd SendCommand) bool {
	if cmd.NoPersist && cmd.ChannelType == channelTypeThread {
		_, parsed, err := resolveThreadChannelForAppend(cmd.FromUID, cmd.ChannelID, cmd.NormalizePersonChannel, runtimechannelid.CommandCodec{})
		if err != nil {
			return false
		}
		return target.ChannelID.ID == parsed.ParentChannelID && target.ChannelID.Type == parsed.ParentChannelType
	}
	f := cmd.PersonDirectoryFence
	return target.ChannelID.ID == cmd.ChannelID && target.ChannelID.Type == cmd.ChannelType &&
		(f == (metadb.PersonDirectoryAppendFence{}) || (f.Valid() && f.ChannelEpoch == target.Epoch && f.LeaderEpoch == target.LeaderEpoch && f.RouteGeneration == target.RouteGeneration))
}

// dualCancelContext preserves itemCtx values/deadline while propagating both
// itemCtx and runtimeCtx cancellation without allocating a Done channel or
// context.AfterFunc callbacks unless Done() is actually observed.
type dualCancelContext struct {
	itemCtx    context.Context
	runtimeCtx context.Context

	mu         sync.Mutex
	canceled   bool
	doneClosed bool
	done       chan struct{}
	stopItem   func() bool
	stopRT     func() bool
}

func (c *dualCancelContext) Deadline() (time.Time, bool) {
	return c.itemCtx.Deadline()
}

func (c *dualCancelContext) Value(key any) any {
	return c.itemCtx.Value(key)
}

func (c *dualCancelContext) Err() error {
	if err := c.itemCtx.Err(); err != nil {
		return err
	}
	if c.runtimeCtx.Err() != nil {
		return context.Canceled
	}
	c.mu.Lock()
	canceled := c.canceled
	c.mu.Unlock()
	if canceled {
		return context.Canceled
	}
	return nil
}

func (c *dualCancelContext) Done() <-chan struct{} {
	c.mu.Lock()
	if c.done != nil {
		ch := c.done
		c.mu.Unlock()
		return ch
	}
	ch := make(chan struct{})
	c.done = ch
	if c.canceled || c.itemCtx.Err() != nil || c.runtimeCtx.Err() != nil {
		c.doneClosed = true
		close(ch)
		c.mu.Unlock()
		return ch
	}
	c.mu.Unlock()
	var stopItem func() bool
	if c.itemCtx.Done() != nil {
		stopItem = context.AfterFunc(c.itemCtx, c.closeDone)
	}
	stopRT := context.AfterFunc(c.runtimeCtx, c.closeDone)
	c.mu.Lock()
	if c.doneClosed || c.canceled {
		c.mu.Unlock()
		if stopItem != nil {
			stopItem()
		}
		stopRT()
		return ch
	}
	c.stopItem = stopItem
	c.stopRT = stopRT
	c.mu.Unlock()
	return ch
}

func (c *dualCancelContext) closeDone() {
	c.mu.Lock()
	if c.done != nil && !c.doneClosed {
		c.doneClosed = true
		close(c.done)
	}
	stopItem, stopRT := c.stopItem, c.stopRT
	c.stopItem, c.stopRT = nil, nil
	c.mu.Unlock()
	if stopItem != nil {
		stopItem()
	}
	if stopRT != nil {
		stopRT()
	}
}

func (c *dualCancelContext) cancel() {
	c.mu.Lock()
	c.canceled = true
	if c.done != nil && !c.doneClosed {
		c.doneClosed = true
		close(c.done)
	}
	stopItem, stopRT := c.stopItem, c.stopRT
	c.stopItem, c.stopRT = nil, nil
	c.mu.Unlock()
	if stopItem != nil {
		stopItem()
	}
	if stopRT != nil {
		stopRT()
	}
}

var dualCancelContextPool = sync.Pool{
	New: func() any {
		return new(dualCancelContext)
	},
}

func acquireItemContext(runtimeCtx context.Context, itemCtx context.Context) (context.Context, *dualCancelContext) {
	if itemCtx == nil {
		itemCtx = context.Background()
	}
	if runtimeCtx == nil || runtimeCtx.Done() == nil {
		return itemCtx, nil
	}
	if itemCtx == context.Background() || itemCtx == context.TODO() {
		return runtimeCtx, nil
	}
	dual := dualCancelContextPool.Get().(*dualCancelContext)
	dual.itemCtx = itemCtx
	dual.runtimeCtx = runtimeCtx
	dual.canceled = false
	dual.doneClosed = false
	dual.done = nil
	dual.stopItem = nil
	dual.stopRT = nil
	return dual, dual
}

func releaseItemContext(dual *dualCancelContext) {
	if dual == nil {
		return
	}
	dual.mu.Lock()
	dual.canceled = true
	if dual.done != nil {
		// Done() was observed; close the channel and retire this instance so no
		// late Done() reader can observe a pooled reset.
		if !dual.doneClosed {
			dual.doneClosed = true
			close(dual.done)
		}
		stopItem, stopRT := dual.stopItem, dual.stopRT
		dual.stopItem, dual.stopRT = nil, nil
		dual.mu.Unlock()
		if stopItem != nil {
			stopItem()
		}
		if stopRT != nil {
			stopRT()
		}
		return
	}
	dual.itemCtx = nil
	dual.runtimeCtx = nil
	dual.canceled = false
	dual.mu.Unlock()
	dualCancelContextPool.Put(dual)
}

func prepareItemContext(runtimeCtx context.Context, itemCtx context.Context) (context.Context, context.CancelFunc) {
	ctx, dual := acquireItemContext(runtimeCtx, itemCtx)
	if dual == nil {
		return ctx, noopCancel
	}
	return ctx, dual.cancel
}

func noopCancel() {}

type prepareSendResult struct {
	item            preparedSend
	result          SendResult
	err             error
	command         SendCommand
	canonicalResult bool
	realtime        bool
}

func (r *prepareSendResult) setItemMetadata(index int, ctx context.Context, deadline time.Time) {
	r.item.Index = index
	r.item.Context = ctx
	r.item.Deadline = deadline
}

func prepareSend(ctx context.Context, cmd SendCommand, ports preparePorts, lookupIdempotency bool) (prepareSendResult, bool) {
	if cmd.FromUID == "" {
		return prepareSendResult{result: SendResult{Reason: ReasonAuthFail}}, true
	}
	// MQTT content may be empty; native and AgentGroup sends still require a body. Validate the
	// complete provenance before any scoped/transient branch can allocate an ID.
	if !validSendPublication(cmd.PublicationMetadata) || (len(cmd.Payload) == 0 && !allowsEmptySendPayload(cmd.PublicationMetadata)) {
		return prepareSendResult{result: SendResult{Reason: ReasonInvalidRequest}}, true
	}
	if cmd.RequestScoped || (len(cmd.MessageScopedUIDs) > 0 && cmd.ChannelID == "") {
		return prepareRequestScopedSend(ctx, cmd, ports, lookupIdempotency)
	}
	if cmd.ChannelID == "" || cmd.ChannelType == 0 {
		return prepareSendResult{result: SendResult{Reason: ReasonInvalidRequest}}, true
	}
	if cmd.NoPersist {
		return prepareNoPersistSend(ctx, cmd, ports, true)
	}
	return prepareCanonicalSend(ctx, cmd, ports, true, lookupIdempotency)
}

func prepareRequestScopedSend(ctx context.Context, cmd SendCommand, ports preparePorts, lookupIdempotency bool) (prepareSendResult, bool) {
	if !cmd.SyncOnce {
		return prepareSendResult{err: ErrRequestSubscribersRequireSyncOnce}, true
	}
	if cmd.ChannelID != "" {
		return prepareSendResult{err: ErrRequestSubscribersConflictChannel}, true
	}
	scoped, err := ports.commandChannels.RequestSubscriberChannelFor(cmd.MessageScopedUIDs)
	if err != nil {
		if errors.Is(err, runtimechannelid.ErrRequestSubscribersRequired) {
			return prepareSendResult{err: ErrRequestSubscribersRequired}, true
		}
		return prepareSendResult{err: err}, true
	}
	cmd.ChannelID = scoped.CommandChannelID
	cmd.ChannelType = scoped.ChannelType
	cmd.MessageScopedUIDs = scoped.Subscribers
	cmd.NormalizePersonChannel = false
	if cmd.NoPersist {
		return prepareNoPersistRealtimeSend(ctx, cmd, ports, false)
	}
	return prepareCanonicalSend(ctx, cmd, ports, false, lookupIdempotency)
}

func prepareCanonicalSend(ctx context.Context, cmd SendCommand, ports preparePorts, normalizePerson bool, lookupIdempotency bool) (prepareSendResult, bool) {
	nextCmd, result, done := prepareValidatedCommand(ctx, cmd, ports, normalizePerson)
	if done {
		return result, true
	}
	cmd = nextCmd
	if cmd.SyncOnce {
		cmd.ChannelID = ports.commandChannels.ToCommandChannel(cmd.ChannelID)
	}
	if lookupIdempotency {
		if existing, ok, err := lookupIdempotentSend(ctx, cmd, ports); err != nil {
			return prepareSendResult{err: err}, true
		} else if ok {
			return prepareSendResult{result: existing, command: cmd, canonicalResult: true}, true
		}
	}
	return prepareAllocatedSend(cmd, ports, false)
}

func prepareNoPersistSend(ctx context.Context, cmd SendCommand, ports preparePorts, normalizePerson bool) (prepareSendResult, bool) {
	sourceChannelID, alreadyCommandChannel := ports.commandChannels.FromCommandChannel(cmd.ChannelID)
	cmd.ChannelID = sourceChannelID
	// Ordinary transient sends retain their source Channel authority and recipients.
	if cmd.SyncOnce || alreadyCommandChannel {
		cmd.ChannelID = ports.commandChannels.ToCommandChannel(cmd.ChannelID)
	}
	return prepareNoPersistRealtimeSend(ctx, cmd, ports, normalizePerson)
}

func prepareNoPersistRealtimeSend(ctx context.Context, cmd SendCommand, ports preparePorts, normalizePerson bool) (prepareSendResult, bool) {
	nextCmd, result, done := prepareValidatedCommand(ctx, cmd, ports, normalizePerson)
	if done {
		return result, true
	}
	cmd = nextCmd
	return prepareAllocatedSend(cmd, ports, true)
}

func prepareValidatedCommand(ctx context.Context, cmd SendCommand, ports preparePorts, normalizePerson bool) (SendCommand, prepareSendResult, bool) {
	if err := ctx.Err(); err != nil {
		return cmd, prepareSendResult{err: err}, true
	}
	if ports.senderFence != nil {
		if err := ports.senderFence.ValidateSender(ctx, cmd); err != nil {
			return cmd, prepareSendResult{err: err}, true
		}
	}
	if ports.authorizer != nil {
		decision, err := ports.authorizer.AuthorizeSend(ctx, cmd)
		if err != nil {
			return cmd, prepareSendResult{err: err}, true
		}
		if !decision.Allowed {
			reason := decision.Reason
			if reason == ReasonSuccess {
				reason = ReasonInvalidRequest
			}
			return cmd, prepareSendResult{result: SendResult{Reason: reason}}, true
		}
	}
	if cmd.ChannelType == channelTypeThread {
		if cmd.SyncOnce {
			return cmd, prepareSendResult{err: ErrInvalidCommand}, true
		}
		channelID, _, err := resolveThreadChannelForAppend(cmd.FromUID, cmd.ChannelID, normalizePerson && cmd.NormalizePersonChannel, ports.commandChannels)
		if err != nil {
			return cmd, prepareSendResult{err: err}, true
		}
		cmd.ChannelID = channelID
	} else if normalizePerson && cmd.NormalizePersonChannel && cmd.ChannelType == channelTypePerson {
		// A command suffix belongs to the channel, never to either participant UID.
		sourceID, isCommand := ports.commandChannels.FromCommandChannel(cmd.ChannelID)
		channelID, err := runtimechannelid.NormalizePersonChannel(cmd.FromUID, sourceID)
		if err != nil {
			return cmd, prepareSendResult{err: err}, true
		}
		if isCommand {
			channelID = ports.commandChannels.ToCommandChannel(channelID)
		}
		cmd.ChannelID = channelID
	}
	return cmd, prepareSendResult{}, false
}

func prepareAllocatedSend(cmd SendCommand, ports preparePorts, realtime bool) (prepareSendResult, bool) {
	serverAllocatedMessageID := cmd.MessageID == 0
	if cmd.MessageID == 0 {
		if ports.messageID == nil {
			return prepareSendResult{err: ErrMessageIDAllocatorRequired}, true
		}
		cmd.MessageID = ports.messageID.Next()
	}
	clock := ports.clock
	if clock == nil {
		clock = systemClock{}
	}
	return prepareSendResult{
		item: preparedSend{
			Command:                  cmd,
			ServerTimestampMS:        clock.Now().UnixMilli(),
			serverAllocatedMessageID: serverAllocatedMessageID,
		},
		realtime: realtime,
	}, false
}

func lookupIdempotentSend(ctx context.Context, cmd SendCommand, ports preparePorts) (SendResult, bool, error) {
	if ports.idempotency == nil || cmd.ClientMsgNo == "" {
		return SendResult{}, false, nil
	}
	var payload []byte
	if len(cmd.PublicationMetadata) != 0 || isAgentGroupChannelID(ChannelID{ID: cmd.ChannelID, Type: cmd.ChannelType}) {
		payload = cmd.Payload
	}
	return ports.idempotency.LookupSend(ctx, IdempotencyQuery{
		FromUID:             cmd.FromUID,
		ClientMsgNo:         cmd.ClientMsgNo,
		ChannelID:           cmd.ChannelID,
		ChannelType:         cmd.ChannelType,
		PayloadHash:         idempotencyPayloadHash(cmd.Payload),
		Payload:             payload,
		PublicationMetadata: cmd.PublicationMetadata,
	})
}

func idempotencyPayloadHash(payload []byte) uint64 {
	hash := uint64(idempotencyFNV64aOffset)
	for _, b := range payload {
		hash ^= uint64(b)
		hash *= idempotencyFNV64aPrime
	}
	return hash
}

// directoryRouteBehindProof permits cache refresh only toward an already
// captured proof; it cannot authorize a newer directory/runtime incarnation.
func directoryRouteBehindProof(target AuthorityTarget, cmd SendCommand) bool {
	f := cmd.PersonDirectoryFence
	return f.Valid() && target.ChannelID.ID == cmd.ChannelID && target.ChannelID.Type == cmd.ChannelType && target.RouteGeneration < f.RouteGeneration && target.Epoch <= f.ChannelEpoch && target.LeaderEpoch <= f.LeaderEpoch
}
