package channelappend

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type sequenceTestResolver struct {
	targets []AuthorityTarget
	idx     atomic.Int32
}

func (r *sequenceTestResolver) ResolveAppendAuthority(context.Context, ChannelID) (AuthorityTarget, error) {
	i := int(r.idx.Add(1) - 1)
	if i >= len(r.targets) {
		i = len(r.targets) - 1
	}
	return r.targets[i], nil
}

type failingLocalSubmitter struct {
	err error
}

func (a failingLocalSubmitter) SubmitLocal(_ context.Context, _ AuthorityTarget, items []SendBatchItem) (*Future, error) {
	f := newFuture(len(items))
	out := make([]SendBatchItemResult, len(items))
	for i := range items {
		out[i] = SendBatchItemResult{Err: a.err}
	}
	f.complete(out)
	return f, nil
}

type okLocalSubmitter struct{}

func (okLocalSubmitter) SubmitLocal(_ context.Context, _ AuthorityTarget, items []SendBatchItem) (*Future, error) {
	f := newFuture(len(items))
	out := make([]SendBatchItemResult, len(items))
	for i := range items {
		out[i] = SendBatchItemResult{Result: SendResult{MessageID: 1, MessageSeq: 1, Reason: ReasonSuccess}}
	}
	f.complete(out)
	return f, nil
}

// TestRouterPayloadNotRetainedOptContract defines all failure modes for
// fail-safe PayloadNotRetained reporting in channelappend.Router before
// implementation:
//  1. Remote-forwarded SendOne and SendBatchEach report PayloadNotRetained=true
//     on both success and remote error.
//  2. Local-authority SendOne and SendBatchEach ALWAYS report PayloadNotRetained=false.
//  3. A retry sequence that touches local authority first (ErrStaleRoute) and
//     then succeeds via remote forward MUST STILL report PayloadNotRetained=false.
//  4. Pre-local failures (nil resolver / ErrRouteNotReady) report PayloadNotRetained=true.
func TestRouterPayloadNotRetainedOptContract(t *testing.T) {
	ch := ChannelID{ID: "g-pnr", Type: 2}
	remoteTarget := AuthorityTarget{ChannelID: ch, LeaderNodeID: 2, Epoch: 1, LeaderEpoch: 1}
	localTarget := AuthorityTarget{ChannelID: ch, LeaderNodeID: 1, Epoch: 1, LeaderEpoch: 1}

	newItem := func() SendBatchItem {
		return SendBatchItem{
			Context:  context.Background(),
			Deadline: time.Now().Add(time.Second),
			Command: SendCommand{
				FromUID:      "u1",
				ChannelID:    ch.ID,
				ChannelType:  ch.Type,
				ClientMsgNo:  "cmn-1",
				Payload:      []byte("hello-payload"),
				PayloadOwned: true,
			},
		}
	}

	t.Run("remote_forward_success_and_error_set_PayloadNotRetained", func(t *testing.T) {
		remote := &singleOptZeroAllocRemote{}
		r := NewRouter(RouterOptions{
			LocalNodeID: 1,
			Resolver:    singleOptTestResolver{target: remoteTarget},
			Local:       okLocalSubmitter{},
			Remote:      remote,
		})
		res := r.SendOne(newItem())
		if res.Err != nil || !res.PayloadNotRetained {
			t.Fatalf("remote SendOne = (%+v), want nil err and PayloadNotRetained=true", res)
		}

		// Batch path also marks remote-forwarded items PayloadNotRetained=true.
		batchRes := r.SendBatch([]SendBatchItem{newItem(), newItem()})
		for i, br := range batchRes {
			if br.Err != nil || !br.PayloadNotRetained {
				t.Fatalf("remote SendBatch[%d] = %+v, want PayloadNotRetained=true", i, br)
			}
		}

		// Remote non-retryable error also did not retain payload locally.
		remote.failErr = errors.New("remote rejected")
		errRes := r.SendOne(newItem())
		if errRes.Err == nil || !errRes.PayloadNotRetained {
			t.Fatalf("remote error SendOne = %+v, want err and PayloadNotRetained=true", errRes)
		}
	})

	t.Run("local_authority_never_sets_PayloadNotRetained", func(t *testing.T) {
		r := NewRouter(RouterOptions{
			LocalNodeID: 1,
			Resolver:    singleOptTestResolver{target: localTarget},
			Local:       okLocalSubmitter{},
			Remote:      &singleOptZeroAllocRemote{},
		})
		res := r.SendOne(newItem())
		if res.Err != nil || res.PayloadNotRetained {
			t.Fatalf("local SendOne = %+v, want PayloadNotRetained=false", res)
		}
		batchRes := r.SendBatch([]SendBatchItem{newItem(), newItem()})
		for i, br := range batchRes {
			if br.Err != nil || br.PayloadNotRetained {
				t.Fatalf("local SendBatch[%d] = %+v, want PayloadNotRetained=false", i, br)
			}
		}
	})

	t.Run("local_retry_then_remote_keeps_PayloadNotRetained_false", func(t *testing.T) {
		resv := &sequenceTestResolver{targets: []AuthorityTarget{localTarget, remoteTarget}}
		r := NewRouter(RouterOptions{
			LocalNodeID:      1,
			Resolver:         resv,
			Local:            failingLocalSubmitter{err: ErrStaleRoute},
			Remote:           &singleOptZeroAllocRemote{},
			MaxRouteAttempts: 3,
			RetryBackoff:     time.Millisecond,
		})
		res := r.SendOne(newItem())
		if res.Err != nil {
			t.Fatalf("local->remote retry SendOne err = %v", res.Err)
		}
		if res.PayloadNotRetained {
			t.Fatalf("local->remote retry MUST keep PayloadNotRetained=false once local authority was invoked")
		}
	})

	t.Run("pre_local_failure_sets_PayloadNotRetained", func(t *testing.T) {
		r := NewRouter(RouterOptions{LocalNodeID: 1})
		res := r.SendOne(newItem())
		if !errors.Is(res.Err, ErrRouteNotReady) || !res.PayloadNotRetained {
			t.Fatalf("nil resolver SendOne = %+v, want ErrRouteNotReady and PayloadNotRetained=true", res)
		}
	})
}
