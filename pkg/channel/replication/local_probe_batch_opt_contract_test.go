package replication

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

type localProbeContractStore struct {
	mu           sync.Mutex
	loadSizes    []int
	loadBatches  []LoadBatch
	maxBatchSeen int
	loadHook     func(ctx context.Context, batch LoadBatch) (LoadBatchResult, error)
}

func (s *localProbeContractStore) Load(ctx context.Context, batch LoadBatch) (LoadBatchResult, error) {
	s.mu.Lock()
	s.loadSizes = append(s.loadSizes, len(batch.Items))
	if len(batch.Items) > s.maxBatchSeen {
		s.maxBatchSeen = len(batch.Items)
	}
	copied := LoadBatch{Items: append([]LoadRequest(nil), batch.Items...)}
	s.loadBatches = append(s.loadBatches, copied)
	hook := s.loadHook
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, batch)
	}
	items := make([]LoadResult, len(batch.Items))
	for i, req := range batch.Items {
		entries := make([]EntryProbe, len(req.ProbeIndexes))
		for j, idx := range req.ProbeIndexes {
			entries[j] = EntryProbe{Index: idx}
		}
		items[i] = LoadResult{Entries: entries}
	}
	return LoadBatchResult{Items: items}, nil
}

func (s *localProbeContractStore) Sync(_ context.Context, mutations []Mutation) []MutationResult {
	out := make([]MutationResult, len(mutations))
	for i, m := range mutations {
		out[i] = MutationResult{Outcome: ch.AppendOutcomeDurable, LastOffset: m.Manifest.LastOffset}
	}
	return out
}

func (s *localProbeContractStore) LookupCommands(_ context.Context, lookups []CommandLookup) []CommandLookupResult {
	return make([]CommandLookupResult, len(lookups))
}

func (s *localProbeContractStore) Replace(_ context.Context, replacements []RecoveryReplacement) []RecoveryReplacementResult {
	return make([]RecoveryReplacementResult, len(replacements))
}

func (s *localProbeContractStore) Fetch(_ context.Context, ranges []FetchRange) []FetchRangeResult {
	return make([]FetchRangeResult, len(ranges))
}

type localProbeContractLink struct {
	onExchange func(ctx context.Context, to ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, error)
}

func (l *localProbeContractLink) Exchange(ctx context.Context, to ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, error) {
	if l != nil && l.onExchange != nil {
		return l.onExchange(ctx, to, batch)
	}
	items := make([]ExchangeItemResult, len(batch.Items))
	for i, item := range batch.Items {
		res := ExchangeItemResult{RequestID: item.RequestID}
		switch item.Kind {
		case ExchangeProbe:
			res.Probe = ProbeResult{Proof: probeProofFor(*item.Probe)}
		case ExchangeReplicate:
			res.Replicate = ReplicateResult{
				Status:     ReplicateDurable,
				LastOffset: item.Replicate.Manifest.LastOffset,
				Proof:      replicateProofFor(*item.Replicate),
			}
		}
		items[i] = res
	}
	return ExchangeBatchResult{Version: ExchangeVersion, Items: items}, nil
}

// TestLocalRecoveryProbeBatchingOptContract locks every failure mode of the
// dedicated batched local recovery probe owner in Runtime:
//  1. Concurrent local recovery probes coalesce into batched Store.Load calls
//     (len(Items) > 1) so PromiseAuthorityBatch shares one synchronous commit.
//  2. Slow local recovery probes never starve peerPool / peerBatcher remote RPCs
//     even when PeerWorkers == 1.
//  3. Per-item errors (ErrStaleMeta, local store failure) and Load panics stay
//     isolated and never strand sibling waiters.
//  4. Oversized local probe batches split cleanly under MaxBatchBytes so no
//     sibling is rejected with ErrBackpressured.
//  5. Runtime.Close unblocks queued/accepted local probes cleanly without hangs.
func TestLocalRecoveryProbeBatchingOptContract(t *testing.T) {
	t.Run("concurrent_local_recovery_probes_coalesce_into_batched_store_load", func(t *testing.T) {
		firstEntered := make(chan struct{})
		releaseFirst := make(chan struct{})
		var loadCalls atomic.Int32
		store := &localProbeContractStore{
			loadHook: func(_ context.Context, batch LoadBatch) (LoadBatchResult, error) {
				if loadCalls.Add(1) == 1 {
					close(firstEntered)
					<-releaseFirst
				}
				items := make([]LoadResult, len(batch.Items))
				return LoadBatchResult{Items: items}, nil
			},
		}
		rt, err := NewRuntime(RuntimeConfig{
			LocalNode:         1,
			Store:             store,
			Link:              &localProbeContractLink{},
			Goroutines:        goruntimeregistry.New(),
			LocalWorkers:      1,
			PeerWorkers:       4,
			PeerTargetFlight:  2,
			BatchItems:        64,
			BatchBytes:        1 << 20,
			QueueItems:        256,
			QueueBytes:        4 << 20,
			TargetItems:       128,
			TargetBytes:       2 << 20,
			RecoveryPageBytes: 256 << 10,
			PromiseActive:     func() bool { return true },
		})
		if err != nil {
			t.Fatalf("NewRuntime() error = %v", err)
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = rt.Close(ctx)
		}()

		const total = 16
		errCh := make(chan error, total)
		var wg sync.WaitGroup
		startInstall := func(i int) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				key := ch.ChannelKey(fmt.Sprintf("2:cold-%d", i))
				_, installErr := rt.Log().Install(context.Background(), Authority{
					Key:         key,
					ChannelID:   ch.ChannelID{ID: fmt.Sprintf("cold-%d", i), Type: 2},
					ID:          AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
					Leader:      1,
					Voters:      []ch.NodeID{1, 2, 3},
					WriteQuorum: 2,
				})
				errCh <- installErr
			}()
		}

		// Block the sole local probe worker with the first install, then enqueue
		// the remaining 15 installs so they queue behind it and must coalesce.
		startInstall(0)
		select {
		case <-firstEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("first local probe never entered Store.Load")
		}
		for i := 1; i < total; i++ {
			startInstall(i)
		}
		// Give goroutines a brief moment to reach localProbePool queue.
		time.Sleep(30 * time.Millisecond)
		close(releaseFirst)
		wg.Wait()
		close(errCh)
		for installErr := range errCh {
			if installErr != nil {
				t.Fatalf("Install() error = %v", installErr)
			}
		}

		store.mu.Lock()
		maxBatch := store.maxBatchSeen
		sizes := append([]int(nil), store.loadSizes...)
		store.mu.Unlock()
		if maxBatch < 2 {
			t.Fatalf("max local Store.Load batch size = %d (sizes=%v), want >= 2 batched local recovery probes", maxBatch, sizes)
		}
	})

	t.Run("local_recovery_probes_do_not_starve_peer_exchange_pool", func(t *testing.T) {
		localBlocked := make(chan struct{})
		releaseLocal := make(chan struct{})
		var blockedOnce sync.Once
		store := &localProbeContractStore{
			loadHook: func(_ context.Context, batch LoadBatch) (LoadBatchResult, error) {
				blockedOnce.Do(func() {
					close(localBlocked)
					<-releaseLocal
				})
				return LoadBatchResult{Items: make([]LoadResult, len(batch.Items))}, nil
			},
		}
		peerExchangeDispatched := make(chan struct{}, 1)
		link := &localProbeContractLink{
			onExchange: func(_ context.Context, _ ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, error) {
				for _, item := range batch.Items {
					if item.Kind == ExchangeReplicate {
						select {
						case peerExchangeDispatched <- struct{}{}:
						default:
						}
					}
				}
				items := make([]ExchangeItemResult, len(batch.Items))
				for i, item := range batch.Items {
					res := ExchangeItemResult{RequestID: item.RequestID}
					switch item.Kind {
					case ExchangeProbe:
						res.Probe = ProbeResult{Proof: probeProofFor(*item.Probe)}
					case ExchangeReplicate:
						res.Replicate = ReplicateResult{
							Status:     ReplicateDurable,
							LastOffset: item.Replicate.Manifest.LastOffset,
							Proof:      replicateProofFor(*item.Replicate),
						}
					}
					items[i] = res
				}
				return ExchangeBatchResult{Version: ExchangeVersion, Items: items}, nil
			},
		}
		// PeerWorkers == 1 so any local probe executing on peerPool completely
		// starves peerBatcher remote RPCs while Store.Load is blocked.
		rt, err := NewRuntime(RuntimeConfig{
			LocalNode:         1,
			Store:             store,
			Link:              link,
			Goroutines:        goruntimeregistry.New(),
			LocalWorkers:      2,
			PeerWorkers:       1,
			PeerTargetFlight:  1,
			BatchItems:        32,
			BatchBytes:        1 << 20,
			QueueItems:        128,
			QueueBytes:        4 << 20,
			TargetItems:       64,
			TargetBytes:       2 << 20,
			RecoveryPageBytes: 256 << 10,
			PromiseActive:     func() bool { return true },
		})
		if err != nil {
			t.Fatalf("NewRuntime() error = %v", err)
		}
		defer func() {
			close(releaseLocal)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = rt.Close(ctx)
		}()

		installDone := make(chan error, 1)
		go func() {
			_, installErr := rt.Log().Install(context.Background(), Authority{
				Key:         "2:slow-local",
				ChannelID:   ch.ChannelID{ID: "slow-local", Type: 2},
				ID:          AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
				Leader:      1,
				Voters:      []ch.NodeID{1, 2, 3},
				WriteQuorum: 2,
			})
			installDone <- installErr
		}()

		select {
		case <-localBlocked:
		case <-time.After(2 * time.Second):
			t.Fatal("local probe never blocked in Store.Load")
		}

		req := testReplicateRequest(t, "2:hot-peer", "hot-peer", 1, []byte("hello"))
		repDone := make(chan error, 1)
		if err := rt.peers.submit(context.Background(), 2, req, func(_ ReplicateResult, err error) {
			repDone <- err
		}); err != nil {
			t.Fatalf("submitReplicate() error = %v", err)
		}

		select {
		case <-peerExchangeDispatched:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("peer ExchangeReplicate starved behind blocked local recovery probe on peerPool")
		}
		if err := <-repDone; err != nil {
			t.Fatalf("peer replicate callback error = %v", err)
		}
	})

	t.Run("local_probe_batch_preserves_per_item_errors_stale_and_panic_isolation", func(t *testing.T) {
		boomErr := errors.New("disk read boom")
		firstEntered := make(chan struct{})
		releaseFirst := make(chan struct{})
		var calls atomic.Int32
		store := &localProbeContractStore{
			loadHook: func(_ context.Context, batch LoadBatch) (LoadBatchResult, error) {
				call := calls.Add(1)
				if call == 1 {
					close(firstEntered)
					<-releaseFirst
					return LoadBatchResult{Items: make([]LoadResult, len(batch.Items))}, nil
				}
				items := make([]LoadResult, len(batch.Items))
				for i, req := range batch.Items {
					switch req.ChannelKey {
					case "2:stale":
						items[i].Err = ch.ErrStaleMeta
					case "2:boom":
						items[i].Err = boomErr
					case "2:panic":
						panic("simulated store panic")
					}
				}
				return LoadBatchResult{Items: items}, nil
			},
		}
		rt, err := NewRuntime(RuntimeConfig{
			LocalNode:         1,
			Store:             store,
			Link:              &localProbeContractLink{},
			Goroutines:        goruntimeregistry.New(),
			LocalWorkers:      1,
			PeerWorkers:       2,
			PeerTargetFlight:  2,
			BatchItems:        32,
			BatchBytes:        1 << 20,
			QueueItems:        128,
			QueueBytes:        4 << 20,
			TargetItems:       64,
			TargetBytes:       2 << 20,
			RecoveryPageBytes: 256 << 10,
			PromiseActive:     func() bool { return true },
		})
		if err != nil {
			t.Fatalf("NewRuntime() error = %v", err)
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = rt.Close(ctx)
		}()

		install := func(key string) chan error {
			chErr := make(chan error, 1)
			go func() {
				_, e := rt.Log().Install(context.Background(), Authority{
					Key:         ch.ChannelKey(key),
					ChannelID:   ch.ChannelID{ID: key[2:], Type: 2},
					ID:          AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
					Leader:      1,
					Voters:      []ch.NodeID{1, 2, 3},
					WriteQuorum: 2,
				})
				chErr <- e
			}()
			return chErr
		}

		c0 := install("2:blocker")
		<-firstEntered
		cOK := install("2:ok")
		cStale := install("2:stale")
		cBoom := install("2:boom")
		time.Sleep(30 * time.Millisecond)
		close(releaseFirst)

		if err := <-c0; err != nil {
			t.Fatalf("blocker install error = %v", err)
		}
		if err := <-cOK; err != nil {
			t.Fatalf("ok sibling install error = %v, want nil", err)
		}
		if err := <-cStale; !errors.Is(err, ch.ErrStaleMeta) {
			t.Fatalf("stale sibling install error = %v, want ErrStaleMeta", err)
		}
		if err := <-cBoom; !errors.Is(err, boomErr) {
			t.Fatalf("boom sibling install error = %v, want %v", err, boomErr)
		}

		cPanic := install("2:panic")
		if err := <-cPanic; !errors.Is(err, errPeerExchangePanic) {
			t.Fatalf("panic install error = %v, want errPeerExchangePanic", err)
		}
	})

	t.Run("local_probe_batch_splits_oversized_byte_batches_without_backpressuring_siblings", func(t *testing.T) {
		firstEntered := make(chan struct{})
		releaseFirst := make(chan struct{})
		var calls atomic.Int32
		const maxBytes = 512
		store := &localProbeContractStore{
			loadHook: func(_ context.Context, batch LoadBatch) (LoadBatchResult, error) {
				if calls.Add(1) == 1 {
					close(firstEntered)
					<-releaseFirst
				}
				totalBytes := 0
				for _, item := range batch.Items {
					totalBytes += 64 + len(item.ChannelKey) + len(item.ChannelID.ID) + len(item.ProbeIndexes)*192
				}
				if totalBytes > maxBytes {
					return LoadBatchResult{}, ch.ErrBackpressured
				}
				return LoadBatchResult{Items: make([]LoadResult, len(batch.Items))}, nil
			},
		}
		rt, err := NewRuntime(RuntimeConfig{
			LocalNode:         1,
			Store:             store,
			Link:              &localProbeContractLink{},
			Goroutines:        goruntimeregistry.New(),
			LocalWorkers:      1,
			PeerWorkers:       2,
			PeerTargetFlight:  2,
			BatchItems:        16,
			BatchBytes:        maxBytes,
			QueueItems:        64,
			QueueBytes:        4096,
			TargetItems:       32,
			TargetBytes:       2048,
			RecoveryPageBytes: 128,
			PromiseActive:     func() bool { return true },
		})
		if err != nil {
			t.Fatalf("NewRuntime() error = %v", err)
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = rt.Close(ctx)
		}()

		const total = 8
		errs := make([]chan error, total)
		for i := 0; i < total; i++ {
			idx := i
			errs[idx] = make(chan error, 1)
			go func() {
				id := fmt.Sprintf("long-channel-identifier-number-%02d", idx)
				_, e := rt.Log().Install(context.Background(), Authority{
					Key:         ch.ChannelKey("2:" + id),
					ChannelID:   ch.ChannelID{ID: id, Type: 2},
					ID:          AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
					Leader:      1,
					Voters:      []ch.NodeID{1, 2, 3},
					WriteQuorum: 2,
				})
				errs[idx] <- e
			}()
			if idx == 0 {
				<-firstEntered
			}
		}
		time.Sleep(30 * time.Millisecond)
		close(releaseFirst)
		for i, chErr := range errs {
			if err := <-chErr; err != nil {
				t.Fatalf("install[%d] error = %v, want nil (sub-batch split under MaxBatchBytes)", i, err)
			}
		}
	})

	t.Run("local_probe_pool_close_unblocks_accepted_waiters_cleanly", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		var enteredOnce sync.Once
		store := &localProbeContractStore{
			loadHook: func(ctx context.Context, batch LoadBatch) (LoadBatchResult, error) {
				enteredOnce.Do(func() { close(entered) })
				select {
				case <-release:
				case <-ctx.Done():
					return LoadBatchResult{}, ctx.Err()
				}
				return LoadBatchResult{Items: make([]LoadResult, len(batch.Items))}, nil
			},
		}
		rt, err := NewRuntime(RuntimeConfig{
			LocalNode:         1,
			Store:             store,
			Link:              &localProbeContractLink{},
			Goroutines:        goruntimeregistry.New(),
			LocalWorkers:      1,
			PeerWorkers:       2,
			PeerTargetFlight:  2,
			BatchItems:        16,
			BatchBytes:        1 << 20,
			QueueItems:        64,
			QueueBytes:        4 << 20,
			TargetItems:       32,
			TargetBytes:       2 << 20,
			RecoveryPageBytes: 256 << 10,
			PromiseActive:     func() bool { return true },
		})
		if err != nil {
			t.Fatalf("NewRuntime() error = %v", err)
		}

		res0 := make(chan error, 1)
		res1 := make(chan error, 1)
		go func() {
			_, e := rt.Log().Install(context.Background(), Authority{
				Key: "2:close-0", ChannelID: ch.ChannelID{ID: "close-0", Type: 2},
				ID:     AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
				Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
			})
			res0 <- e
		}()
		<-entered
		go func() {
			_, e := rt.Log().Install(context.Background(), Authority{
				Key: "2:close-1", ChannelID: ch.ChannelID{ID: "close-1", Type: 2},
				ID:     AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
				Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
			})
			res1 <- e
		}()
		time.Sleep(30 * time.Millisecond)

		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := rt.Close(closeCtx); err != nil {
			t.Fatalf("Runtime.Close() error = %v", err)
		}
		close(release)
		select {
		case err := <-res0:
			if err == nil {
				t.Fatal("blocked install should fail after Runtime.Close")
			}
		case <-time.After(time.Second):
			t.Fatal("blocked install hung after Runtime.Close")
		}
		select {
		case err := <-res1:
			if err == nil {
				t.Fatal("queued install should fail after Runtime.Close")
			}
		case <-time.After(time.Second):
			t.Fatal("queued install hung after Runtime.Close")
		}
	})
}
