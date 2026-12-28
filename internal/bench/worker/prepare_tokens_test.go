package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/bench/model"
	"github.com/stretchr/testify/require"
)

func TestPrepareBenchTokensFansOutConcurrentlyAndCoversAllUsersOnce(t *testing.T) {
	var (
		inflight    atomic.Int32
		maxInflight atomic.Int32
		seenMu      sync.Mutex
		seenUIDs    = make(map[string]int, 4500)
	)
	gate := make(chan struct{})
	entered := make(chan struct{}, 16)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/bench/v1/users/tokens", r.URL.Path)
		cur := inflight.Add(1)
		for {
			prev := maxInflight.Load()
			if cur <= prev || maxInflight.CompareAndSwap(prev, cur) {
				break
			}
		}
		entered <- struct{}{}
		<-gate
		defer inflight.Add(-1)

		var req model.BatchTokensRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		seenMu.Lock()
		for _, u := range req.Users {
			seenUIDs[u.UID]++
		}
		seenMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"accepted":1000}`))
	}))
	defer srv.Close()

	assignment := Assignment{
		RunID:    "run-concurrent-tokens",
		WorkerID: "worker-1",
		Target: model.Target{
			API:      model.TargetAPIConfig{Addrs: []string{srv.URL}},
			BenchAPI: model.BenchAPIConfig{Enabled: true, Addrs: []string{srv.URL}},
		},
		Scenario: model.Scenario{
			Prepare: model.PrepareConfig{Concurrency: 4},
			Identity: model.IdentityConfig{
				TotalUsers:   4500,
				UIDPrefix:    "prep-u",
				DevicePrefix: "prep-d",
				Token:        model.TokenConfig{Mode: "bench_api"},
			},
		},
		Plan: model.WorkerPlan{
			IdentityRange: model.Range{Start: 0, End: 4500},
		},
	}

	done := make(chan error, 1)
	go func() {
		done <- prepareBenchTokens(context.Background(), assignment)
	}()

	// Wait for at least 4 concurrent batches to enter simultaneously.
	for range 4 {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			close(gate)
			t.Fatalf("expected 4 concurrent token batches in flight, max=%d", maxInflight.Load())
		}
	}
	close(gate)

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("prepareBenchTokens did not finish")
	}
	require.GreaterOrEqual(t, maxInflight.Load(), int32(4))
	require.Len(t, seenUIDs, 4500)
	for uid, count := range seenUIDs {
		require.Equal(t, 1, count, "uid %s seen %d times", uid, count)
	}
}

func TestPrepareBenchTokensCancelsAndJoinsOnFailure(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
			return
		}
		time.Sleep(50 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"accepted":1000}`))
	}))
	defer srv.Close()

	assignment := Assignment{
		RunID:    "run-fail-tokens",
		WorkerID: "worker-1",
		Target: model.Target{
			API:      model.TargetAPIConfig{Addrs: []string{srv.URL}},
			BenchAPI: model.BenchAPIConfig{Enabled: true, Addrs: []string{srv.URL}},
		},
		Scenario: model.Scenario{
			Prepare: model.PrepareConfig{Concurrency: 4},
			Identity: model.IdentityConfig{
				TotalUsers:   8000,
				UIDPrefix:    "fail-u",
				DevicePrefix: "fail-d",
				Token:        model.TokenConfig{Mode: "bench_api"},
			},
		},
		Plan: model.WorkerPlan{
			IdentityRange: model.Range{Start: 0, End: 8000},
		},
	}

	err := prepareBenchTokens(context.Background(), assignment)
	require.Error(t, err)
	require.Contains(t, err.Error(), "prepare bench tokens")
}
