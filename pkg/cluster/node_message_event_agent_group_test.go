package cluster

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	metafsm "github.com/WuKongIM/WuKongIM/pkg/slot/fsm"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

func applyMessageEventCmdToTempDB(t *testing.T, cmd []byte) *metadb.DB {
	t.Helper()
	db, err := metadb.Open(t.TempDir())
	if err != nil {
		t.Fatalf("metadb.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sm, err := metafsm.NewStateMachineWithHashSlots(db, 1, []uint16{0})
	if err != nil {
		t.Fatalf("NewStateMachineWithHashSlots() error = %v", err)
	}
	if _, err := sm.Apply(context.Background(), multiraft.Command{
		SlotID:   1,
		HashSlot: 0,
		Index:    1,
		Term:     1,
		Data:     cmd,
	}); err != nil {
		t.Fatalf("sm.Apply() error = %v", err)
	}
	return db
}

func TestMessageEventFinishCoalescerPreservesPerRequestMutatedOnDuplicateEventID(t *testing.T) {
	proposer := &recordingNodeResultProposer{}
	node := newStartedSlotProxyPortNode(t, proposer)
	node.messageEventFinishCoalescer = newMessageEventFinishCoalescer(25 * time.Millisecond)

	channelID := keyForNodeHashSlot(t, 4, 0)
	finish := messageEventCacheContractAppend(channelID, "msg-dup-finish", "evt-finish-1", metadb.EventKeyFinish, metadb.EventTypeStreamFinish, []byte(`{"snapshot":{"kind":"text","text":"ok"},"wake_uids":["agent_b"]}`))

	firstRes := messageEventClosedResult(finish, metadb.EventKeyFinish, 10, finish.Payload)
	firstRes.Mutated = true
	secondRes := messageEventClosedResult(finish, metadb.EventKeyFinish, 10, finish.Payload)
	secondRes.Mutated = false
	proposer.result = metafsm.EncodeAppendMessageEventResults([]metadb.MessageEventAppendResult{firstRes, secondRes})

	var (
		wg      sync.WaitGroup
		results [2]metadb.MessageEventAppendResult
		errs    [2]error
	)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = node.AppendMessageEvent(context.Background(), finish)
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d AppendMessageEvent() error = %v", i, err)
		}
	}
	if proposer.resultCalls != 1 {
		t.Fatalf("proposals = %d, want 1 coalesced batch", proposer.resultCalls)
	}
	mutatedCount := 0
	for _, res := range results {
		if res.Mutated {
			mutatedCount++
		}
	}
	if mutatedCount != 1 {
		t.Fatalf("mutated caller count = %d (results=%+v), want exactly 1", mutatedCount, results)
	}
}

func TestNodeMessageEventFinishMergesMainSnapshotIntoFinishPayload(t *testing.T) {
	proposer := &recordingNodeResultProposer{}
	node := newStartedSlotProxyPortNode(t, proposer)
	node.messageEventFinishCoalescer = nil

	channelID := keyForNodeHashSlot(t, 4, 0)
	delta := messageEventCacheContractAppend(channelID, "msg-merge", "delta-1", metadb.EventKeyDefault, metadb.EventTypeStreamDelta, []byte(`{"kind":"text","delta":"final answer"}`))
	if _, err := node.AppendMessageEvent(context.Background(), delta); err != nil {
		t.Fatalf("AppendMessageEvent(delta) error = %v", err)
	}

	finish := messageEventCacheContractAppend(channelID, "msg-merge", "finish-1", metadb.EventKeyFinish, metadb.EventTypeStreamFinish, []byte(`{"end_reason":1,"wake_uids":["agent_b"]}`))
	proposer.result = metafsm.EncodeAppendMessageEventResults([]metadb.MessageEventAppendResult{
		messageEventClosedResult(finish, metadb.EventKeyDefault, 10, []byte(`{"kind":"text","text":"final answer"}`)),
		messageEventClosedResult(finish, metadb.EventKeyFinish, 11, nil),
	})

	if _, err := node.AppendMessageEvent(context.Background(), finish); err != nil {
		t.Fatalf("AppendMessageEvent(finish) error = %v", err)
	}
	db := applyMessageEventCmdToTempDB(t, proposer.last.Command)
	state, err := db.ForHashSlot(0).GetMessageEventState(context.Background(), channelID, 2, "msg-merge", metadb.EventKeyFinish)
	if err != nil {
		t.Fatalf("GetMessageEventState(__finish__) err=%v", err)
	}
	finishPayload := map[string]any{}
	if err := json.Unmarshal(state.SnapshotPayload, &finishPayload); err != nil {
		t.Fatalf("unmarshal finish payload %q: %v", state.SnapshotPayload, err)
	}
	snap, ok := finishPayload["snapshot"].(map[string]any)
	if !ok || snap["text"] != "final answer" {
		t.Fatalf("finish payload snapshot = %#v, want text=final answer", finishPayload["snapshot"])
	}
	if _, ok := finishPayload["wake_uids"]; !ok {
		t.Fatalf("finish payload lost wake_uids: %#v", finishPayload)
	}
}

func TestNodeMessageEventFinishAllowsSnapshotlessFinishAfterTerminalLane(t *testing.T) {
	proposer := &recordingNodeResultProposer{}
	node := newStartedSlotProxyPortNode(t, proposer)
	node.messageEventFinishCoalescer = nil

	channelID := keyForNodeHashSlot(t, 4, 0)
	delta := messageEventCacheContractAppend(channelID, "msg-cancel", "delta-1", metadb.EventKeyDefault, metadb.EventTypeStreamDelta, []byte(`{"kind":"text","delta":"partial"}`))
	if _, err := node.AppendMessageEvent(context.Background(), delta); err != nil {
		t.Fatalf("AppendMessageEvent(delta) error = %v", err)
	}

	cancelEvt := messageEventCacheContractAppend(channelID, "msg-cancel", "cancel-1", metadb.EventKeyDefault, metadb.EventTypeStreamCancel, []byte(`{}`))
	cancelRes := messageEventClosedResultForExactEvent(cancelEvt, 5)
	cancelRes.Status = metadb.EventStatusCancelled
	cancelRes.State.Status = metadb.EventStatusCancelled
	cancelRes.State.SnapshotPayload = []byte(`{"kind":"text","text":"partial"}`)
	proposer.result = metafsm.EncodeAppendMessageEventResult(cancelRes)
	if _, err := node.AppendMessageEvent(context.Background(), cancelEvt); err != nil {
		t.Fatalf("AppendMessageEvent(cancel) error = %v", err)
	}

	finish := messageEventCacheContractAppend(channelID, "msg-cancel", "finish-1", metadb.EventKeyFinish, metadb.EventTypeStreamFinish, []byte(`{}`))
	finishRes := messageEventClosedResult(finish, metadb.EventKeyFinish, 6, []byte(`{"snapshot":{"kind":"text","text":"partial"}}`))
	finishRes.Mutated = true
	proposer.result = metafsm.EncodeAppendMessageEventResult(finishRes)

	got, err := node.AppendMessageEvent(context.Background(), finish)
	if err != nil {
		t.Fatalf("AppendMessageEvent(finish after cancel) error = %v", err)
	}
	if !got.Mutated || got.MsgEventSeq != 6 {
		t.Fatalf("finish result = %+v, want Mutated=true seq=6", got)
	}
	db := applyMessageEventCmdToTempDB(t, proposer.last.Command)
	state, err := db.ForHashSlot(0).GetMessageEventState(context.Background(), channelID, 2, "msg-cancel", metadb.EventKeyFinish)
	if err != nil {
		t.Fatalf("GetMessageEventState(__finish__) err=%v", err)
	}
	finishPayload := map[string]any{}
	if err := json.Unmarshal(state.SnapshotPayload, &finishPayload); err != nil {
		t.Fatalf("unmarshal finish payload %q: %v", state.SnapshotPayload, err)
	}
	snap, ok := finishPayload["snapshot"].(map[string]any)
	if !ok || snap["text"] != "partial" {
		t.Fatalf("finish payload snapshot = %#v, want text=partial", finishPayload["snapshot"])
	}
}

func TestNodeMessageEventFinishAllowsSnapshotlessFinishAfterPersistedMetaDBTerminalLane(t *testing.T) {
	proposer := &recordingNodeResultProposer{}
	node := newStartedSlotProxyPortNode(t, proposer)
	node.messageEventFinishCoalescer = nil

	db, err := metadb.Open(t.TempDir())
	if err != nil {
		t.Fatalf("metadb.Open() error = %v", err)
	}
	defer db.Close()
	node.defaultSlotMetaDB = db

	channelID := keyForNodeHashSlot(t, 4, 0)
	errEvt := messageEventCacheContractAppend(channelID, "msg-persisted-err", "err-1", metadb.EventKeyDefault, metadb.EventTypeStreamError, []byte(`{"error":"boom","snapshot":{"kind":"text","text":"before-err"}}`))
	if _, err := db.ForHashSlot(0).AppendMessageEvent(context.Background(), errEvt); err != nil {
		t.Fatalf("seed persisted error lane: %v", err)
	}

	finish := messageEventCacheContractAppend(channelID, "msg-persisted-err", "finish-1", metadb.EventKeyFinish, metadb.EventTypeStreamFinish, []byte(`{}`))
	finishRes := messageEventClosedResult(finish, metadb.EventKeyFinish, 2, []byte(`{"snapshot":{"kind":"text","text":"before-err"}}`))
	finishRes.Mutated = true
	proposer.result = metafsm.EncodeAppendMessageEventResult(finishRes)

	got, err := node.AppendMessageEvent(context.Background(), finish)
	if err != nil {
		t.Fatalf("AppendMessageEvent(finish after persisted error) error = %v", err)
	}
	if !got.Mutated {
		t.Fatalf("got.Mutated = false, want true")
	}
	verifyDB := applyMessageEventCmdToTempDB(t, proposer.last.Command)
	state, err := verifyDB.ForHashSlot(0).GetMessageEventState(context.Background(), channelID, 2, "msg-persisted-err", metadb.EventKeyFinish)
	if err != nil {
		t.Fatalf("GetMessageEventState(__finish__) err=%v", err)
	}
	finishPayload := map[string]any{}
	if err := json.Unmarshal(state.SnapshotPayload, &finishPayload); err != nil {
		t.Fatalf("unmarshal finish payload %q: %v", state.SnapshotPayload, err)
	}
	snap, ok := finishPayload["snapshot"].(map[string]any)
	if !ok || snap["text"] != "before-err" {
		t.Fatalf("finish payload snapshot = %#v, want text=before-err", finishPayload["snapshot"])
	}
}
