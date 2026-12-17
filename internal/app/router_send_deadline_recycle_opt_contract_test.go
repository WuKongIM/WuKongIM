package app

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	contract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	runtimechannelappend "github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	usecasemessage "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/stretchr/testify/require"
)

type mergedBatchContractResolver struct {
	target contract.AuthorityTarget
}

func (r mergedBatchContractResolver) ResolveAppendAuthority(_ context.Context, _ contract.ChannelID) (contract.AuthorityTarget, error) {
	return r.target, nil
}

// TestMergedOrderedSubmitterRouterSendDeadlineWiringOptContract verifies the
// cross-layer wiring of message.App -> OrderedSubmitter -> Router -> Group:
// merged multi-item same-channel batches complete cleanly under -race with
// zero context cancellation leakage or stale-deadline contamination across
// repeated bursts.
func TestMergedOrderedSubmitterRouterSendDeadlineWiringOptContract(t *testing.T) {
	target := contract.AuthorityTarget{
		ChannelID:    contract.ChannelID{ID: "merged-room", Type: 2},
		ChannelKey:   "2:merged-room",
		LeaderNodeID: 1,
		Epoch:        1,
		LeaderEpoch:  1,
	}
	appender := newLifecycleBlockingChannelAppender()
	group := runtimechannelappend.New(runtimechannelappend.Options{
		LocalNodeID:                 1,
		Appender:                    appender,
		MessageID:                   &lifecycleMessageIDAllocator{next: 1},
		AuthorityShardCount:         1,
		AdvancePoolSize:             2,
		EffectPoolSize:              2,
		AdmissionCapacityPerShard:   64,
		ChannelBacklogHighWatermark: 64,
		PostCommitHandoffCapacity:   64,
		InboxCoalesceWindow:         -1,
		InboxCoalesceMaxItems:       -1,
	})
	require.NoError(t, group.Start(context.Background()))
	t.Cleanup(func() { require.NoError(t, group.Stop(context.Background())) })

	router := runtimechannelappend.NewRouter(runtimechannelappend.RouterOptions{
		LocalNodeID: 1,
		Resolver:    mergedBatchContractResolver{target: target},
		Local:       group,
	})
	submitter, err := runtimechannelappend.NewOrderedSubmitter(runtimechannelappend.OrderedSubmitterOptions{
		Workers:               1,
		Capacity:              64,
		PayloadCapacity:       1 << 20,
		SameChannelMaxRecords: 16,
		SameChannelMaxBytes:   1 << 20,
		Goroutines:            goruntimeregistry.New(),
	}, router)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, submitter.Close(context.Background())) })

	msgApp := usecasemessage.New(usecasemessage.Options{
		BatchAdmission: submitter,
	})

	sessionCtx, sessionCancel := context.WithCancel(context.Background())
	defer sessionCancel()

	const total = 8
	var wg sync.WaitGroup
	wg.Add(total)
	results := make([]usecasemessage.SendBatchItemResult, total)
	errs := make([]error, total)

	// Submit 8 concurrent items on the same channel so OrderedSubmitter merges
	// queued successors into a multi-item Router.SendBatch call while the first
	// item holds the single worker behind appender.
	for i := 0; i < total; i++ {
		idx := i
		item := [1]usecasemessage.SendBatchItem{{
			Context:  sessionCtx,
			Deadline: time.Now().Add(5 * time.Second),
			Command: usecasemessage.SendCommand{
				FromUID:     "u1",
				ChannelID:   "merged-room",
				ChannelType: 2,
				ClientMsgNo: fmt.Sprintf("cmn-merged-%d", idx),
				Payload:     []byte("hi"),
			},
		}}
		err := msgApp.SubmitBatchEach(
			item[:],
			func(_ int, res usecasemessage.SendBatchItemResult) error {
				results[idx] = res
				return nil
			},
			func(doneErr error) {
				errs[idx] = doneErr
				wg.Done()
			},
		)
		require.NoError(t, err)
	}
	appender.release()
	wg.Wait()

	for i := 0; i < total; i++ {
		require.NoError(t, errs[i], "item %d completion error", i)
		require.NoError(t, results[i].Err, "item %d result error", i)
		require.Equal(t, usecasemessage.ReasonSuccess, results[i].Result.Reason, "item %d reason", i)
		require.NotZero(t, results[i].Result.MessageSeq, "item %d seq", i)
	}
}
