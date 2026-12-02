package message

import (
	"context"
	"encoding/base64"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/stretchr/testify/require"
)

type stubPersonDirectory struct {
	calls atomic.Int64
}

func (s *stubPersonDirectory) AdmitPersonChannelDirectory(context.Context, string, int64) error {
	s.calls.Add(1)
	return nil
}

type stubThreadSummaryStore struct {
	mu          sync.Mutex
	calledIDs   [][]ChannelID
	calledUIDs  []string
	includeLast []bool
	records     map[string]ThreadSummaryRecord
	err         error
}

func (s *stubThreadSummaryStore) ReadThreadSummaries(_ context.Context, ids []ChannelID, uid string, includeLast bool) ([]ThreadSummaryRecord, error) {
	s.mu.Lock()
	s.calledIDs = append(s.calledIDs, append([]ChannelID(nil), ids...))
	s.calledUIDs = append(s.calledUIDs, uid)
	s.includeLast = append(s.includeLast, includeLast)
	s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	out := make([]ThreadSummaryRecord, len(ids))
	for i, id := range ids {
		if rec, ok := s.records[id.ID]; ok {
			out[i] = rec
		}
	}
	return out, nil
}

type stubSyncChannelState struct {
	channels map[string]metadb.Channel
	errs     map[string]error
	seen     []string
}

func (s *stubSyncChannelState) GetChannelForMessagePull(_ context.Context, channelID string, channelType int64) (metadb.Channel, error) {
	key := permissionKey(channelID, channelType)
	s.seen = append(s.seen, key)
	if err, ok := s.errs[key]; ok {
		return metadb.Channel{}, err
	}
	ch, ok := s.channels[key]
	if !ok {
		return metadb.Channel{}, metadb.ErrNotFound
	}
	return ch, nil
}

type stubUpdateHintSender struct {
	uids  [][]string
	hints []MessageUpdateHint
}

func (s *stubUpdateHintSender) SendMessageUpdateHint(_ context.Context, uids []string, hint MessageUpdateHint) error {
	s.uids = append(s.uids, append([]string(nil), uids...))
	s.hints = append(s.hints, hint)
	return nil
}

type stubUpdateSubscribers struct {
	pages map[string][]string
	seen  []string
}

func (s *stubUpdateSubscribers) ListChannelSubscribersAuthoritative(_ context.Context, channelID string, channelType int64, after string, limit int) ([]string, string, bool, error) {
	key := permissionKey(channelID, channelType)
	s.seen = append(s.seen, key)
	return append([]string(nil), s.pages[key]...), "", true, nil
}

type stubBatchAdmission struct {
	mu    sync.Mutex
	items [][]SendBatchItem
}

func (s *stubBatchAdmission) Submit(items []SendBatchItem, complete func([]SendBatchItemResult)) error {
	s.mu.Lock()
	s.items = append(s.items, append([]SendBatchItem(nil), items...))
	s.mu.Unlock()
	res := make([]SendBatchItemResult, len(items))
	for i := range items {
		res[i] = SendBatchItemResult{Result: SendResult{MessageID: uint64(500 + i), MessageSeq: uint64(i + 1), Reason: ReasonSuccess}}
	}
	complete(res)
	return nil
}

func mustGroupThreadID(t *testing.T, groupID string, rootMsgID uint64) string {
	t.Helper()
	id, err := runtimechannelid.EncodeThreadChannel(runtimechannelid.ThreadChannel{
		ParentChannelID: groupID, ParentChannelType: channelTypeGroup, RootMessageID: rootMsgID,
	})
	require.NoError(t, err)
	return id
}

func mustPersonThreadID(t *testing.T, parent string, rootMsgID uint64) string {
	t.Helper()
	id, err := runtimechannelid.EncodeThreadChannel(runtimechannelid.ThreadChannel{
		ParentChannelID: parent, ParentChannelType: channelTypePerson, RootMessageID: rootMsgID,
	})
	require.NoError(t, err)
	return id
}

func TestGatewaySendOrderKeyPersonThread(t *testing.T) {
	a := New(Options{})
	canonicalDM, err := runtimechannelid.NormalizePersonChannel("alice", "bob")
	require.NoError(t, err)
	t1 := mustPersonThreadID(t, "bob", 101)
	t2 := mustPersonThreadID(t, canonicalDM, 101)
	k1 := a.GatewaySendOrderKey("alice", t1, channelTypeThread)
	k2 := a.GatewaySendOrderKey("alice", t2, channelTypeThread)
	require.NotEmpty(t, k1.ID)
	require.Equal(t, k1, k2)
	require.Equal(t, channelTypeThread, k1.Type)
	require.Equal(t, ChannelID{}, a.GatewaySendOrderKey("charlie", t2, channelTypeThread))
}

func TestThreadSendPermissionsRootValidationAndCacheAcrossAllSendPaths(t *testing.T) {
	ctx := context.Background()
	canonicalDM, err := runtimechannelid.NormalizePersonChannel("alice", "bob")
	require.NoError(t, err)
	groupThread := mustGroupThreadID(t, "g1", 1001)
	missingRootThread := mustGroupThreadID(t, "g1", 9999)
	syncOnceRootThread := mustGroupThreadID(t, "g1", 1002)
	dmThreadInputBob := mustPersonThreadID(t, "bob", 2001)
	dmThreadCanonical := mustPersonThreadID(t, canonicalDM, 2001)

	nowVal := time.Unix(1000, 0)
	var epoch atomic.Uint64
	epoch.Store(1)

	perms := &fakePermissionStore{
		channels: map[string]metadb.Channel{
			permissionKey("g1", int64(channelTypeGroup)): {ChannelID: "g1", ChannelType: int64(channelTypeGroup)},
			permissionKey(canonicalDM, int64(channelTypePerson)): {
				ChannelID: canonicalDM, ChannelType: int64(channelTypePerson),
			},
		},
		members: map[string]map[string]bool{
			permissionKey("g1", int64(channelTypeGroup)): {"alice": true},
		},
	}
	batchPerms := &recordingPermissionBatchStore{base: perms}
	dir := &stubPersonDirectory{}
	submitter := &recordingSubmitter{
		sendResult: SendResult{MessageID: 8001, MessageSeq: 1, Reason: ReasonSuccess},
		batchResults: []SendBatchItemResult{
			{Result: SendResult{MessageID: 8002, MessageSeq: 1, Reason: ReasonSuccess}},
			{Result: SendResult{MessageID: 8003, MessageSeq: 2, Reason: ReasonSuccess}},
		},
	}
	var lookupCalls atomic.Int64
	var lookupErr atomic.Pointer[error]
	roots := map[string]SyncedMessage{
		"g1|1001": {ChannelID: "g1", ChannelType: channelTypeGroup, MessageID: 1001, MessageSeq: 5},
		"g1|1002": {ChannelID: "g1", ChannelType: channelTypeGroup, MessageID: 1002, MessageSeq: 6, Flags: MessageFlags{SyncOnce: true}},
		canonicalDM + "|2001": {
			ChannelID: canonicalDM, ChannelType: channelTypePerson, MessageID: 2001, MessageSeq: 1,
		},
	}
	lookup := scanFunction(func(_ context.Context, qs []MessageScanQuery) ([]MessageScanResult, error) {
		lookupCalls.Add(1)
		if p := lookupErr.Load(); p != nil && *p != nil {
			return nil, *p
		}
		res := make([]MessageScanResult, len(qs))
		for i, q := range qs {
			key := q.ChannelID.ID + "|" + func() string {
				if q.MessageID == 1001 {
					return "1001"
				}
				if q.MessageID == 1002 {
					return "1002"
				}
				if q.MessageID == 2001 {
					return "2001"
				}
				return "missing"
			}()
			if msg, ok := roots[key]; ok {
				res[i] = MessageScanResult{Messages: []SyncedMessage{msg}}
			}
		}
		return res, nil
	})

	app := New(Options{
		PermissionStore:      batchPerms,
		PermissionBatchStore: batchPerms,
		PersonDirectory:      dir,
		Submitter:            submitter,
		BatchAdmission:       &stubBatchAdmission{},
		LookupReader:         lookup,
		ContentEpoch:         func(context.Context) (uint64, error) { return epoch.Load(), nil },
		Now:                  func() time.Time { return nowVal },
	})

	// 1. Reject SyncOnce, RequestScoped, CMD suffix, non-participant.
	_, err = app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, SyncOnce: true, Payload: []byte("x")})
	require.ErrorIs(t, err, ErrInvalidCommand)
	_, err = app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, RequestScoped: true, Payload: []byte("x")})
	require.ErrorIs(t, err, ErrInvalidCommand)
	_, err = app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: app.commandChannels.ToCommandChannel(groupThread), ChannelType: channelTypeThread, Payload: []byte("x")})
	require.ErrorIs(t, err, ErrInvalidCommand)
	_, err = app.Send(ctx, SendCommand{FromUID: "charlie", ChannelID: dmThreadCanonical, ChannelType: channelTypeThread, NormalizePersonChannel: true, Payload: []byte("x")})
	require.ErrorIs(t, err, runtimechannelid.ErrInvalidPersonChannel)

	// 2. Non-member blocked by parent permission.
	res, err := app.Send(ctx, SendCommand{FromUID: "bob", ChannelID: groupThread, ChannelType: channelTypeThread, Payload: []byte("hi")})
	require.NoError(t, err)
	require.Equal(t, ReasonSubscriberNotExist, res.Reason)

	// 3. Valid NoPersist on group thread is allowed and does not touch person directory.
	res, err = app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, NoPersist: true, Payload: []byte("typing")})
	require.NoError(t, err)
	require.Equal(t, ReasonSuccess, res.Reason)
	require.Zero(t, dir.calls.Load())

	// 4. Missing root & SyncOnce root return deterministic ReasonChannelNotExist, err=nil.
	res, err = app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: missingRootThread, ChannelType: channelTypeThread, Payload: []byte("hi")})
	require.NoError(t, err)
	require.Equal(t, ReasonChannelNotExist, res.Reason)
	res, err = app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: syncOnceRootThread, ChannelType: channelTypeThread, Payload: []byte("hi")})
	require.NoError(t, err)
	require.Equal(t, ReasonChannelNotExist, res.Reason)

	// 5. Cache hit within 30s & same contentEpoch avoids extra lookup; TTL >30s or epoch change invalidates.
	beforeCalls := lookupCalls.Load()
	res, err = app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, Payload: []byte("cached-1")})
	require.NoError(t, err)
	require.Equal(t, ReasonSuccess, res.Reason)
	require.Equal(t, beforeCalls, lookupCalls.Load())

	nowVal = nowVal.Add(31 * time.Second)
	res, err = app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, Payload: []byte("expired")})
	require.NoError(t, err)
	require.Equal(t, ReasonSuccess, res.Reason)
	require.Equal(t, beforeCalls+1, lookupCalls.Load())

	epoch.Store(2)
	res, err = app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, Payload: []byte("new-epoch")})
	require.NoError(t, err)
	require.Equal(t, ReasonSuccess, res.Reason)
	require.Equal(t, beforeCalls+2, lookupCalls.Load())

	// 6. Temporary parent authority error propagates as retryable error, not ReasonChannelNotExist.
	dmMissingCacheThread := mustPersonThreadID(t, "bob", 2002)
	routeErr := ErrRouteNotReady
	lookupErr.Store(&routeErr)
	_, err = app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: dmMissingCacheThread, ChannelType: channelTypeThread, NormalizePersonChannel: true, Payload: []byte("retry")})
	require.ErrorIs(t, err, ErrRouteNotReady)
	lookupErr.Store(nil)

	// 7. Single fast path sendBatchEachOne normalizes DM parent and checks root.
	submitter.batchResults = []SendBatchItemResult{{Result: SendResult{MessageID: 8002, MessageSeq: 1, Reason: ReasonSuccess}}}
	var oneRes SendBatchItemResult
	require.NoError(t, app.SendBatchEach([]SendBatchItem{{
		Command: SendCommand{FromUID: "alice", ChannelID: dmThreadInputBob, ChannelType: channelTypeThread, NormalizePersonChannel: true, Payload: []byte("dm-reply")},
	}}, func(i int, r SendBatchItemResult) error {
		oneRes = r
		return nil
	}))
	require.NoError(t, oneRes.Err)
	require.Equal(t, ReasonSuccess, oneRes.Result.Reason)
	require.Zero(t, dir.calls.Load())

	// 8. Multi-item SendBatchEach & SubmitBatchEach isolate bad roots without blocking unrelated items, and dedup root reads.
	callsBeforeBatch := lookupCalls.Load()
	batchItems := []SendBatchItem{
		{Command: SendCommand{FromUID: "alice", ChannelID: "g1", ChannelType: channelTypeGroup, Payload: []byte("normal-group")}},
		{Command: SendCommand{FromUID: "alice", ChannelID: missingRootThread, ChannelType: channelTypeThread, Payload: []byte("bad-root")}},
		{Command: SendCommand{FromUID: "alice", ChannelID: dmThreadInputBob, ChannelType: channelTypeThread, NormalizePersonChannel: true, Payload: []byte("good-dm-thread")}},
	}
	batchOut := make([]SendBatchItemResult, len(batchItems))
	doneCh := make(chan error, 1)
	require.NoError(t, app.SubmitBatchEach(batchItems, func(i int, r SendBatchItemResult) error {
		batchOut[i] = r
		return nil
	}, func(err error) {
		doneCh <- err
	}))
	require.NoError(t, <-doneCh)
	require.NoError(t, batchOut[0].Err)
	require.Equal(t, ReasonSuccess, batchOut[0].Result.Reason)
	require.NoError(t, batchOut[1].Err)
	require.Equal(t, ReasonChannelNotExist, batchOut[1].Result.Reason)
	require.NoError(t, batchOut[2].Err)
	require.Equal(t, ReasonSuccess, batchOut[2].Result.Reason)
	// missingRootThread was looked up once; dmThreadInputBob was cached from step 7.
	require.Equal(t, callsBeforeBatch+1, lookupCalls.Load())

	// Check SendBatch (multi-item sync) also enforces root validation.
	submitter.batchResults = []SendBatchItemResult{
		{Result: SendResult{MessageID: 9001, MessageSeq: 1, Reason: ReasonSuccess}},
	}
	syncBatchOut := app.SendBatch(batchItems[:2])
	require.Equal(t, ReasonSuccess, syncBatchOut[0].Result.Reason)
	require.Equal(t, ReasonChannelNotExist, syncBatchOut[1].Result.Reason)

	// Disbanded parent blocks send.
	perms.channels[permissionKey("g1", int64(channelTypeGroup))] = metadb.Channel{ChannelID: "g1", ChannelType: int64(channelTypeGroup), Disband: 1}
	res, err = app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, Payload: []byte("disbanded")})
	require.NoError(t, err)
	require.Equal(t, ReasonDisband, res.Reason)
}

type spyMembershipStore struct {
	*recordingSyncMembershipStore
	lastChannelID   string
	lastChannelType int64
}

func (s *spyMembershipStore) GetUserChannelMembership(ctx context.Context, uid, channelID string, channelType int64) (metadb.UserChannelMembership, bool, error) {
	s.lastChannelID = channelID
	s.lastChannelType = channelType
	return s.recordingSyncMembershipStore.GetUserChannelMembership(ctx, uid, channelID, channelType)
}

func TestThreadSyncLookupBatchAndVisibilityFloor(t *testing.T) {
	ctx := context.Background()
	groupThreadID := mustGroupThreadID(t, "g1", 1001)

	reader := &recordingChannelMessageReader{
		page: ChannelMessagePage{Messages: []SyncedMessage{{ChannelID: groupThreadID, ChannelType: channelTypeThread, MessageID: 501, MessageSeq: 1, Payload: []byte("r1")}}},
		batchResults: []ChannelMessageReadResult{
			{Page: ChannelMessagePage{Messages: []SyncedMessage{{ChannelID: "g1", ChannelType: channelTypeGroup, MessageID: 1001, MessageSeq: 5}}}},
			{Page: ChannelMessagePage{Messages: []SyncedMessage{{ChannelID: groupThreadID, ChannelType: channelTypeThread, MessageID: 501, MessageSeq: 1}}}},
		},
	}
	memberships := &spyMembershipStore{
		recordingSyncMembershipStore: &recordingSyncMembershipStore{
			ok:  true,
			row: metadb.UserChannelMembership{JoinSeq: 4, DeletedToSeq: 0},
		},
	}
	state := &stubSyncChannelState{
		channels: map[string]metadb.Channel{
			permissionKey("g1", int64(channelTypeGroup)): {ChannelID: "g1", ChannelType: int64(channelTypeGroup)},
		},
	}
	lookup := scanFunction(func(_ context.Context, qs []MessageScanQuery) ([]MessageScanResult, error) {
		out := make([]MessageScanResult, len(qs))
		for i, q := range qs {
			if q.ChannelID.Type == channelTypeGroup && q.MessageID == 1001 {
				out[i] = MessageScanResult{Messages: []SyncedMessage{{ChannelID: "g1", ChannelType: channelTypeGroup, MessageID: 1001, MessageSeq: 5}}}
			} else if q.ChannelID.Type == channelTypeThread && q.MessageID == 501 {
				out[i] = MessageScanResult{Messages: []SyncedMessage{{ChannelID: groupThreadID, ChannelType: channelTypeThread, MessageID: 501, MessageSeq: 1}}}
			}
		}
		return out, nil
	})
	app := New(Options{
		Reader:       reader,
		LookupReader: lookup,
		Memberships:  memberships,
		ChannelState: state,
	})

	// 1. Visible root (rootSeq=5 > floor=3): scans Thread with MinSeq=1 (NOT parent JoinSeq=4!).
	syncRes, err := app.SyncChannelMessages(ctx, SyncChannelMessagesQuery{LoginUID: "alice", ChannelID: groupThreadID, ChannelType: channelTypeThread, Limit: 20})
	require.NoError(t, err)
	require.Len(t, syncRes.Messages, 1)
	require.Len(t, reader.queries, 1)
	require.Equal(t, ChannelID{ID: groupThreadID, Type: channelTypeThread}, reader.queries[0].ChannelID)
	require.Equal(t, uint64(1), reader.queries[0].MinSeq)
	require.Equal(t, "g1", memberships.lastChannelID)
	require.Equal(t, int64(channelTypeGroup), memberships.lastChannelType)

	// 2. SyncChannelMessagesBatch (group + thread) checks parent and scans thread with MinSeq=1.
	batchRes, err := app.SyncChannelMessagesBatch(ctx, SyncChannelMessagesBatchQuery{
		LoginUID: "alice",
		Items: []SyncChannelMessagesQuery{
			{ChannelID: "g1", ChannelType: channelTypeGroup, Limit: 10},
			{ChannelID: groupThreadID, ChannelType: channelTypeThread, Limit: 10},
		},
	})
	require.NoError(t, err)
	require.Len(t, batchRes.Items, 2)
	require.Equal(t, uint64(4), reader.batchQueries[0].MinSeq)
	require.Equal(t, uint64(1), reader.batchQueries[1].MinSeq)

	// 3. LookupMessages obeys visibility floor and uses MinSeq=1 on Thread.
	lookupRes, err := app.LookupMessages(ctx, LookupMessagesQuery{LoginUID: "alice", ChannelID: groupThreadID, ChannelType: channelTypeThread, MessageIDs: []uint64{501}})
	require.NoError(t, err)
	require.Len(t, lookupRes.Messages, 1)

	// 4. Hidden by cleared history (DeletedToSeq=5 >= rootSeq=5): returns empty without hitting Thread reader.
	memberships.row.DeletedToSeq = 5
	reader.queries = nil
	hiddenRes, err := app.SyncChannelMessages(ctx, SyncChannelMessagesQuery{LoginUID: "alice", ChannelID: groupThreadID, ChannelType: channelTypeThread, Limit: 20})
	require.NoError(t, err)
	require.Empty(t, hiddenRes.Messages)
	require.Empty(t, reader.queries)

	// 5. Disbanded parent rejects Sync.
	memberships.row.DeletedToSeq = 0
	state.channels[permissionKey("g1", int64(channelTypeGroup))] = metadb.Channel{ChannelID: "g1", ChannelType: int64(channelTypeGroup), Disband: 1}
	_, err = app.SyncChannelMessages(ctx, SyncChannelMessagesQuery{LoginUID: "alice", ChannelID: groupThreadID, ChannelType: channelTypeThread, Limit: 20})
	require.ErrorIs(t, err, ErrSyncChannelDisbanded)
}

func TestThreadUpdateMessageUpdatesAndDispatch(t *testing.T) {
	ctx := context.Background()
	canonicalDM, err := runtimechannelid.NormalizePersonChannel("alice", "bob")
	require.NoError(t, err)
	dmThreadBob := mustPersonThreadID(t, "bob", 2001)
	dmThreadCanonical := mustPersonThreadID(t, canonicalDM, 2001)
	groupThreadID := mustGroupThreadID(t, "g1", 1001)

	store := &updateStoreStub{
		head:    metadb.MessageUpdateHead{Generation: "gen1", ReplicaSet: "1", UpdateSeq: 1},
		runtime: metadb.ChannelRuntimeMeta{ChannelEpoch: 1, RouteGeneration: 1},
		rows: []metadb.MessageUpdate{{
			ChannelID: dmThreadCanonical, ChannelType: int64(channelTypeThread),
			MessageID: 7001, MessageSeq: 1, Version: 1, UpdateSeq: 1, Pending: 1, Payload: []byte("edited-dm"), UpdatedAtMS: 99,
		}},
	}
	memberships := &recordingSyncMembershipStore{
		ok:  true,
		row: metadb.UserChannelMembership{SourceVersion: 1, JoinSeq: 5, DeletedToSeq: 0},
	}
	state := &stubSyncChannelState{
		channels: map[string]metadb.Channel{
			permissionKey(canonicalDM, int64(channelTypePerson)): {ChannelID: canonicalDM, ChannelType: int64(channelTypePerson)},
			permissionKey("g1", int64(channelTypeGroup)):         {ChannelID: "g1", ChannelType: int64(channelTypeGroup)},
		},
	}
	hints := &stubUpdateHintSender{}
	subs := &stubUpdateSubscribers{
		pages: map[string][]string{
			permissionKey("g1", int64(channelTypeGroup)): {"alice", "charlie"},
		},
	}
	var lookupReads []MessageScanQuery
	lookup := scanFunction(func(_ context.Context, qs []MessageScanQuery) ([]MessageScanResult, error) {
		lookupReads = append(lookupReads, qs...)
		out := make([]MessageScanResult, len(qs))
		for i, q := range qs {
			switch {
			case q.ChannelID.Type == channelTypePerson && q.MessageID == 2001:
				out[i] = MessageScanResult{Messages: []SyncedMessage{{ChannelID: canonicalDM, ChannelType: channelTypePerson, MessageID: 2001, MessageSeq: 3}}}
			case q.ChannelID.Type == channelTypeThread && q.MessageID == 7001:
				out[i] = MessageScanResult{Messages: []SyncedMessage{{ChannelID: dmThreadCanonical, ChannelType: channelTypeThread, MessageID: 7001, MessageSeq: 1, Payload: []byte("orig")}}}
			}
		}
		return out, nil
	})

	app := New(Options{
		Reader:            &recordingChannelMessageReader{},
		Updates:           store,
		LookupReader:      lookup,
		Memberships:       memberships,
		ChannelState:      state,
		UpdateHints:       hints,
		UpdateSubscribers: subs,
	})

	// 1. UpdateMessage normalizes DM thread and validates parent isn't disbanded.
	updRes, err := app.UpdateMessage(ctx, UpdateMessageCommand{
		LoginUID: "alice", ChannelID: dmThreadBob, ChannelType: channelTypeThread,
		MessageID: 7001, RequestID: "r1", Payload: []byte("edited-dm"),
	})
	require.NoError(t, err)
	require.Equal(t, uint64(1), updRes.Version)

	state.channels[permissionKey(canonicalDM, int64(channelTypePerson))] = metadb.Channel{ChannelID: canonicalDM, ChannelType: int64(channelTypePerson), Disband: 1}
	_, err = app.UpdateMessage(ctx, UpdateMessageCommand{
		LoginUID: "alice", ChannelID: dmThreadBob, ChannelType: channelTypeThread,
		MessageID: 7001, RequestID: "r2", Payload: []byte("edited-2"),
	})
	require.ErrorIs(t, err, ErrSyncChannelDisbanded)
	state.channels[permissionKey(canonicalDM, int64(channelTypePerson))] = metadb.Channel{ChannelID: canonicalDM, ChannelType: int64(channelTypePerson)}

	// 2. MessageUpdates checks parent visibility/membership but scans Thread with MinSeq=1 even when parent JoinSeq=5.
	memberships.row.JoinSeq = 3 // rootSeq=3 > JoinSeq-1=2 -> visible!
	initUpdates, err := app.MessageUpdates(ctx, MessageUpdatesQuery{
		LoginUID: "alice", ChannelID: dmThreadBob, ChannelType: channelTypeThread,
	})
	require.NoError(t, err)
	require.True(t, initUpdates.ResetRequired)

	// Rewind After=0 in cursor by forcing updateHead seq after bootstrap.
	dec, err := decodeUpdateCursor(initUpdates.NextUpdateCursor)
	require.NoError(t, err)
	dec.After = 0
	lookupReads = nil
	polled, err := app.MessageUpdates(ctx, MessageUpdatesQuery{
		LoginUID: "alice", ChannelID: dmThreadBob, ChannelType: channelTypeThread,
		UpdateCursor: encodeUpdateCursor(dec),
	})
	require.NoError(t, err)
	require.False(t, polled.ResetRequired)
	require.Len(t, polled.Updates, 1)
	require.Equal(t, []byte("edited-dm"), polled.Updates[0].Payload)
	require.Equal(t, uint64(1), lookupReads[len(lookupReads)-1].MinSeq)

	// Parent history clear triggers reset_required: true.
	memberships.row.DeletedToSeq = 3
	resetAfterClear, err := app.MessageUpdates(ctx, MessageUpdatesQuery{
		LoginUID: "alice", ChannelID: dmThreadBob, ChannelType: channelTypeThread,
		UpdateCursor: polled.NextUpdateCursor,
	})
	require.NoError(t, err)
	require.True(t, resetAfterClear.ResetRequired)

	// 3. DispatchMessageUpdate unwraps DM and Group parents.
	more, err := app.DispatchMessageUpdate(ctx, metadb.MessageUpdate{
		ChannelID: dmThreadCanonical, ChannelType: int64(channelTypeThread), MessageID: 7001, MessageSeq: 1, Version: 1, Pending: 1,
	})
	require.NoError(t, err)
	require.False(t, more)
	require.ElementsMatch(t, []string{"alice", "bob"}, hints.uids[0])
	require.Equal(t, dmThreadCanonical, hints.hints[0].ChannelID)
	require.Equal(t, channelTypeThread, hints.hints[0].ChannelType)

	store.rows[0].ChannelID = groupThreadID
	more, err = app.DispatchMessageUpdate(ctx, metadb.MessageUpdate{
		ChannelID: groupThreadID, ChannelType: int64(channelTypeThread), MessageID: 7001, MessageSeq: 1, Version: 1, Pending: 1,
	})
	require.NoError(t, err)
	require.False(t, more)
	require.ElementsMatch(t, []string{"alice", "charlie"}, hints.uids[1])
	require.Contains(t, subs.seen, permissionKey("g1", int64(channelTypeGroup)))

	// 4. Empty/unedited thread on MessageUpdates returns clean baseline cursor (Generation=="").
	emptyStore := &commitResultStore{status: string(ErrUpdateMissing)}
	emptyApp := New(Options{
		Reader:       &recordingChannelMessageReader{},
		Updates:      emptyStore,
		LookupReader: lookup,
		Memberships:  memberships,
		ChannelState: state,
	})
	memberships.row.DeletedToSeq = 0
	emptyUpdates, err := emptyApp.MessageUpdates(ctx, MessageUpdatesQuery{
		LoginUID: "alice", ChannelID: dmThreadBob, ChannelType: channelTypeThread,
	})
	require.NoError(t, err)
	require.True(t, emptyUpdates.ResetRequired)
	emptyPolled, err := emptyApp.MessageUpdates(ctx, MessageUpdatesQuery{
		LoginUID: "alice", ChannelID: dmThreadBob, ChannelType: channelTypeThread,
		UpdateCursor: emptyUpdates.NextUpdateCursor,
	})
	require.NoError(t, err)
	require.False(t, emptyPolled.ResetRequired)
	require.Empty(t, emptyPolled.Updates)

	// Unused import guard check
	_ = strings.Builder{}
	_ = base64.RawURLEncoding
}

func TestListThreadSummariesFiltersVisibilityAndAbsentThreads(t *testing.T) {
	ctx := context.Background()
	g1 := "g1"
	t101 := mustGroupThreadID(t, g1, 101)
	t102 := mustGroupThreadID(t, g1, 102)
	t103 := mustGroupThreadID(t, g1, 103)

	summaries := &stubThreadSummaryStore{
		records: map[string]ThreadSummaryRecord{
			t101: {Exists: true, ReplyCount: 2, LastReplySeq: 2, LastReply: &SyncedMessage{ChannelID: t101, ChannelType: channelTypeThread, MessageID: 801, MessageSeq: 2}},
			t102: {Exists: false, ReplyCount: 0},
			t103: {Exists: true, ReplyCount: 5, LastReplySeq: 5, LastReply: &SyncedMessage{ChannelID: t103, ChannelType: channelTypeThread, MessageID: 803, MessageSeq: 5}},
		},
	}
	memberships := &recordingSyncMembershipStore{
		ok:  true,
		row: metadb.UserChannelMembership{JoinSeq: 5}, // floor = 4; root 101 (seq 3) hidden, root 103 (seq 8) visible!
	}
	state := &stubSyncChannelState{
		channels: map[string]metadb.Channel{
			permissionKey(g1, int64(channelTypeGroup)): {ChannelID: g1, ChannelType: int64(channelTypeGroup)},
		},
	}
	var rootLookupCalls atomic.Int64
	lookup := scanFunction(func(_ context.Context, qs []MessageScanQuery) ([]MessageScanResult, error) {
		rootLookupCalls.Add(1)
		out := make([]MessageScanResult, len(qs))
		for i, q := range qs {
			switch q.MessageID {
			case 101:
				out[i] = MessageScanResult{Messages: []SyncedMessage{{ChannelID: g1, ChannelType: channelTypeGroup, MessageID: 101, MessageSeq: 3}}}
			case 103:
				out[i] = MessageScanResult{Messages: []SyncedMessage{{ChannelID: g1, ChannelType: channelTypeGroup, MessageID: 103, MessageSeq: 8}}}
			}
		}
		return out, nil
	})

	app := New(Options{
		Memberships:     memberships,
		ChannelState:    state,
		LookupReader:    lookup,
		ThreadSummaries: summaries,
		ContentEpoch:    func(context.Context) (uint64, error) { return 42, nil },
	})

	// Rejects non-Person/Group parent types and empty/oversized root list.
	_, err := app.ListThreadSummaries(ctx, ListThreadSummariesQuery{
		LoginUID: "alice", ParentChannelID: g1, ParentChannelType: channelTypeThread, RootMessageIDs: []uint64{101},
	})
	require.Error(t, err)
	_, err = app.ListThreadSummaries(ctx, ListThreadSummariesQuery{
		LoginUID: "alice", ParentChannelID: g1, ParentChannelType: channelTypeGroup, RootMessageIDs: nil,
	})
	require.Error(t, err)

	out, err := app.ListThreadSummaries(ctx, ListThreadSummariesQuery{
		LoginUID:          "alice",
		ParentChannelID:   g1,
		ParentChannelType: channelTypeGroup,
		RootMessageIDs:    []uint64{101, 102, 103, 103}, // dedupes 103
		IncludeLastReply:  true,
	})
	require.NoError(t, err)
	// Batched root verification resolves both active candidates (101, 103) in ONE lookup call, never N sequential calls.
	require.Equal(t, int64(1), rootLookupCalls.Load())
	// t102 absent, t101 hidden behind JoinSeq=5 (rootSeq=3 <= floor=4), only t103 remains.
	require.Len(t, out.Items, 1)
	require.Equal(t, uint64(103), out.Items[0].RootMessageID)
	require.Equal(t, t103, out.Items[0].ThreadChannelID)
	require.Equal(t, uint64(5), out.Items[0].ReplyCount)
	require.Equal(t, uint64(5), out.Items[0].LastReplySeq)
	require.NotNil(t, out.Items[0].LastReply)
}

type threadHookMutator struct {
	nextID   string
	nextType uint8
}

func (m threadHookMutator) BeforeSend(_ context.Context, cmd SendCommand) (SendCommand, Reason, error) {
	cmd.ChannelID = m.nextID
	cmd.ChannelType = m.nextType
	return cmd, ReasonSuccess, nil
}

func (threadHookMutator) PersistAfter(context.Context, SendCommand, SendResult) {}

func TestThreadReviewRegressionsVisibilityHookCustomCMDCacheAndUpdates(t *testing.T) {
	ctx := context.Background()
	groupThread := mustGroupThreadID(t, "g1", 1001)
	missingThread := mustGroupThreadID(t, "g1", 9999)

	perms := &fakePermissionStore{
		channels: map[string]metadb.Channel{
			permissionKey("g1", int64(channelTypeGroup)): {ChannelID: "g1", ChannelType: int64(channelTypeGroup)},
		},
		members: map[string]map[string]bool{
			permissionKey("g1", int64(channelTypeGroup)): {"alice": true},
		},
	}
	memberships := &recordingSyncMembershipStore{
		ok:  true,
		row: metadb.UserChannelMembership{JoinSeq: 6, DeletedToSeq: 0}, // floor=5; rootSeq=5 is invisible!
	}
	lookup := scanFunction(func(_ context.Context, qs []MessageScanQuery) ([]MessageScanResult, error) {
		out := make([]MessageScanResult, len(qs))
		for i, q := range qs {
			if q.ChannelID.ID == "g1" && q.MessageID == 1001 {
				out[i] = MessageScanResult{Messages: []SyncedMessage{{ChannelID: "g1", ChannelType: channelTypeGroup, MessageID: 1001, MessageSeq: 5}}}
			}
		}
		return out, nil
	})
	submitter := &recordingSubmitter{
		sendResult:   SendResult{MessageID: 9001, MessageSeq: 1, Reason: ReasonSuccess},
		batchResults: []SendBatchItemResult{{Result: SendResult{MessageID: 9002, MessageSeq: 1, Reason: ReasonSuccess}}},
	}

	batchPerms := &recordingPermissionBatchStore{base: perms}
	var epoch atomic.Uint64
	epoch.Store(1)
	app := New(Options{
		CommandChannelSuffix: "_altcmd",
		SystemUIDs:           fakeSystemUIDChecker{"sys": true},
		PermissionStore:      batchPerms,
		PermissionBatchStore: batchPerms,
		Memberships:          memberships,
		Reader:               &recordingChannelMessageReader{},
		LookupReader:         lookup,
		Updates:              &commitResultStore{status: "ok"},
		ThreadSummaries:      &stubThreadSummaryStore{},
		Submitter:            submitter,
		ContentEpoch:         func(context.Context) (uint64, error) { return epoch.Load(), nil },
	})

	// 1. Send-side visibility floor rejects late joiner (JoinSeq=6 > rootSeq=5) and history clear (DeletedToSeq=5).
	res, err := app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, Payload: []byte("late")})
	require.NoError(t, err)
	require.Equal(t, ReasonChannelNotExist, res.Reason)

	batchRes := app.SendBatch([]SendBatchItem{{Command: SendCommand{FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, Payload: []byte("late-batch")}}})
	require.NoError(t, batchRes[0].Err)
	require.Equal(t, ReasonChannelNotExist, batchRes[0].Result.Reason)

	memberships.row = metadb.UserChannelMembership{JoinSeq: 1, DeletedToSeq: 5}
	res, err = app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, Payload: []byte("cleared")})
	require.NoError(t, err)
	require.Equal(t, ReasonChannelNotExist, res.Reason)

	// System sender is exempt from membership visibility floor.
	res, err = app.Send(ctx, SendCommand{FromUID: "sys", ChannelID: groupThread, ChannelType: channelTypeThread, Payload: []byte("sys-ok")})
	require.NoError(t, err)
	require.Equal(t, ReasonSuccess, res.Reason)

	// 2. Plugin BeforeSend mutating channel to nonexistent thread root is rejected by root validation.
	memberships.row = metadb.UserChannelMembership{JoinSeq: 1}
	hookApp := New(Options{
		PermissionStore: perms,
		Memberships:     memberships,
		LookupReader:    lookup,
		Submitter:       submitter,
		SendHook:        threadHookMutator{nextID: missingThread, nextType: channelTypeThread},
	})
	res, err = hookApp.Send(ctx, SendCommand{FromUID: "alice", ChannelID: "g1", ChannelType: channelTypeGroup, Payload: []byte("hooked")})
	require.NoError(t, err)
	require.Equal(t, ReasonChannelNotExist, res.Reason)

	// 3. Custom CommandChannelSuffix on parent channel is rejected across send, sync, summaries, update, and events.
	customCMDThread := mustGroupThreadID(t, "g1_altcmd", 1001)
	_, err = app.Send(ctx, SendCommand{FromUID: "alice", ChannelID: customCMDThread, ChannelType: channelTypeThread, Payload: []byte("cmd")})
	require.ErrorIs(t, err, ErrInvalidCommand)
	_, err = app.SyncChannelMessages(ctx, SyncChannelMessagesQuery{LoginUID: "alice", ChannelID: customCMDThread, ChannelType: channelTypeThread})
	require.ErrorIs(t, err, runtimechannelid.ErrInvalidThreadChannel)
	_, err = app.ListThreadSummaries(ctx, ListThreadSummariesQuery{LoginUID: "alice", ParentChannelID: "g1_altcmd", ParentChannelType: channelTypeGroup, RootMessageIDs: []uint64{1001}})
	require.ErrorIs(t, err, ErrThreadSummaryQueryInvalid)
	_, err = app.UpdateMessage(ctx, UpdateMessageCommand{LoginUID: "alice", ChannelID: customCMDThread, ChannelType: channelTypeThread, MessageID: 1, RequestID: "r", Payload: []byte("p")})
	require.ErrorIs(t, err, ErrUpdateInvalid)

	// 4. MessageUpdates rejects malformed thread channel ID with ErrUpdateInvalid.
	_, err = app.MessageUpdates(ctx, MessageUpdatesQuery{LoginUID: "alice", ChannelID: "not-a-thread", ChannelType: channelTypeThread})
	require.ErrorIs(t, err, ErrUpdateInvalid)

	// 5. threadRootCache clears underlying slice slots on epoch change.
	cache := newThreadRootCache()
	now := time.Unix(1000, 0)
	cache.store(threadRootCacheKey{parentID: "g1", parentType: channelTypeGroup, rootMessageID: 1001}, 5, 1, now)
	require.Len(t, cache.ring, 1)
	oldRing := cache.ring
	cache.store(threadRootCacheKey{parentID: "g2", parentType: channelTypeGroup, rootMessageID: 1002}, 9, 2, now)
	require.Len(t, cache.ring, 1)
	// Confirm old index 0 was updated / second slot if grown is zeroed; when len==1 on reset, check capacity slot cleared on len==2 case:
	cache.store(threadRootCacheKey{parentID: "g3", parentType: channelTypeGroup, rootMessageID: 1003}, 10, 2, now)
	_ = oldRing
	ringEpoch2 := cache.ring
	cache.store(threadRootCacheKey{parentID: "g4", parentType: channelTypeGroup, rootMessageID: 1004}, 11, 3, now)
	require.Equal(t, threadRootCacheKey{}, ringEpoch2[1])
}
