package commit

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
)

// TestRequestBatchBeginCohortOptContract defines all failure modes for
// avoiding heap escape of rpctrace.CommitCohortRef on untraced commit batches:
//  1. Untraced batches (trace == nil or empty CommitObservation) return nil
//     with 0 heap allocations per call.
//  2. Traced batches with an active CommitObservation return a non-nil
//     CommitCohortRef with populated Instance and record the cohort on every
//     traced request in the batch.
func TestRequestBatchBeginCohortOptContract(t *testing.T) {
	untracedNil := requestBatch{
		requests: []pendingRequest{
			{trace: nil},
			{trace: &requestTrace{}},
		},
	}
	if got := untracedNil.beginCohort(); got != nil {
		t.Fatalf("untraced beginCohort() = %+v, want nil", got)
	}

	if !raceEnabled {
		allocs := testing.AllocsPerRun(200, func() {
			if ref := untracedNil.beginCohort(); ref != nil {
				t.Fatalf("unexpected non-nil ref: %+v", ref)
			}
		})
		if allocs != 0 {
			t.Fatalf("untraced requestBatch.beginCohort() allocs = %.1f/op, want 0", allocs)
		}
	}

	// Traced batch path must still allocate and return a valid CommitCohortRef.
	rec, err := rpctrace.NewRecorder(1)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	tr := rec.Start(context.Background(), rpctrace.SideServer, 91)
	obs := rpctrace.NewCommitObservation(tr)
	tracedReq := pendingRequest{trace: &requestTrace{trace: tr, observation: obs}}
	tracedBatch := requestBatch{requests: []pendingRequest{tracedReq}}
	ref := tracedBatch.beginCohort()
	if ref == nil || ref.Instance == "" {
		t.Fatalf("traced beginCohort() = %+v, want non-nil ref with Instance", ref)
	}
	if tracedReq.trace.count != 1 {
		t.Fatalf("traced request cohort attempt count = %d, want 1", tracedReq.trace.count)
	}
}
