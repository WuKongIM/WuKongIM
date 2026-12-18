package cluster

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/propose"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	metafsm "github.com/WuKongIM/WuKongIM/pkg/slot/fsm"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

type personDirCoalesceKind uint8

const (
	personDirCoalesceNone personDirCoalesceKind = iota
	personDirCoalesceAdmit
	personDirCoalesceMembership
	personDirCoalesceComplete
)

const (
	personDirCoalesceMaxQueuedPerLane   = 256
	personDirCoalesceAdmitMaxBytes      = 512 << 10
	personDirCoalesceDefaultMaxBytes    = 256 << 10
	personDirCoalesceMaxTimeout         = 30 * time.Second
	personDirCoalesceDefaultMaxInFlight = 4
	personDirCoalesceOriginCollectWait  = 6 * time.Millisecond
	personDirCoalesceLeaderCollectWait  = 3 * time.Millisecond
)

type personDirectorySlotCoalescerConfig struct {
	// maxInFlight bounds concurrent pipelined waves per (kind, slotID, class).
	maxInFlight int
	// collectWait bounds how long a busy lane (< maxInFlight) collects
	// arriving callers into one merged wave before launching it in parallel
	// with earlier in-flight waves.
	collectWait time.Duration
}

func defaultOriginPersonDirectorySlotCoalescerConfig() personDirectorySlotCoalescerConfig {
	return personDirectorySlotCoalescerConfig{
		maxInFlight: personDirCoalesceDefaultMaxInFlight,
		collectWait: personDirCoalesceOriginCollectWait,
	}
}

func defaultLeaderPersonDirectorySlotCoalescerConfig() personDirectorySlotCoalescerConfig {
	return personDirectorySlotCoalescerConfig{
		maxInFlight: personDirCoalesceDefaultMaxInFlight,
		collectWait: personDirCoalesceLeaderCollectWait,
	}
}

type personDirCoalesceKey struct {
	kind       personDirCoalesceKind
	slotID     uint32
	background bool
}

type personDirCoalesceLane struct {
	key         personDirCoalesceKey
	inFlight    int
	queue       []*personDirCoalesceReq
	queuedItems int
	flushTimer  *time.Timer
	flushGen    uint64
}

type personDirCoalesceReq struct {
	ctx      context.Context
	kind     personDirCoalesceKind
	slotID   uint32
	hashSlot uint16
	encoded  []byte

	admit       []metafsm.PersonDirectoryAdmissionBatchItem
	memberships []metafsm.UserChannelMembershipBatchItem
	completions []metafsm.PersonDirectoryCompletionBatchItem

	claimed  bool
	promoted bool
	canceled bool
	wave     []*personDirCoalesceReq
	promote  chan struct{}
	done     chan error
}

type personDirItemKey struct {
	hashSlot    uint16
	channelType int64
	uid         string
	channelID   string
}

type fanoutStageObserver []propose.StageObserver

func (f fanoutStageObserver) ObserveChannelAppendStage(stage string, result string, d time.Duration) {
	for _, obs := range f {
		obs.ObserveChannelAppendStage(stage, result, d)
	}
}

func personDirCoalesceKindFromCommand(command []byte) personDirCoalesceKind {
	switch metafsm.ClassifyPersonDirectoryBatchCommand(command) {
	case metafsm.PersonDirectoryBatchCommandAdmit:
		return personDirCoalesceAdmit
	case metafsm.PersonDirectoryBatchCommandMembership:
		return personDirCoalesceMembership
	case metafsm.PersonDirectoryBatchCommandComplete:
		return personDirCoalesceComplete
	default:
		return personDirCoalesceNone
	}
}

// personDirectorySlotCoalescer merges concurrent person-directory Slot batch
// proposals targeting the same (kind, slotID, proposalClass) while earlier
// waves for that lane are in flight. Idle lanes execute immediately on the
// caller's goroutine with zero wait and zero re-decoding; busy lanes collect
// concurrent arrivals for a bounded micro-window and pipeline up to maxInFlight
// waves concurrently without stalling behind a full Raft RTT.
type personDirectorySlotCoalescer struct {
	proposeFn   func(context.Context, ProposeRequest) error
	goroutines  *goruntimeregistry.Registry
	maxInFlight int
	collectWait time.Duration

	baseCtx    context.Context
	baseCancel context.CancelFunc

	mu     sync.Mutex
	closed bool
	lanes  map[personDirCoalesceKey]*personDirCoalesceLane
	wg     sync.WaitGroup
}

func newPersonDirectorySlotCoalescer(proposeFn func(context.Context, ProposeRequest) error) *personDirectorySlotCoalescer {
	return newPersonDirectorySlotCoalescerWithRegistry(proposeFn, nil)
}

func newPersonDirectorySlotCoalescerWithRegistry(proposeFn func(context.Context, ProposeRequest) error, goroutines *goruntimeregistry.Registry) *personDirectorySlotCoalescer {
	return newPersonDirectorySlotCoalescerWithConfig(proposeFn, goroutines, defaultOriginPersonDirectorySlotCoalescerConfig())
}

func newPersonDirectorySlotCoalescerWithConfig(
	proposeFn func(context.Context, ProposeRequest) error,
	goroutines *goruntimeregistry.Registry,
	cfg personDirectorySlotCoalescerConfig,
) *personDirectorySlotCoalescer {
	baseCtx, baseCancel := context.WithCancel(context.Background())
	if goroutines == nil {
		goroutines = goruntimeregistry.Default()
	}
	if cfg.maxInFlight <= 0 {
		cfg.maxInFlight = 1
	}
	if cfg.collectWait < 0 {
		cfg.collectWait = 0
	}
	return &personDirectorySlotCoalescer{
		proposeFn:   proposeFn,
		goroutines:  goroutines,
		maxInFlight: cfg.maxInFlight,
		collectWait: cfg.collectWait,
		baseCtx:     baseCtx,
		baseCancel:  baseCancel,
		lanes:       make(map[personDirCoalesceKey]*personDirCoalesceLane),
	}
}

// Close stops armed timers, rejects unclaimed queued waiters with ErrNotStarted,
// cancels merged wave contexts, and waits for all active wave dispatchers to finish.
func (c *personDirectorySlotCoalescer) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		for _, lane := range c.lanes {
			stopLaneTimerLocked(lane)
			for _, req := range lane.queue {
				if !req.claimed {
					req.claimed = true
					req.done <- ErrNotStarted
				}
			}
			lane.queue = nil
			lane.queuedItems = 0
		}
	}
	c.mu.Unlock()
	c.baseCancel()
	c.wg.Wait()
}

func (c *personDirectorySlotCoalescer) isClosed() bool {
	if c == nil {
		return true
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	return closed
}

func (c *personDirectorySlotCoalescer) queuedCountForTest(kind personDirCoalesceKind, slotID uint32) int {
	return c.queuedCountForTestClass(kind, slotID, false)
}

func (c *personDirectorySlotCoalescer) queuedCountForTestClass(kind personDirCoalesceKind, slotID uint32, background bool) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	lane := c.lanes[personDirCoalesceKey{kind: kind, slotID: slotID, background: background}]
	if lane == nil {
		return 0
	}
	return len(lane.queue)
}

func (c *personDirectorySlotCoalescer) submitAdmit(ctx context.Context, slotID uint32, items []metafsm.PersonDirectoryAdmissionBatchItem) error {
	if len(items) == 0 {
		return metadb.ErrInvalidArgument
	}
	cmd, err := metafsm.EncodeAdmitPersonDirectoryTaskBatchCommandChecked(items)
	if err != nil {
		return err
	}
	return c.submit(ctx, personDirectoryProposal{
		slotID:   slotID,
		hashSlot: items[0].HashSlot,
		command:  cmd,
		kind:     personDirCoalesceAdmit,
		admit:    items,
	})
}

func (c *personDirectorySlotCoalescer) submitMembership(ctx context.Context, slotID uint32, items []metafsm.UserChannelMembershipBatchItem) error {
	if len(items) == 0 {
		return metadb.ErrInvalidArgument
	}
	cmd, err := metafsm.EncodeEnsureUserChannelMembershipBatchCommandChecked(items)
	if err != nil {
		return err
	}
	return c.submit(ctx, personDirectoryProposal{
		slotID:      slotID,
		hashSlot:    items[0].HashSlot,
		command:     cmd,
		kind:        personDirCoalesceMembership,
		memberships: items,
	})
}

func (c *personDirectorySlotCoalescer) submitComplete(ctx context.Context, slotID uint32, items []metafsm.PersonDirectoryCompletionBatchItem) error {
	if len(items) == 0 {
		return metadb.ErrInvalidArgument
	}
	cmd, err := metafsm.EncodeCompletePersonDirectoryTaskBatchCommandChecked(items)
	if err != nil {
		return err
	}
	return c.submit(ctx, personDirectoryProposal{
		slotID:      slotID,
		hashSlot:    items[0].HashSlot,
		command:     cmd,
		kind:        personDirCoalesceComplete,
		completions: items,
	})
}

// submitEncoded handles pre-encoded Slot leader proposals (both local and
// forwarded). Idle lanes dispatch immediately with zero decoding; busy lanes
// decode typed items outside the coalescer lock so concurrent arrivals from
// multiple nodes can merge into one canonical Raft command.
func (c *personDirectorySlotCoalescer) submitEncoded(
	ctx context.Context,
	kind personDirCoalesceKind,
	slotID uint32,
	hashSlot uint16,
	command []byte,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c == nil || c.proposeFn == nil {
		return ErrNotStarted
	}
	if kind == personDirCoalesceNone {
		return c.proposeFn(ctx, ProposeRequest{
			Command: command,
			Target: ProposeTarget{
				HashSlot: hashSlot, HasHashSlot: true,
				SlotID: slotID, HasSlotID: true,
			},
		})
	}

	key := personDirCoalesceKey{
		kind:       kind,
		slotID:     slotID,
		background: propose.ProposalClassFromContext(ctx) == propose.ProposalClassBackground,
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrNotStarted
	}
	lane := c.lanes[key]
	if lane == nil || lane.inFlight == 0 {
		if lane == nil {
			lane = &personDirCoalesceLane{key: key}
			c.lanes[key] = lane
		}
		lane.inFlight = 1
		c.wg.Add(1)
		c.mu.Unlock()

		err := c.proposeFn(ctx, ProposeRequest{
			Command: command,
			Target: ProposeTarget{
				HashSlot: hashSlot, HasHashSlot: true,
				SlotID: slotID, HasSlotID: true,
			},
		})
		c.onWaveDone(lane)
		return err
	}
	if len(lane.queue) >= personDirCoalesceMaxQueuedPerLane {
		c.mu.Unlock()
		return c.proposeFn(ctx, ProposeRequest{
			Command: command,
			Target: ProposeTarget{
				HashSlot: hashSlot, HasHashSlot: true,
				SlotID: slotID, HasSlotID: true,
			},
		})
	}
	c.mu.Unlock()

	proposal := personDirectoryProposal{
		slotID:   slotID,
		hashSlot: hashSlot,
		command:  command,
		kind:     kind,
	}
	switch kind {
	case personDirCoalesceAdmit:
		items, err := metafsm.DecodeAdmitPersonDirectoryTaskBatchItems(command)
		if err != nil {
			return c.proposeFn(ctx, ProposeRequest{
				Command: command,
				Target:  ProposeTarget{HashSlot: hashSlot, HasHashSlot: true, SlotID: slotID, HasSlotID: true},
			})
		}
		proposal.admit = items
	case personDirCoalesceMembership:
		items, err := metafsm.DecodeEnsureUserChannelMembershipBatchItems(command)
		if err != nil {
			return c.proposeFn(ctx, ProposeRequest{
				Command: command,
				Target:  ProposeTarget{HashSlot: hashSlot, HasHashSlot: true, SlotID: slotID, HasSlotID: true},
			})
		}
		proposal.memberships = items
	case personDirCoalesceComplete:
		items, err := metafsm.DecodeCompletePersonDirectoryTaskBatchItems(command)
		if err != nil {
			return c.proposeFn(ctx, ProposeRequest{
				Command: command,
				Target:  ProposeTarget{HashSlot: hashSlot, HasHashSlot: true, SlotID: slotID, HasSlotID: true},
			})
		}
		proposal.completions = items
	}
	return c.submit(ctx, proposal)
}

func (c *personDirectorySlotCoalescer) submit(ctx context.Context, proposal personDirectoryProposal) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c == nil || c.proposeFn == nil || proposal.kind == personDirCoalesceNone {
		if c == nil || c.proposeFn == nil {
			return ErrNotStarted
		}
		return c.proposeFn(ctx, ProposeRequest{
			Command: proposal.command,
			Target: ProposeTarget{
				HashSlot: proposal.hashSlot, HasHashSlot: true,
				SlotID: proposal.slotID, HasSlotID: true,
			},
		})
	}

	key := personDirCoalesceKey{
		kind:       proposal.kind,
		slotID:     proposal.slotID,
		background: propose.ProposalClassFromContext(ctx) == propose.ProposalClassBackground,
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrNotStarted
	}
	lane := c.lanes[key]
	if lane == nil {
		lane = &personDirCoalesceLane{key: key}
		c.lanes[key] = lane
	}
	if lane.inFlight == 0 {
		// Idle fast path: zero wait, exact caller context preserved.
		lane.inFlight = 1
		c.wg.Add(1)
		c.mu.Unlock()

		err := c.proposeFn(ctx, ProposeRequest{
			Command: proposal.command,
			Target: ProposeTarget{
				HashSlot: proposal.hashSlot, HasHashSlot: true,
				SlotID: proposal.slotID, HasSlotID: true,
			},
		})
		c.onWaveDone(lane)
		return err
	}

	if len(lane.queue) >= personDirCoalesceMaxQueuedPerLane {
		// Bounded queue fallback: execute directly without dropping or growing unbounded.
		c.mu.Unlock()
		return c.proposeFn(ctx, ProposeRequest{
			Command: proposal.command,
			Target: ProposeTarget{
				HashSlot: proposal.hashSlot, HasHashSlot: true,
				SlotID: proposal.slotID, HasSlotID: true,
			},
		})
	}

	req := &personDirCoalesceReq{
		ctx:         ctx,
		kind:        proposal.kind,
		slotID:      proposal.slotID,
		hashSlot:    proposal.hashSlot,
		encoded:     proposal.command,
		admit:       proposal.admit,
		memberships: proposal.memberships,
		completions: proposal.completions,
		promote:     make(chan struct{}, 1),
		done:        make(chan error, 1),
	}
	lane.queue = append(lane.queue, req)
	lane.queuedItems += req.itemCount()
	maxItems, _ := personDirCoalesceLimits(proposal.kind)
	if lane.inFlight < c.maxInFlight {
		if c.collectWait <= 0 || lane.queuedItems >= maxItems {
			stopLaneTimerLocked(lane)
			selfPromoted, _ := c.dispatchQueuedWaveLocked(lane, req)
			if len(lane.queue) > 0 && lane.inFlight < c.maxInFlight {
				c.armLaneTimerLocked(lane)
			}
			if selfPromoted {
				c.mu.Unlock()
				return c.runPromotedWave(lane, req)
			}
		} else {
			c.armLaneTimerLocked(lane)
		}
	}
	c.mu.Unlock()

	select {
	case <-req.promote:
		return c.runPromotedWave(lane, req)
	case err := <-req.done:
		return err
	case <-ctx.Done():
		c.mu.Lock()
		if !req.claimed {
			req.canceled = true
			removeQueuedReqLocked(lane, req)
			if lane.inFlight == 0 && len(lane.queue) == 0 && c.lanes[lane.key] == lane {
				delete(c.lanes, lane.key)
			}
			c.mu.Unlock()
			return ctx.Err()
		}
		promoted := req.promoted
		c.mu.Unlock()
		if promoted {
			// Rare race: promoted at the exact moment ctx canceled. Keep the
			// active lane ownership token alive on one supervised goroutine so
			// live sibling callers in req.wave complete promptly.
			goruntimeregistry.SafeGo(c.goroutines, goruntimeregistry.TaskClusterMembershipBatch, func() {
				_ = c.runPromotedWave(lane, req)
			})
		}
		return ctx.Err()
	}
}

func stopLaneTimerLocked(lane *personDirCoalesceLane) {
	lane.flushGen++
	if lane.flushTimer != nil {
		lane.flushTimer.Stop()
		lane.flushTimer = nil
	}
}

func (c *personDirectorySlotCoalescer) armLaneTimerLocked(lane *personDirCoalesceLane) {
	if lane.flushTimer != nil || c.collectWait <= 0 || lane.inFlight >= c.maxInFlight || len(lane.queue) == 0 {
		return
	}
	lane.flushGen++
	gen := lane.flushGen
	lane.flushTimer = time.AfterFunc(c.collectWait, func() {
		c.onCollectTimer(lane, gen)
	})
}

// dispatchQueuedWaveLocked claims the next key-disjoint wave from lane.queue,
// acquires a new in-flight slot (incrementing lane.inFlight and c.wg), and
// promotes wave[0]. When self is non-nil and chosen as wave[0], dispatch returns
// selfPromoted=true so the caller executes inline without channel roundtrip.
func (c *personDirectorySlotCoalescer) dispatchQueuedWaveLocked(lane *personDirCoalesceLane, self *personDirCoalesceReq) (selfPromoted bool, dispatched bool) {
	wave := claimWaveLocked(lane)
	if len(wave) == 0 {
		if len(lane.queue) == 0 {
			stopLaneTimerLocked(lane)
			if lane.inFlight == 0 && c.lanes[lane.key] == lane {
				delete(c.lanes, lane.key)
			}
		}
		return false, false
	}
	lane.inFlight++
	c.wg.Add(1)
	leader := wave[0]
	leader.promoted = true
	leader.wave = wave
	if len(lane.queue) == 0 || lane.inFlight >= c.maxInFlight {
		stopLaneTimerLocked(lane)
	}
	if self != nil && leader == self {
		return true, true
	}
	leader.promote <- struct{}{}
	return false, true
}

func (c *personDirectorySlotCoalescer) onCollectTimer(lane *personDirCoalesceLane, gen uint64) {
	c.mu.Lock()
	if c.closed || lane.flushGen != gen || c.lanes[lane.key] != lane {
		c.mu.Unlock()
		return
	}
	lane.flushTimer = nil
	maxItems, _ := personDirCoalesceLimits(lane.key.kind)
	if lane.inFlight < c.maxInFlight && len(lane.queue) > 0 {
		_, dispatched := c.dispatchQueuedWaveLocked(lane, nil)
		for dispatched && len(lane.queue) > 0 && lane.inFlight < c.maxInFlight && lane.queuedItems >= maxItems {
			_, dispatched = c.dispatchQueuedWaveLocked(lane, nil)
		}
		if len(lane.queue) > 0 && lane.inFlight < c.maxInFlight {
			c.armLaneTimerLocked(lane)
		}
	}
	if lane.inFlight == 0 && len(lane.queue) == 0 && c.lanes[lane.key] == lane {
		delete(c.lanes, lane.key)
	}
	c.mu.Unlock()
}

func (c *personDirectorySlotCoalescer) runPromotedWave(lane *personDirCoalesceLane, leader *personDirCoalesceReq) error {
	wave := leader.wave
	leader.wave = nil
	leaderErr := c.executeWave(lane.key, wave)
	c.onWaveDone(lane)
	return leaderErr
}

// onWaveDone releases one in-flight slot and either hands that ownership token
// (and its c.wg unit) immediately to the next queued wave when the lane just
// became idle, was saturated at maxInFlight, or accumulated a full batch, or
// lets the bounded collectWait timer finish collecting concurrent arrivals.
func (c *personDirectorySlotCoalescer) onWaveDone(lane *personDirCoalesceLane) {
	c.mu.Lock()
	wasSaturated := lane.inFlight >= c.maxInFlight
	lane.inFlight--
	if c.closed || len(lane.queue) == 0 {
		if len(lane.queue) == 0 {
			stopLaneTimerLocked(lane)
		}
		if lane.inFlight == 0 && len(lane.queue) == 0 && c.lanes[lane.key] == lane {
			delete(c.lanes, lane.key)
		}
		c.mu.Unlock()
		c.wg.Done()
		return
	}
	maxItems, _ := personDirCoalesceLimits(lane.key.kind)
	shouldHandoffNow := lane.inFlight == 0 || wasSaturated || c.collectWait <= 0 || lane.queuedItems >= maxItems
	if !shouldHandoffNow {
		c.armLaneTimerLocked(lane)
		c.mu.Unlock()
		c.wg.Done()
		return
	}
	wave := claimWaveLocked(lane)
	if len(wave) == 0 {
		if len(lane.queue) == 0 {
			stopLaneTimerLocked(lane)
			if lane.inFlight == 0 && c.lanes[lane.key] == lane {
				delete(c.lanes, lane.key)
			}
		}
		c.mu.Unlock()
		c.wg.Done()
		return
	}
	// Transfer this finishing wave's active slot and c.wg unit directly to wave[0].
	lane.inFlight++
	leader := wave[0]
	leader.promoted = true
	leader.wave = wave
	if len(lane.queue) == 0 || lane.inFlight >= c.maxInFlight {
		stopLaneTimerLocked(lane)
	} else if lane.flushTimer == nil {
		c.armLaneTimerLocked(lane)
	}
	leader.promote <- struct{}{}
	c.mu.Unlock()
}

func (c *personDirectorySlotCoalescer) executeWave(key personDirCoalesceKey, wave []*personDirCoalesceReq) error {
	if len(wave) == 0 {
		return nil
	}
	if len(wave) == 1 {
		req := wave[0]
		if err := req.ctx.Err(); err != nil {
			return err
		}
		return c.proposeFn(req.ctx, ProposeRequest{
			Command: req.encoded,
			Target: ProposeTarget{
				HashSlot: req.hashSlot, HasHashSlot: true,
				SlotID: req.slotID, HasSlotID: true,
			},
		})
	}

	live := make([]*personDirCoalesceReq, 0, len(wave))
	for _, req := range wave {
		if err := req.ctx.Err(); err != nil {
			if req != wave[0] {
				req.done <- err
			}
			continue
		}
		live = append(live, req)
	}
	if len(live) == 0 {
		return wave[0].ctx.Err()
	}
	if len(live) == 1 {
		only := live[0]
		err := c.proposeFn(only.ctx, ProposeRequest{
			Command: only.encoded,
			Target: ProposeTarget{
				HashSlot: only.hashSlot, HasHashSlot: true,
				SlotID: only.slotID, HasSlotID: true,
			},
		})
		if only == wave[0] {
			return err
		}
		only.done <- err
		return wave[0].ctx.Err()
	}

	combined, firstHashSlot, encErr := encodeMergedWave(key.kind, live)
	if encErr != nil {
		return c.executeIsolated(wave[0], live)
	}

	batchCtx, cancel := c.mergedBatchContext(key, live)
	err := c.proposeFn(batchCtx, ProposeRequest{
		Command: combined,
		Target: ProposeTarget{
			HashSlot: firstHashSlot, HasHashSlot: true,
			SlotID: key.slotID, HasSlotID: true,
		},
	})
	cancel()

	if err != nil && isPersonDirCoalesceIsolatableError(err) {
		return c.executeIsolated(wave[0], live)
	}

	var leaderErr error
	if wave[0].ctx.Err() != nil {
		leaderErr = wave[0].ctx.Err()
	}
	for _, req := range live {
		memberErr := err
		if memberErr != nil && req.ctx.Err() != nil {
			memberErr = req.ctx.Err()
		}
		if req == wave[0] {
			leaderErr = memberErr
		} else {
			req.done <- memberErr
		}
	}
	return leaderErr
}

func (c *personDirectorySlotCoalescer) executeIsolated(leader *personDirCoalesceReq, live []*personDirCoalesceReq) error {
	var leaderErr error
	if leader.ctx.Err() != nil {
		leaderErr = leader.ctx.Err()
	}
	for _, req := range live {
		var memberErr error
		if err := req.ctx.Err(); err != nil {
			memberErr = err
		} else {
			memberErr = c.proposeFn(req.ctx, ProposeRequest{
				Command: req.encoded,
				Target: ProposeTarget{
					HashSlot: req.hashSlot, HasHashSlot: true,
					SlotID: req.slotID, HasSlotID: true,
				},
			})
		}
		if req == leader {
			leaderErr = memberErr
		} else {
			req.done <- memberErr
		}
	}
	return leaderErr
}

func (c *personDirectorySlotCoalescer) mergedBatchContext(key personDirCoalesceKey, live []*personDirCoalesceReq) (context.Context, context.CancelFunc) {
	now := time.Now()
	maxDeadline := now.Add(personDirCoalesceMaxTimeout)
	var chosenDeadline time.Time
	allHaveDeadlines := true
	var observers []propose.StageObserver
	for _, req := range live {
		if dl, ok := req.ctx.Deadline(); ok {
			if dl.After(chosenDeadline) {
				chosenDeadline = dl
			}
		} else {
			allHaveDeadlines = false
		}
		if obs := propose.StageObserverFromContext(req.ctx); obs != nil {
			observers = append(observers, obs)
		}
	}
	if !allHaveDeadlines || chosenDeadline.After(maxDeadline) || chosenDeadline.IsZero() {
		chosenDeadline = maxDeadline
	}
	ctx, cancel := context.WithDeadline(c.baseCtx, chosenDeadline)
	if key.background {
		ctx = propose.WithProposalClass(ctx, propose.ProposalClassBackground)
	}
	if len(observers) == 1 {
		ctx = propose.WithStageObserver(ctx, observers[0])
	} else if len(observers) > 1 {
		ctx = propose.WithStageObserver(ctx, fanoutStageObserver(observers))
	}
	return ctx, cancel
}

func claimWaveLocked(lane *personDirCoalesceLane) []*personDirCoalesceReq {
	maxItems, maxBytes := personDirCoalesceLimits(lane.key.kind)
	var wave []*personDirCoalesceReq
	var remaining []*personDirCoalesceReq
	var seen map[personDirItemKey]struct{}
	totalItems := 0
	totalBytes := 0
	remainingItems := 0

	for _, req := range lane.queue {
		if req.canceled || req.ctx.Err() != nil {
			if !req.claimed {
				req.claimed = true
				req.done <- req.ctx.Err()
			}
			continue
		}
		nItems := req.itemCount()
		nBytes := len(req.encoded)
		if len(wave) == 0 {
			req.claimed = true
			wave = append(wave, req)
			totalItems = nItems
			totalBytes = nBytes
			continue
		}
		if totalItems+nItems > maxItems || totalBytes+nBytes > maxBytes {
			remaining = append(remaining, req)
			remainingItems += nItems
			continue
		}
		if seen == nil {
			seen = make(map[personDirItemKey]struct{}, min(maxItems, totalItems+nItems+8))
			wave[0].addKeys(seen)
		}
		if req.hasKeyConflict(seen) {
			remaining = append(remaining, req)
			remainingItems += nItems
			continue
		}
		req.addKeys(seen)
		req.claimed = true
		wave = append(wave, req)
		totalItems += nItems
		totalBytes += nBytes
	}
	lane.queue = remaining
	lane.queuedItems = remainingItems
	return wave
}

func removeQueuedReqLocked(lane *personDirCoalesceLane, target *personDirCoalesceReq) {
	for i, req := range lane.queue {
		if req == target {
			copy(lane.queue[i:], lane.queue[i+1:])
			lane.queue[len(lane.queue)-1] = nil
			lane.queue = lane.queue[:len(lane.queue)-1]
			lane.queuedItems -= target.itemCount()
			if lane.queuedItems < 0 {
				lane.queuedItems = 0
			}
			if len(lane.queue) == 0 {
				stopLaneTimerLocked(lane)
			}
			return
		}
	}
}

func personDirCoalesceLimits(kind personDirCoalesceKind) (maxItems int, maxBytes int) {
	if kind == personDirCoalesceAdmit {
		return metafsm.MaxCreateChannelRuntimeMetaBatchItems, personDirCoalesceAdmitMaxBytes
	}
	return metafsm.MaxPersonDirectoryBatchItems, personDirCoalesceDefaultMaxBytes
}

func (r *personDirCoalesceReq) itemCount() int {
	switch r.kind {
	case personDirCoalesceAdmit:
		return len(r.admit)
	case personDirCoalesceMembership:
		return len(r.memberships)
	case personDirCoalesceComplete:
		return len(r.completions)
	default:
		return 0
	}
}

func (r *personDirCoalesceReq) addKeys(seen map[personDirItemKey]struct{}) {
	switch r.kind {
	case personDirCoalesceAdmit:
		for _, item := range r.admit {
			seen[personDirItemKey{channelType: item.RuntimeMeta.ChannelType, channelID: item.RuntimeMeta.ChannelID}] = struct{}{}
		}
	case personDirCoalesceMembership:
		for _, item := range r.memberships {
			seen[personDirItemKey{hashSlot: item.HashSlot, channelType: item.Membership.ChannelType, uid: item.Membership.UID, channelID: item.Membership.ChannelID}] = struct{}{}
		}
	case personDirCoalesceComplete:
		for _, item := range r.completions {
			seen[personDirItemKey{hashSlot: item.HashSlot, channelType: item.ChannelType, channelID: item.ChannelID}] = struct{}{}
		}
	}
}

func (r *personDirCoalesceReq) hasKeyConflict(seen map[personDirItemKey]struct{}) bool {
	switch r.kind {
	case personDirCoalesceAdmit:
		for _, item := range r.admit {
			if _, exists := seen[personDirItemKey{channelType: item.RuntimeMeta.ChannelType, channelID: item.RuntimeMeta.ChannelID}]; exists {
				return true
			}
		}
	case personDirCoalesceMembership:
		for _, item := range r.memberships {
			if _, exists := seen[personDirItemKey{hashSlot: item.HashSlot, channelType: item.Membership.ChannelType, uid: item.Membership.UID, channelID: item.Membership.ChannelID}]; exists {
				return true
			}
		}
	case personDirCoalesceComplete:
		for _, item := range r.completions {
			if _, exists := seen[personDirItemKey{hashSlot: item.HashSlot, channelType: item.ChannelType, channelID: item.ChannelID}]; exists {
				return true
			}
		}
	}
	return false
}

func encodeMergedWave(kind personDirCoalesceKind, live []*personDirCoalesceReq) ([]byte, uint16, error) {
	total := 0
	for _, req := range live {
		total += req.itemCount()
	}
	switch kind {
	case personDirCoalesceAdmit:
		items := make([]metafsm.PersonDirectoryAdmissionBatchItem, 0, total)
		for _, req := range live {
			items = append(items, req.admit...)
		}
		cmd, err := metafsm.EncodeAdmitPersonDirectoryTaskBatchCommandChecked(items)
		return cmd, items[0].HashSlot, err
	case personDirCoalesceMembership:
		items := make([]metafsm.UserChannelMembershipBatchItem, 0, total)
		for _, req := range live {
			items = append(items, req.memberships...)
		}
		cmd, err := metafsm.EncodeEnsureUserChannelMembershipBatchCommandChecked(items)
		return cmd, items[0].HashSlot, err
	case personDirCoalesceComplete:
		items := make([]metafsm.PersonDirectoryCompletionBatchItem, 0, total)
		for _, req := range live {
			items = append(items, req.completions...)
		}
		cmd, err := metafsm.EncodeCompletePersonDirectoryTaskBatchCommandChecked(items)
		return cmd, items[0].HashSlot, err
	default:
		return nil, 0, metadb.ErrInvalidArgument
	}
}

func isPersonDirCoalesceIsolatableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrNotStarted) ||
		errors.Is(err, ErrNotLeader) ||
		errors.Is(err, ErrRouteNotReady) ||
		errors.Is(err, propose.ErrNotLeader) ||
		errors.Is(err, propose.ErrProposalBackpressure) ||
		errors.Is(err, propose.ErrBackgroundProposalThrottled) ||
		errors.Is(err, multiraft.ErrNotLeader) ||
		errors.Is(err, multiraft.ErrProposalBackpressure) ||
		errors.Is(err, multiraft.ErrBackgroundProposalThrottled) ||
		errors.Is(err, multiraft.ErrSlotNotFound) ||
		errors.Is(err, multiraft.ErrRuntimeClosed) ||
		errors.Is(err, multiraft.ErrSlotClosed) {
		return false
	}
	return true
}
