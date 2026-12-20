package message

import (
	"context"
	"sync"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

type permMetaSubmitRecorder struct {
	mu       sync.Mutex
	received []SendBatchItem
}

func (r *permMetaSubmitRecorder) Submit(items []SendBatchItem, complete func([]SendBatchItemResult)) error {
	r.mu.Lock()
	r.received = append(r.received, items...)
	r.mu.Unlock()
	results := make([]SendBatchItemResult, len(items))
	for i := range results {
		results[i] = SendBatchItemResult{Result: SendResult{Reason: ReasonSuccess}}
	}
	complete(results)
	return nil
}

func (r *permMetaSubmitRecorder) SubmitOne(item SendBatchItem, complete func(SendBatchItemResult)) error {
	r.mu.Lock()
	r.received = append(r.received, item)
	r.mu.Unlock()
	complete(SendBatchItemResult{Result: SendResult{Reason: ReasonSuccess}})
	return nil
}

type permMetaSendHookFunc func(context.Context, SendCommand) (SendCommand, Reason, error)

func (f permMetaSendHookFunc) BeforeSend(ctx context.Context, cmd SendCommand) (SendCommand, Reason, error) {
	return f(ctx, cmd)
}

// TestPermissionBatchPopulatesAuthoritativeChannelMetadataOptContract verifies
// that fresh authoritative PermissionReadChannel facts propagate Large and
// SubscriberMutationVersion onto SendBatchItem.ChannelMetadata for mutable
// channels across single-item and multi-item paths while clearing them when a
// before-send hook mutates the target.
func TestPermissionBatchPopulatesAuthoritativeChannelMetadataOptContract(t *testing.T) {
	newStore := func() *recordingPermissionBatchStore {
		base := newFakePermissionStore()
		base.channels[permissionKey("g-hot", int64(channelTypeGroup))] = metadb.Channel{
			ChannelID: "g-hot", ChannelType: int64(channelTypeGroup), Large: 1, SubscriberMutationVersion: 42,
		}
		base.members[permissionKey("g-hot", int64(channelTypeGroup))] = map[string]bool{"u1": true}
		base.channels[permissionKey("g-other", int64(channelTypeGroup))] = metadb.Channel{
			ChannelID: "g-other", ChannelType: int64(channelTypeGroup), Large: 0, SubscriberMutationVersion: 77,
		}
		base.members[permissionKey("g-other", int64(channelTypeGroup))] = map[string]bool{"u1": true}
		return &recordingPermissionBatchStore{base: base}
	}

	t.Run("single_item_propagates_metadata", func(t *testing.T) {
		store := newStore()
		adm := &permMetaSubmitRecorder{}
		app := New(Options{
			PermissionStore:      store,
			PermissionBatchStore: store,
			BatchAdmission:       adm,
		})

		done := make(chan struct{}, 1)
		var gotRes SendBatchItemResult
		if err := app.SubmitBatchEach([]SendBatchItem{{
			Context: context.Background(),
			Command: SendCommand{FromUID: "u1", ChannelID: "g-hot", ChannelType: channelTypeGroup, ClientMsgNo: "g-1"},
		}}, func(_ int, res SendBatchItemResult) error {
			gotRes = res
			return nil
		}, func(error) { done <- struct{}{} }); err != nil {
			t.Fatalf("SubmitBatchEach: %v", err)
		}
		<-done
		if gotRes.Err != nil || gotRes.Result.Reason != ReasonSuccess {
			t.Fatalf("emit result = %+v, want success", gotRes)
		}

		adm.mu.Lock()
		defer adm.mu.Unlock()
		if len(adm.received) != 1 {
			t.Fatalf("received = %d, want 1", len(adm.received))
		}
		got := adm.received[0].ChannelMetadata
		if !got.Valid || got.ChannelID != (ChannelID{ID: "g-hot", Type: channelTypeGroup}) || !got.Large || got.SubscriberMutationVersion != 42 {
			t.Fatalf("ChannelMetadata = %+v, want valid Large=true Version=42 for g-hot", got)
		}
	})

	t.Run("multi_item_propagates_metadata", func(t *testing.T) {
		store := newStore()
		adm := &permMetaSubmitRecorder{}
		app := New(Options{
			PermissionStore:      store,
			PermissionBatchStore: store,
			BatchAdmission:       adm,
		})

		done := make(chan struct{}, 1)
		if err := app.SubmitBatchEach([]SendBatchItem{
			{Context: context.Background(), Command: SendCommand{FromUID: "u1", ChannelID: "g-hot", ChannelType: channelTypeGroup, ClientMsgNo: "g-m1"}},
			{Context: context.Background(), Command: SendCommand{FromUID: "u1", ChannelID: "g-other", ChannelType: channelTypeGroup, ClientMsgNo: "g-m2"}},
		}, func(_ int, res SendBatchItemResult) error {
			if res.Err != nil || res.Result.Reason != ReasonSuccess {
				t.Errorf("emit result = %+v, want success", res)
			}
			return nil
		}, func(error) { done <- struct{}{} }); err != nil {
			t.Fatalf("SubmitBatchEach: %v", err)
		}
		<-done

		adm.mu.Lock()
		defer adm.mu.Unlock()
		if len(adm.received) != 2 {
			t.Fatalf("received = %d, want 2", len(adm.received))
		}
		if !adm.received[0].ChannelMetadata.Valid || adm.received[0].ChannelMetadata.SubscriberMutationVersion != 42 || !adm.received[0].ChannelMetadata.Large {
			t.Fatalf("item[0] ChannelMetadata = %+v, want g-hot Large=true Version=42", adm.received[0].ChannelMetadata)
		}
		if !adm.received[1].ChannelMetadata.Valid || adm.received[1].ChannelMetadata.SubscriberMutationVersion != 77 || adm.received[1].ChannelMetadata.Large {
			t.Fatalf("item[1] ChannelMetadata = %+v, want g-other Large=false Version=77", adm.received[1].ChannelMetadata)
		}
	})

	t.Run("hook_target_mutation_clears_metadata", func(t *testing.T) {
		store := newStore()
		adm := &permMetaSubmitRecorder{}
		app := New(Options{
			PermissionStore:      store,
			PermissionBatchStore: store,
			BatchAdmission:       adm,
			SendHook: permMetaSendHookFunc(func(_ context.Context, cmd SendCommand) (SendCommand, Reason, error) {
				cmd.ChannelID = "g-other"
				return cmd, ReasonSuccess, nil
			}),
		})

		done := make(chan struct{}, 1)
		var gotRes SendBatchItemResult
		if err := app.SubmitBatchEach([]SendBatchItem{{
			Context: context.Background(),
			Command: SendCommand{FromUID: "u1", ChannelID: "g-hot", ChannelType: channelTypeGroup, ClientMsgNo: "g-hook"},
		}}, func(_ int, res SendBatchItemResult) error {
			gotRes = res
			return nil
		}, func(error) { done <- struct{}{} }); err != nil {
			t.Fatalf("SubmitBatchEach: %v", err)
		}
		<-done
		if gotRes.Err != nil || gotRes.Result.Reason != ReasonSuccess {
			t.Fatalf("hook emit result = %+v, want success", gotRes)
		}

		adm.mu.Lock()
		defer adm.mu.Unlock()
		if len(adm.received) != 1 {
			t.Fatalf("hook-mutated received = %d, want 1", len(adm.received))
		}
		if adm.received[0].ChannelMetadata.Valid {
			t.Fatalf("hook-mutated target retained stale ChannelMetadata: %+v", adm.received[0].ChannelMetadata)
		}
	})
}
