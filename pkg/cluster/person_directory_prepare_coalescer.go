package cluster

import (
	"context"
	"sync"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

const (
	// Two concurrent origin prepare calls per target node keep total cluster
	// fan-in bounded below the target receiver's 8-permit gate on a 3-node
	// cluster (3 * 2 = 6 <= 8) and keep total projected tasks within the
	// 512-slot projector queue (6 * 64 + 64 scanReserved = 448 <= 512).
	personPrepareMaxInFlightPerTarget       = 2
	personPrepareCoalesceMaxQueuedPerTarget = 256
	// Conservative cap under personPrepareMaxBytes (256 KiB) when coalescing
	// multiple callers so the encoded JSON request never overflows the RPC cap.
	personPrepareCoalesceMaxBytes   = 240 << 10
	personPrepareCoalesceMaxTimeout = 30 * time.Second
)

type personPrepareResult struct {
	fences []metadb.PersonDirectoryAppendFence
	err    error
}

type personPrepareLane struct {
	target   uint64
	inFlight int
	queue    []*personPrepareReq
}

type personPrepareReq struct {
	ctx      context.Context
	target   uint64
	tasks    []metadb.PersonDirectoryTaskLocation
	claimed  bool
	promoted bool
	canceled bool
	wave     []*personPrepareReq
	promote  chan struct{}
	done     chan personPrepareResult
}

// personPrepareCoalescer bounds concurrent origin person-directory preparation
// calls per target node to personPrepareMaxInFlightPerTarget (2) and coalesces
// queued burst callers into deduplicated waves up to personPrepareMaxItems (64)
// and personPrepareCoalesceMaxBytes without adding wait timers on idle paths.
type personPrepareCoalescer struct {
	callFn     func(context.Context, uint64, []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error)
	goroutines *goruntimeregistry.Registry

	baseCtx    context.Context
	baseCancel context.CancelFunc

	mu     sync.Mutex
	closed bool
	lanes  map[uint64]*personPrepareLane
	wg     sync.WaitGroup
}

func newPersonPrepareCoalescer(
	callFn func(context.Context, uint64, []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error),
	goroutines *goruntimeregistry.Registry,
) *personPrepareCoalescer {
	baseCtx, baseCancel := context.WithCancel(context.Background())
	if goroutines == nil {
		goroutines = goruntimeregistry.Default()
	}
	return &personPrepareCoalescer{
		callFn:     callFn,
		goroutines: goroutines,
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
		lanes:      make(map[uint64]*personPrepareLane),
	}
}

// Close rejects unclaimed queued waiters with ErrNotStarted, cancels active
// merged wave contexts, and waits for all in-flight lane owners to finish.
func (c *personPrepareCoalescer) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		for _, lane := range c.lanes {
			for _, req := range lane.queue {
				if !req.claimed {
					req.claimed = true
					req.done <- personPrepareResult{err: ErrNotStarted}
				}
			}
			lane.queue = nil
		}
	}
	c.mu.Unlock()
	c.baseCancel()
	c.wg.Wait()
}

func (c *personPrepareCoalescer) isClosed() bool {
	if c == nil {
		return true
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	return closed
}

func (c *personPrepareCoalescer) queuedCountForTest(target uint64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	lane := c.lanes[target]
	if lane == nil {
		return 0
	}
	return len(lane.queue)
}

func (c *personPrepareCoalescer) submit(
	ctx context.Context,
	target uint64,
	tasks []metadb.PersonDirectoryTaskLocation,
) ([]metadb.PersonDirectoryAppendFence, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c == nil || c.callFn == nil {
		return nil, ErrNotStarted
	}
	if len(tasks) == 0 {
		return nil, metadb.ErrInvalidArgument
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, ErrNotStarted
	}
	lane := c.lanes[target]
	if lane == nil {
		lane = &personPrepareLane{target: target}
		c.lanes[target] = lane
	}
	if lane.inFlight < personPrepareMaxInFlightPerTarget {
		// Idle/low-concurrency fast path: zero wait, exact caller context preserved.
		lane.inFlight++
		c.wg.Add(1)
		c.mu.Unlock()

		fences, err := c.callSingle(ctx, target, tasks)
		c.handoffOrRelease(lane)
		return fences, err
	}
	if len(lane.queue) >= personPrepareCoalesceMaxQueuedPerTarget {
		// Bounded queue fallback: execute directly without growing unbounded.
		c.mu.Unlock()
		return c.callSingle(ctx, target, tasks)
	}

	req := &personPrepareReq{
		ctx:     ctx,
		target:  target,
		tasks:   tasks,
		promote: make(chan struct{}, 1),
		done:    make(chan personPrepareResult, 1),
	}
	lane.queue = append(lane.queue, req)
	c.mu.Unlock()

	select {
	case <-req.promote:
		return c.runPromotedWave(lane, req)
	case res := <-req.done:
		return res.fences, res.err
	case <-ctx.Done():
		c.mu.Lock()
		if !req.claimed {
			req.canceled = true
			removeQueuedPrepareReqLocked(lane, req)
			if lane.inFlight == 0 && len(lane.queue) == 0 && c.lanes[lane.target] == lane {
				delete(c.lanes, lane.target)
			}
			c.mu.Unlock()
			return nil, ctx.Err()
		}
		promoted := req.promoted
		c.mu.Unlock()
		if promoted {
			// Rare race: promoted at the exact moment ctx canceled. Keep the
			// active permit alive on one supervised goroutine so live sibling
			// callers in req.wave complete and the permit/wg count releases.
			goruntimeregistry.SafeGo(c.goroutines, goruntimeregistry.TaskMessageDirectoryBatch, func() {
				_, _ = c.runPromotedWave(lane, req)
			})
		}
		return nil, ctx.Err()
	}
}

func (c *personPrepareCoalescer) callSingle(
	ctx context.Context,
	target uint64,
	tasks []metadb.PersonDirectoryTaskLocation,
) ([]metadb.PersonDirectoryAppendFence, error) {
	fences, err := c.callFn(ctx, target, tasks)
	if err != nil {
		return nil, err
	}
	if len(fences) != len(tasks) {
		return nil, ErrRouteNotReady
	}
	return fences, nil
}

func (c *personPrepareCoalescer) runPromotedWave(
	lane *personPrepareLane,
	leader *personPrepareReq,
) ([]metadb.PersonDirectoryAppendFence, error) {
	wave := leader.wave
	leader.wave = nil
	fences, err := c.executeWave(lane.target, wave)
	c.handoffOrRelease(lane)
	return fences, err
}

// handoffOrRelease transfers the active in-flight permit (and its c.wg count)
// to the head waiter of the next FIFO wave, or releases the permit and
// decrements c.wg when no live waiters remain.
func (c *personPrepareCoalescer) handoffOrRelease(lane *personPrepareLane) {
	c.mu.Lock()
	if c.closed || len(lane.queue) == 0 {
		lane.inFlight--
		if lane.inFlight == 0 && len(lane.queue) == 0 && c.lanes[lane.target] == lane {
			delete(c.lanes, lane.target)
		}
		c.mu.Unlock()
		c.wg.Done()
		return
	}
	wave := claimPrepareWaveLocked(lane)
	if len(wave) == 0 {
		lane.inFlight--
		if lane.inFlight == 0 && len(lane.queue) == 0 && c.lanes[lane.target] == lane {
			delete(c.lanes, lane.target)
		}
		c.mu.Unlock()
		c.wg.Done()
		return
	}
	leader := wave[0]
	leader.promoted = true
	leader.wave = wave
	leader.promote <- struct{}{}
	c.mu.Unlock()
}

func (c *personPrepareCoalescer) executeWave(
	target uint64,
	wave []*personPrepareReq,
) ([]metadb.PersonDirectoryAppendFence, error) {
	if len(wave) == 0 {
		return nil, nil
	}
	if len(wave) == 1 {
		req := wave[0]
		if err := req.ctx.Err(); err != nil {
			return nil, err
		}
		return c.callSingle(req.ctx, target, req.tasks)
	}

	live := make([]*personPrepareReq, 0, len(wave))
	for _, req := range wave {
		if err := req.ctx.Err(); err != nil {
			if req != wave[0] {
				req.done <- personPrepareResult{err: err}
			}
			continue
		}
		live = append(live, req)
	}
	if len(live) == 0 {
		return nil, wave[0].ctx.Err()
	}
	if len(live) == 1 {
		only := live[0]
		fences, err := c.callSingle(only.ctx, target, only.tasks)
		if only == wave[0] {
			return fences, err
		}
		only.done <- personPrepareResult{fences: fences, err: err}
		return nil, wave[0].ctx.Err()
	}

	// Deduplicate tasks across merged live callers while recording each
	// caller's exact index mapping into the deduplicated RPC slice.
	merged := make([]metadb.PersonDirectoryTaskLocation, 0, personPrepareMaxItems)
	indexByTask := make(map[metadb.PersonDirectoryTaskLocation]int, personPrepareMaxItems)
	mappings := make([][]int, len(live))
	for i, req := range live {
		idxMap := make([]int, len(req.tasks))
		for j, task := range req.tasks {
			pos, ok := indexByTask[task]
			if !ok {
				pos = len(merged)
				indexByTask[task] = pos
				merged = append(merged, task)
			}
			idxMap[j] = pos
		}
		mappings[i] = idxMap
	}

	batchCtx, cancel := c.mergedBatchContext(live)
	ready, err := c.callFn(batchCtx, target, merged)
	cancel()
	if err == nil && len(ready) != len(merged) {
		err = ErrRouteNotReady
	}

	var leaderFences []metadb.PersonDirectoryAppendFence
	var leaderErr error
	if wave[0].ctx.Err() != nil {
		leaderErr = wave[0].ctx.Err()
	}
	for i, req := range live {
		if err != nil {
			memberErr := err
			if req.ctx.Err() != nil {
				memberErr = req.ctx.Err()
			}
			if req == wave[0] {
				leaderErr = memberErr
			} else {
				req.done <- personPrepareResult{err: memberErr}
			}
			continue
		}
		if ctxErr := req.ctx.Err(); ctxErr != nil {
			if req == wave[0] {
				leaderErr = ctxErr
			} else {
				req.done <- personPrepareResult{err: ctxErr}
			}
			continue
		}
		idxMap := mappings[i]
		fences := make([]metadb.PersonDirectoryAppendFence, len(idxMap))
		for j, pos := range idxMap {
			fences[j] = ready[pos]
		}
		if req == wave[0] {
			leaderFences = fences
			leaderErr = nil
		} else {
			req.done <- personPrepareResult{fences: fences}
		}
	}
	return leaderFences, leaderErr
}

func (c *personPrepareCoalescer) mergedBatchContext(live []*personPrepareReq) (context.Context, context.CancelFunc) {
	now := time.Now()
	maxDeadline := now.Add(personPrepareCoalesceMaxTimeout)
	var chosenDeadline time.Time
	allHaveDeadlines := true
	for _, req := range live {
		if dl, ok := req.ctx.Deadline(); ok {
			if dl.After(chosenDeadline) {
				chosenDeadline = dl
			}
		} else {
			allHaveDeadlines = false
		}
	}
	if !allHaveDeadlines || chosenDeadline.After(maxDeadline) || chosenDeadline.IsZero() {
		chosenDeadline = maxDeadline
	}
	return context.WithDeadline(c.baseCtx, chosenDeadline)
}

func estimatePersonPrepareTaskJSONBytes(task metadb.PersonDirectoryTaskLocation) int {
	// {"hash_slot":65535,"channel_id":"...","channel_type":1,"generation":18446744073709551615},
	return 128 + len(task.ChannelID)
}

func claimPrepareWaveLocked(lane *personPrepareLane) []*personPrepareReq {
	var wave []*personPrepareReq
	var remaining []*personPrepareReq
	var seen map[metadb.PersonDirectoryTaskLocation]struct{}
	uniqueCount := 0
	totalBytes := 64 // outer request envelope overhead

	for i, req := range lane.queue {
		if req.canceled || req.ctx.Err() != nil {
			if !req.claimed {
				req.claimed = true
				req.done <- personPrepareResult{err: req.ctx.Err()}
			}
			continue
		}
		if len(wave) == 0 {
			seen = make(map[metadb.PersonDirectoryTaskLocation]struct{}, min(personPrepareMaxItems, len(req.tasks)+8))
			for _, task := range req.tasks {
				if _, exists := seen[task]; !exists {
					seen[task] = struct{}{}
					uniqueCount++
					totalBytes += estimatePersonPrepareTaskJSONBytes(task)
				}
			}
			req.claimed = true
			wave = append(wave, req)
			continue
		}
		deltaItems := 0
		deltaBytes := 0
		var reqSeen map[metadb.PersonDirectoryTaskLocation]struct{}
		for _, task := range req.tasks {
			if _, exists := seen[task]; exists {
				continue
			}
			if reqSeen != nil {
				if _, dup := reqSeen[task]; dup {
					continue
				}
			} else if len(req.tasks) > 1 {
				reqSeen = make(map[metadb.PersonDirectoryTaskLocation]struct{}, len(req.tasks))
			}
			if reqSeen != nil {
				reqSeen[task] = struct{}{}
			}
			deltaItems++
			deltaBytes += estimatePersonPrepareTaskJSONBytes(task)
		}
		if uniqueCount+deltaItems > personPrepareMaxItems || totalBytes+deltaBytes > personPrepareCoalesceMaxBytes {
			// Preserve strict FIFO order across waves so larger callers are never starved.
			remaining = append(remaining, lane.queue[i:]...)
			break
		}
		for _, task := range req.tasks {
			if _, exists := seen[task]; !exists {
				seen[task] = struct{}{}
			}
		}
		uniqueCount += deltaItems
		totalBytes += deltaBytes
		req.claimed = true
		wave = append(wave, req)
	}
	lane.queue = remaining
	return wave
}

func removeQueuedPrepareReqLocked(lane *personPrepareLane, target *personPrepareReq) {
	for i, req := range lane.queue {
		if req == target {
			copy(lane.queue[i:], lane.queue[i+1:])
			lane.queue[len(lane.queue)-1] = nil
			lane.queue = lane.queue[:len(lane.queue)-1]
			return
		}
	}
}
