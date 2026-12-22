package commit

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

// TestCoordinatorCollectBufRetentionOptContract defines the failure modes for
// retaining Coordinator.collectBuf across sustained >64-request commit waves:
//  1. When MaxRequests == 0 (unbounded request count, as on message DB), batches
//     with 65..512 requests MUST retain collectBuf capacity instead of resetting
//     collectBuf = nil and reallocating on every subsequent commit batch.
//  2. Oversized bursts (> max retained bound) still drop collectBuf so idle
//     memory stays bounded, and Close() clears collectBuf cleanly.
func TestCoordinatorCollectBufRetentionOptContract(t *testing.T) {
	db, err := engine.Open(t.TempDir(), engine.Options{DisableSync: true})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	gate := make(chan struct{})
	firstCommitted := make(chan struct{})
	var once sync.Once
	c := NewCoordinator(db, Config{
		FlushWindow: 20 * time.Millisecond,
		QueueSize:   256,
		MaxRequests: 0,
	})
	defer c.Close()

	c.SetCommitFunc(func(batch *engine.Batch) error {
		once.Do(func() {
			close(firstCommitted)
			<-gate
		})
		return batch.Commit(false)
	})

	// Hold the first commit open while 80 concurrent requests queue up so the
	// second batch collects >64 requests in one shot.
	var firstWG sync.WaitGroup
	firstWG.Add(1)
	go func() {
		defer firstWG.Done()
		res := c.SubmitWithOutcome(context.Background(), Request{
			Records: 1,
			Bytes:   8,
			Build:   func(b *engine.Batch) error { return b.Set([]byte("init"), []byte("1")) },
		})
		if res.Err != nil || res.Outcome != OutcomeCommitted {
			t.Errorf("init submit = (%v, %v), want committed", res.Outcome, res.Err)
		}
	}()
	<-firstCommitted

	const waveCount = 80
	var wg sync.WaitGroup
	wg.Add(waveCount)
	for i := range waveCount {
		go func(idx int) {
			defer wg.Done()
			res := c.SubmitWithOutcome(context.Background(), Request{
				Records: 1,
				Bytes:   8,
				Build: func(b *engine.Batch) error {
					return b.Set([]byte{byte('k'), byte(idx)}, []byte("v"))
				},
			})
			if res.Err != nil || res.Outcome != OutcomeCommitted {
				t.Errorf("wave item %d = (%v, %v), want committed", idx, res.Outcome, res.Err)
			}
		}(i)
	}
	// Wait until all 80 requests are queued in c.requests before releasing gate.
	deadline := time.Now().Add(2 * time.Second)
	for len(c.requests) < waveCount && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(gate)
	firstWG.Wait()
	wg.Wait()

	// Submit one tiny probe to ensure the run loop has finished recycling the
	// 80-request batch into c.collectBuf before inspecting it.
	res := c.SubmitWithOutcome(context.Background(), Request{
		Records: 1,
		Bytes:   8,
		Build:   func(b *engine.Batch) error { return b.Set([]byte("probe"), []byte("1")) },
	})
	if res.Err != nil || res.Outcome != OutcomeCommitted {
		t.Fatalf("probe submit = (%v, %v), want committed", res.Outcome, res.Err)
	}

	// Synchronize with run loop by checking retained capacity via a tiny
	// post-close check? No, Close() clears collectBuf, so submit one more sync
	// request and check cap inside Build (which runs on the single run() loop!).
	var observedCap int
	res = c.SubmitWithOutcome(context.Background(), Request{
		Records: 1,
		Bytes:   8,
		Build: func(b *engine.Batch) error {
			observedCap = cap(c.collectBuf)
			return b.Set([]byte("observe"), []byte("1"))
		},
	})
	if res.Err != nil || res.Outcome != OutcomeCommitted {
		t.Fatalf("observe submit = (%v, %v), want committed", res.Outcome, res.Err)
	}
	if observedCap < waveCount {
		t.Fatalf("retained collectBuf cap = %d after %d-request wave, want >= %d", observedCap, waveCount, waveCount)
	}
}
