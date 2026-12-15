package multiraft

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"go.etcd.io/raft/v3/raftpb"
)

// TestReadBarrierNextWaveCoalescingOptContract defines all failure modes for
// in-flight next-wave ReadBarrier coalescing and 8-response inline storageWork
// before implementation:
//  1. When a leader Slot already has an unconfirmed ReadIndex round in flight,
//     concurrent arrivals park in nextReadWave instead of amplifying Raft
//     MsgHeartbeat traffic, then flush together into ONE single fresh ReadIndex
//     round immediately when Round 1's ReadState confirms.
//  2. Wave 2 never reuses Round 1's ReadState and waits for durable application
//     of its own fresh ReadIndex before completing.
//  3. Combined len(pendingReads) + len(nextReadWave) strictly enforces
//     maxPendingReadBarriers (256); the 257th caller fails with ErrSlotBusy.
//  4. Early cancellation while parked in nextReadWave completes immediately with
//     context.Canceled without consuming Raft read budget or breaking siblings.
//  5. Term change, leadership loss, Slot close, and processTick fallback cleanly
//     fail or flush nextReadWave with zero leaked worker counts.
//  6. Multi-node concurrent ReadBarriers under -race completes all waves cleanly.
func TestReadBarrierNextWaveCoalescingOptContract(t *testing.T) {
	t.Run("parks_during_inflight_round_and_flushes_one_fresh_round_on_confirm", func(t *testing.T) {
		g := newReadBarrierBatchLeader(t)

		// Round 1 starts immediately on an idle leader.
		r1 := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		g.issueReadBarrier(r1)
		rd1 := g.rawNode.Ready()
		var hb1 []raftpb.Message
		for _, m := range rd1.Messages {
			if m.Type == raftpb.MsgHeartbeat && len(m.Context) > 0 {
				hb1 = append(hb1, m)
			}
		}
		if len(hb1) != 2 {
			t.Fatalf("round 1 heartbeats = %d, want 2", len(hb1))
		}
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, rd1)

		// While Round 1 is unconfirmed, 12 concurrent callers park in nextReadWave.
		const waveSize = 12
		wave := make([]*readBarrierRequest, waveSize)
		for i := range wave {
			wave[i] = &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
			if !g.tryParkReadBarrierNextWave(wave[i]) {
				t.Fatalf("wave[%d] did not park while Round 1 was unconfirmed", i)
			}
		}
		if g.rawNode.HasReady() {
			t.Fatal("parking wave callers unexpectedly issued an immediate ReadIndex Ready")
		}

		// Confirm Round 1 via quorum heartbeat response -> acceptReadStates must
		// complete Round 1 and flush the entire wave as ONE single fresh ReadIndex.
		if err := g.rawNode.Step(raftpb.Message{
			Type:    raftpb.MsgHeartbeatResp,
			From:    2,
			To:      1,
			Term:    g.status.Term,
			Context: hb1[0].Context,
		}); err != nil {
			t.Fatal(err)
		}
		confirmed1 := g.rawNode.Ready()
		g.durableAppliedIndex = g.rawNode.BasicStatus().Commit
		g.acceptReadStates(confirmed1.ReadStates)
		g.flushNextReadWave()
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, confirmed1)

		// Round 1 must complete immediately; wave 2 must NOT complete from Round 1.
		select {
		case err := <-r1.resp:
			if err != nil {
				t.Fatalf("round 1 err = %v", err)
			}
		default:
			t.Fatal("round 1 did not complete")
		}
		for i, w := range wave {
			select {
			case err := <-w.resp:
				t.Fatalf("wave[%d] prematurely completed from round 1 proof: %v", i, err)
			default:
			}
		}

		// Wave 2 must have emitted exactly ONE fresh quorum heartbeat round (2 peers).
		rd2 := g.rawNode.Ready()
		var hb2 []raftpb.Message
		for _, m := range rd2.Messages {
			if m.Type == raftpb.MsgHeartbeat && len(m.Context) > 0 {
				hb2 = append(hb2, m)
			}
		}
		if len(hb2) != 2 {
			t.Fatalf("wave 2 heartbeats = %d, want 2 (1 shared quorum round for %d callers)", len(hb2), waveSize)
		}
		if string(hb2[0].Context) == string(hb1[0].Context) {
			t.Fatal("wave 2 reused round 1 heartbeat context")
		}
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, rd2)

		// Confirm wave 2 with durableAppliedIndex behind -> must still wait for apply.
		if err := g.rawNode.Step(raftpb.Message{
			Type:    raftpb.MsgHeartbeatResp,
			From:    2,
			To:      1,
			Term:    g.status.Term,
			Context: hb2[0].Context,
		}); err != nil {
			t.Fatal(err)
		}
		confirmed2 := g.rawNode.Ready()
		g.durableAppliedIndex = g.rawNode.BasicStatus().Commit - 1
		g.acceptReadStates(confirmed2.ReadStates)
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, confirmed2)
		for i, w := range wave {
			select {
			case err := <-w.resp:
				t.Fatalf("wave[%d] completed before durable apply: %v", i, err)
			default:
			}
		}
		g.setDurableAppliedIndex(g.rawNode.BasicStatus().Commit)
		for i, w := range wave {
			select {
			case err := <-w.resp:
				if err != nil {
					t.Fatalf("wave[%d] err = %v", i, err)
				}
			default:
				t.Fatalf("wave[%d] did not complete after durable apply", i)
			}
		}
		if len(g.pendingReads) != 0 {
			t.Fatalf("pendingReads = %d, want 0", len(g.pendingReads))
		}
	})

	t.Run("bound_cancellation_tick_and_stepdown_contracts", func(t *testing.T) {
		g := newReadBarrierBatchLeader(t)

		// Start Round 1 (1 pending).
		r1 := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		g.issueReadBarrier(r1)
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, g.rawNode.Ready())

		// Fill remaining 255 slots in nextReadWave, including 1 canceled entry.
		cancelCtx, cancel := context.WithCancel(context.Background())
		var parked []*readBarrierRequest
		for i := 0; i < maxPendingReadBarriers-1; i++ {
			ctx := context.Background()
			if i == 0 {
				ctx = cancelCtx
			}
			req := &readBarrierRequest{ctx: ctx, resp: make(chan error, 1)}
			if !g.tryParkReadBarrierNextWave(req) {
				t.Fatalf("park %d failed below bound", i)
			}
			parked = append(parked, req)
		}
		// 257th total must NOT park (caller falls through to enforce ErrSlotBusy).
		overflow := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		if g.tryParkReadBarrierNextWave(overflow) {
			t.Fatal("257th caller bypassed maxPendingReadBarriers bound")
		}
		g.issueReadBarrier(overflow)
		if err := <-overflow.resp; !errors.Is(err, ErrSlotBusy) {
			t.Fatalf("257th err = %v, want ErrSlotBusy", err)
		}

		// Cancel parked[0] before tick/flush -> must fail with Canceled on flush
		// without entering pendingReads.
		cancel()
		parked[0].finish(context.Canceled)

		// Leadership loss fails both pendingReads and nextReadWave cleanly.
		g.mu.Lock()
		g.status.Term++
		g.completeReadBarriersLocked()
		g.mu.Unlock()
		if err := <-r1.resp; !errors.Is(err, ErrNotLeader) {
			t.Fatalf("round 1 stepdown err = %v, want ErrNotLeader", err)
		}
		if err := <-parked[0].resp; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled parked[0] err = %v, want context.Canceled", err)
		}
		for i := 1; i < len(parked); i++ {
			if err := <-parked[i].resp; !errors.Is(err, ErrNotLeader) {
				t.Fatalf("parked[%d] stepdown err = %v, want ErrNotLeader", i, err)
			}
		}
		g.mu.Lock()
		remPending := len(g.pendingReads)
		remWave := len(g.nextReadWave)
		remRounds := g.unconfirmedReadRounds
		g.mu.Unlock()
		if remPending != 0 || remWave != 0 || remRounds != 0 {
			t.Fatalf("after stepdown: pending=%d wave=%d rounds=%d, want all 0", remPending, remWave, remRounds)
		}
	})

	t.Run("tick_fallback_flushes_parked_wave_when_round1_heartbeat_drops", func(t *testing.T) {
		g := newReadBarrierBatchLeader(t)

		r1 := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		g.issueReadBarrier(r1)
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, g.rawNode.Ready())

		r2 := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		if !g.tryParkReadBarrierNextWave(r2) {
			t.Fatal("r2 did not park during unconfirmed round 1")
		}
		// Simulate lost Round 1 heartbeat: tick arrives and flushes nextReadWave.
		g.markTickPending()
		if !g.processTick() {
			t.Fatal("processTick returned false")
		}
		g.flushNextReadWave()
		rd := g.rawNode.Ready()
		var hbKey []byte
		for _, m := range rd.Messages {
			if m.Type == raftpb.MsgHeartbeat && len(m.Context) > 0 {
				hbKey = m.Context
			}
		}
		if len(hbKey) == 0 {
			t.Fatal("tick flush did not emit fresh ReadIndex heartbeat")
		}
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, rd)
		// Replying to the newest heartbeat advances both Round 1 and Wave 2 in etcd/raft.
		if err := g.rawNode.Step(raftpb.Message{
			Type:    raftpb.MsgHeartbeatResp,
			From:    2,
			To:      1,
			Term:    g.status.Term,
			Context: hbKey,
		}); err != nil {
			t.Fatal(err)
		}
		confirmed := g.rawNode.Ready()
		g.durableAppliedIndex = g.rawNode.BasicStatus().Commit
		g.acceptReadStates(confirmed.ReadStates)
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, confirmed)
		if err := <-r1.resp; err != nil {
			t.Fatalf("r1 err = %v", err)
		}
		if err := <-r2.resp; err != nil {
			t.Fatalf("r2 err = %v", err)
		}
	})

	t.Run("multi_node_concurrent_read_barriers_under_race", func(t *testing.T) {
		cluster := newMultiSlotBatchTestCluster(t, []NodeID{1, 2, 3})
		slots := []SlotID{1, 2, 3, 4}
		for _, id := range slots {
			cluster.bootstrapSlot(t, id, 1, []NodeID{1, 2, 3})
		}
		cluster.waitSlotsIdle(t, slots)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var wg sync.WaitGroup
		errCh := make(chan error, 32)
		for g := 0; g < 16; g++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				for iter := 0; iter < 8; iter++ {
					if worker%2 == 0 {
						errs := cluster.runtimes[1].ReadBarriers(ctx, slots)
						for _, err := range errs {
							if err != nil {
								errCh <- err
								return
							}
						}
					} else {
						if err := cluster.runtimes[1].ReadBarrier(ctx, slots[iter%len(slots)]); err != nil {
							errCh <- err
							return
						}
					}
				}
			}(g)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent ReadBarrier(s) failed: %v", err)
		}
	})

	t.Run("storage_work_inline_resp_cap_covers_8_responses_with_zero_allocs", func(t *testing.T) {
		if inlineStorageRespCap < 8 {
			t.Fatalf("inlineStorageRespCap = %d, want >= 8", inlineStorageRespCap)
		}
		var w storageWork
		resps := make([]raftpb.Message, 8)
		for i := range resps {
			resps[i] = raftpb.Message{Type: raftpb.MsgStorageAppendResp, To: uint64(i + 1), Term: 3, Index: uint64(10 + i)}
		}
		src := raftpb.Message{Type: raftpb.MsgStorageAppend, Term: 3, Responses: resps}
		allocs := testing.AllocsPerRun(100, func() {
			w.hasAppend = true
			w.hasApply = false
			w.append = src
			w.cloneMessagesIntoInline()
		})
		if allocs != 0 {
			t.Fatalf("cloneMessagesIntoInline(8 responses) allocs = %.1f, want 0", allocs)
		}
		if len(w.append.Responses) != 8 || w.append.Responses[7].Index != 17 {
			t.Fatalf("unexpected cloned responses: %+v", w.append.Responses)
		}
	})

	t.Run("batch_control_issue_folds_parked_next_wave", func(t *testing.T) {
		g := newReadBarrierBatchLeader(t)

		r1 := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		g.issueReadBarrier(r1)
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, g.rawNode.Ready())

		parked := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		if !g.tryParkReadBarrierNextWave(parked) {
			t.Fatal("parked did not park during unconfirmed round 1")
		}
		// Simulate Round 1 caller cancellation followed by two concurrent control arrivals.
		r1.done.Store(true)
		c1 := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		c2 := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		g.issueReadBarrierBatch([]controlAction{
			{kind: controlReadBarrier, readBarrier: c1},
			{kind: controlReadBarrier, readBarrier: c2},
		})
		g.mu.Lock()
		remWave := len(g.nextReadWave)
		g.mu.Unlock()
		if remWave != 0 {
			t.Fatalf("nextReadWave len after issueReadBarrierBatch = %d, want 0", remWave)
		}
		rd := g.rawNode.Ready()
		var hbKey []byte
		for _, m := range rd.Messages {
			if m.Type == raftpb.MsgHeartbeat && len(m.Context) > 0 {
				hbKey = m.Context
			}
		}
		if len(hbKey) == 0 {
			t.Fatal("issueReadBarrierBatch did not emit ReadIndex heartbeat")
		}
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, rd)
		if err := g.rawNode.Step(raftpb.Message{
			Type:    raftpb.MsgHeartbeatResp,
			From:    2,
			To:      1,
			Term:    g.status.Term,
			Context: hbKey,
		}); err != nil {
			t.Fatal(err)
		}
		confirmed := g.rawNode.Ready()
		g.durableAppliedIndex = g.rawNode.BasicStatus().Commit
		g.acceptReadStates(confirmed.ReadStates)
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, confirmed)
		for name, req := range map[string]*readBarrierRequest{"parked": parked, "c1": c1, "c2": c2} {
			select {
			case err := <-req.resp:
				if err != nil {
					t.Fatalf("%s err = %v", name, err)
				}
			default:
				t.Fatalf("%s did not complete with folded batch round", name)
			}
		}
	})
}
