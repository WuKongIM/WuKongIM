package channels

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelreactor "github.com/WuKongIM/WuKongIM/pkg/channel/reactor"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/stretchr/testify/require"
)

type multiNodeForwarder struct {
	ForwardClient
	mu        sync.Mutex
	targets   map[ch.NodeID]*Service
	failNode  map[ch.NodeID]error
	shortLen  map[ch.NodeID]bool
	delay     map[ch.NodeID]time.Duration
	barrier   chan struct{}
	barrierOn atomic.Bool
	inFlight  atomic.Int32
	maxConc   atomic.Int32
}

func (f *multiNodeForwarder) waitBarrier(ctx context.Context) error {
	if !f.barrierOn.Load() {
		return nil
	}
	f.mu.Lock()
	chBarrier := f.barrier
	f.mu.Unlock()
	if chBarrier == nil {
		return nil
	}
	select {
	case chBarrier <- struct{}{}:
		return nil
	case <-chBarrier:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *multiNodeForwarder) trackEnter() {
	cur := f.inFlight.Add(1)
	for {
		prev := f.maxConc.Load()
		if cur <= prev || f.maxConc.CompareAndSwap(prev, cur) {
			break
		}
	}
}

func (f *multiNodeForwarder) ForwardConversationHeads(ctx context.Context, leader ch.NodeID, req ConversationHeadsRequest) (ConversationHeadsResponse, error) {
	f.trackEnter()
	defer f.inFlight.Add(-1)

	f.mu.Lock()
	d := f.delay[leader]
	failErr := f.failNode[leader]
	short := f.shortLen[leader]
	target := f.targets[leader]
	f.mu.Unlock()

	if err := f.waitBarrier(ctx); err != nil {
		return ConversationHeadsResponse{}, err
	}
	if d > 0 {
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return ConversationHeadsResponse{}, ctx.Err()
		}
	}
	if failErr != nil {
		return ConversationHeadsResponse{}, failErr
	}
	encoded, err := encodeConversationHeadsRequest(req)
	if err != nil {
		return ConversationHeadsResponse{}, err
	}
	decoded, err := decodeConversationHeadsRequest(encoded)
	if err != nil {
		return ConversationHeadsResponse{}, err
	}
	resp, err := target.handleForwardConversationHeads(ctx, decoded)
	if err != nil {
		return ConversationHeadsResponse{}, err
	}
	if short && len(resp.Items) > 0 {
		resp.Items = resp.Items[:len(resp.Items)-1]
	}
	return resp, nil
}

func (f *multiNodeForwarder) ForwardCommittedReads(ctx context.Context, leader ch.NodeID, req CommittedReadsRequest) (CommittedReadsResponse, error) {
	f.trackEnter()
	defer f.inFlight.Add(-1)

	f.mu.Lock()
	d := f.delay[leader]
	failErr := f.failNode[leader]
	short := f.shortLen[leader]
	target := f.targets[leader]
	f.mu.Unlock()

	if err := f.waitBarrier(ctx); err != nil {
		return CommittedReadsResponse{}, err
	}
	if d > 0 {
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return CommittedReadsResponse{}, ctx.Err()
		}
	}
	if failErr != nil {
		return CommittedReadsResponse{}, failErr
	}
	encoded, err := encodeCommittedReadsRequestVersion(req, codecVersion)
	if err != nil {
		return CommittedReadsResponse{}, err
	}
	decoded, err := decodeCommittedReadsRequest(encoded)
	if err != nil {
		return CommittedReadsResponse{}, err
	}
	resp, err := target.handleForwardCommittedReads(ctx, decoded)
	if err != nil {
		return CommittedReadsResponse{}, err
	}
	if short && len(resp.Items) > 0 {
		resp.Items = resp.Items[:len(resp.Items)-1]
	}
	return resp, nil
}

type recordingHydrationObserver struct {
	channelreactor.Observer
	mu          sync.Mutex
	items       int
	remoteCalls int
	localReads  int
	batches     int
}

func (o *recordingHydrationObserver) ObserveConversationHydrationBatch(_ string, items, remoteCalls, localReads int, _ time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.items += items
	o.remoteCalls += remoteCalls
	o.localReads += localReads
	o.batches++
}

func seedChannelRecords(t *testing.T, factory channelstore.Factory, id ch.ChannelID, count int) {
	t.Helper()
	st, err := factory.ChannelStore(ch.ChannelKeyForID(id), id)
	require.NoError(t, err)
	recs := make([]ch.Record, count)
	for i := range recs {
		recs[i] = ch.Record{
			ID:          uint64(i + 1),
			FromUID:     "sender",
			ClientMsgNo: fmt.Sprintf("cmn-%s-%d", id.ID, i+1),
			Payload:     []byte(fmt.Sprintf("payload-%s-%d", id.ID, i+1)),
		}
	}
	_, err = st.AppendLeader(context.Background(), channelstore.AppendLeaderRequest{Records: recs})
	require.NoError(t, err)
	require.NoError(t, st.StoreCheckpoint(context.Background(), ch.Checkpoint{HW: uint64(count)}))
	require.NoError(t, st.Close())
}

func TestConversationFanoutMultiLeaderAlignmentAndErrorIsolation(t *testing.T) {
	ctx := context.Background()
	f1 := channelstore.NewMemoryFactory()
	f2 := channelstore.NewMemoryFactory()
	f3 := channelstore.NewMemoryFactory()
	factories := map[ch.NodeID]channelstore.Factory{1: f1, 2: f2, 3: f3}

	const total = 18
	ids := make([]ch.ChannelID, total)
	metas := make([]ch.Meta, total)
	leaders := []ch.NodeID{3, 1, 2} // intentionally interleaved non-sorted order
	for i := 0; i < total; i++ {
		leader := leaders[i%len(leaders)]
		id := ch.ChannelID{ID: fmt.Sprintf("fanout-ch-%02d", i), Type: 2}
		ids[i] = id
		metas[i] = ch.Meta{
			ID: id, Epoch: 1, LeaderEpoch: 1, Leader: leader,
			Replicas: []ch.NodeID{1, 2, 3}, ISR: []ch.NodeID{1, 2, 3}, MinISR: 2, Status: ch.StatusActive,
		}
		seedChannelRecords(t, factories[leader], id, 3)
	}

	metaSrc := NewStaticMetaSource(metas)
	node2, err := NewService(Config{Runtime: &fakeRuntime{}, LocalNode: 2, Store: f2, MetaSource: metaSrc})
	require.NoError(t, err)
	node3, err := NewService(Config{Runtime: &fakeRuntime{}, LocalNode: 3, Store: f3, MetaSource: metaSrc})
	require.NoError(t, err)

	fwd := &multiNodeForwarder{
		targets:  map[ch.NodeID]*Service{2: node2, 3: node3},
		failNode: map[ch.NodeID]error{},
		shortLen: map[ch.NodeID]bool{},
		delay:    map[ch.NodeID]time.Duration{},
	}
	obs := &recordingHydrationObserver{}
	origin, err := NewService(Config{
		Runtime: &fakeRuntime{}, LocalNode: 1, Store: f1, MetaSource: metaSrc, Forward: fwd, Observer: obs,
	})
	require.NoError(t, err)

	// 1. Happy path across local (node 1) + remote (node 2, node 3) for persisted heads.
	heads, err := origin.ReadPersistedConversationHeads(ctx, ids, "reader")
	require.NoError(t, err)
	require.Len(t, heads, total)
	for i, h := range heads {
		require.NoError(t, h.Err, "item %d", i)
		require.True(t, h.Head.Found)
		require.Equal(t, fmt.Sprintf("payload-%s-3", ids[i].ID), string(h.Head.Message.Payload))
	}
	require.Equal(t, total, obs.items)
	require.Equal(t, 2, obs.remoteCalls)
	require.Equal(t, total, obs.localReads)

	// 2. Happy path for persisted message batch across all 3 leaders.
	reads := make([]CommittedRead, total)
	for i, id := range ids {
		reads[i] = CommittedRead{
			ChannelID: id,
			Request:   channelstore.ReadCommittedRequest{FromSeq: 3, Limit: 3, MaxBytes: 1 << 20, Reverse: true},
		}
	}
	recents, err := origin.ReadPersistedBatch(ctx, reads)
	require.NoError(t, err)
	require.Len(t, recents, total)
	for i, r := range recents {
		require.NoError(t, r.Err, "recent %d", i)
		require.Len(t, r.Read.Messages, 3)
		require.Equal(t, fmt.Sprintf("payload-%s-3", ids[i].ID), string(r.Read.Messages[0].Payload))
	}

	// 1b. Deterministic rendezvous proves remote leader fanout runs concurrently
	// (a sequential loop would deadlock waiting for the peer and expire).
	fwd.maxConc.Store(0)
	fwd.barrier = make(chan struct{})
	fwd.barrierOn.Store(true)
	concCtx, concCancel := context.WithTimeout(ctx, 2*time.Second)
	defer concCancel()
	concHeads, err := origin.ReadPersistedConversationHeads(concCtx, ids, "reader")
	require.NoError(t, err)
	for i, h := range concHeads {
		require.NoError(t, h.Err, "concurrent head %d", i)
		require.True(t, h.Head.Found)
	}
	require.GreaterOrEqual(t, fwd.maxConc.Load(), int32(2), "expected concurrent remote head fanout")

	fwd.maxConc.Store(0)
	fwd.barrier = make(chan struct{})
	concRecents, err := origin.ReadPersistedBatch(concCtx, reads)
	require.NoError(t, err)
	for i, r := range concRecents {
		require.NoError(t, r.Err, "concurrent recent %d", i)
		require.Len(t, r.Read.Messages, 3)
	}
	require.GreaterOrEqual(t, fwd.maxConc.Load(), int32(2), "expected concurrent remote batch fanout")
	fwd.barrierOn.Store(false)

	// 3. Partial leader failure isolates errors strictly to node 2's channels.
	sentinelErr := errors.New("peer-2-unavailable")
	fwd.failNode[2] = sentinelErr
	headsErr, err := origin.ReadPersistedConversationHeads(ctx, ids, "reader")
	require.NoError(t, err)
	for i, h := range headsErr {
		if metas[i].Leader == 2 {
			require.ErrorIs(t, h.Err, sentinelErr)
		} else {
			require.NoError(t, h.Err)
			require.True(t, h.Head.Found)
		}
	}
	recentsErr, err := origin.ReadPersistedBatch(ctx, reads)
	require.NoError(t, err)
	for i, r := range recentsErr {
		if metas[i].Leader == 2 {
			require.ErrorIs(t, r.Err, sentinelErr)
		} else {
			require.NoError(t, r.Err)
			require.Len(t, r.Read.Messages, 3)
		}
	}
	delete(fwd.failNode, 2)

	// 4. Short remote reply length marks only that remote bucket's items with ErrInvalidConfig.
	fwd.shortLen[3] = true
	headsShort, err := origin.ReadPersistedConversationHeads(ctx, ids, "reader")
	require.NoError(t, err)
	for i, h := range headsShort {
		if metas[i].Leader == 3 {
			require.ErrorIs(t, h.Err, ch.ErrInvalidConfig)
		} else {
			require.NoError(t, h.Err)
		}
	}
	recentsShort, err := origin.ReadPersistedBatch(ctx, reads)
	require.NoError(t, err)
	for i, r := range recentsShort {
		if metas[i].Leader == 3 {
			require.ErrorIs(t, r.Err, ch.ErrInvalidConfig)
		} else {
			require.NoError(t, r.Err)
		}
	}
	delete(fwd.shortLen, 3)

	// 5. Nil forwarder still serves local items and marks remote items ErrNotLeader.
	noFwdOrigin, err := NewService(Config{Runtime: &fakeRuntime{}, LocalNode: 1, Store: f1, MetaSource: metaSrc})
	require.NoError(t, err)
	headsNoFwd, err := noFwdOrigin.ReadPersistedConversationHeads(ctx, ids, "reader")
	require.NoError(t, err)
	for i, h := range headsNoFwd {
		if metas[i].Leader == 1 {
			require.NoError(t, h.Err)
		} else {
			require.ErrorIs(t, h.Err, ch.ErrNotLeader)
		}
	}

	// 6. Context cancellation during slow remote RPC terminates promptly without races.
	fwd.delay[2] = 2 * time.Second
	fwd.delay[3] = 2 * time.Second
	cancelCtx, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancel()
	canceledHeads, err := origin.ReadPersistedConversationHeads(cancelCtx, ids, "reader")
	require.NoError(t, err)
	for i, h := range canceledHeads {
		if metas[i].Leader != 1 {
			require.ErrorIs(t, h.Err, context.DeadlineExceeded)
		}
	}
}

func TestConversationAndCommittedRequestCodecStringIsolation(t *testing.T) {
	longID := "long-" + strings.Repeat("x", 1500)
	keep := uint64(5)
	headReq := ConversationHeadsRequest{
		Persisted: true,
		UID:       "user-abc",
		Items: []ConversationHeadRequest{
			{ChannelID: ch.ChannelID{ID: "ch-1", Type: 2}, RetentionThroughSeq: 7, ExpectedLeader: 2, ExpectedChannelEpoch: 3, ExpectedLeaderEpoch: 4, ExpectedMinISR: 2, Badge: ConversationBadgeQuery{AfterSeq: 1, KeepUnread: &keep}},
			{ChannelID: ch.ChannelID{ID: longID, Type: 1}, RetentionThroughSeq: 0, ExpectedLeader: 2, ExpectedMinISR: 1},
			{ChannelID: ch.ChannelID{ID: "ch-3", Type: 2}, RetentionThroughSeq: 9, ExpectedLeader: 2, ExpectedMinISR: 2},
		},
	}
	wire, err := encodeConversationHeadsRequest(headReq)
	require.NoError(t, err)
	wireCopy := append([]byte(nil), wire...)
	decodedHead, err := decodeConversationHeadsRequest(wireCopy)
	require.NoError(t, err)
	// Clobber source wire bytes to prove decoded strings do not alias the buffer.
	for i := range wireCopy {
		wireCopy[i] = 0xAA
	}
	require.Equal(t, headReq.Persisted, decodedHead.Persisted)
	require.Equal(t, headReq.UID, decodedHead.UID)
	require.Len(t, decodedHead.Items, 3)
	require.Equal(t, "ch-1", decodedHead.Items[0].ChannelID.ID)
	require.Equal(t, longID, decodedHead.Items[1].ChannelID.ID)
	require.Equal(t, "ch-3", decodedHead.Items[2].ChannelID.ID)
	require.NotNil(t, decodedHead.Items[0].Badge.KeepUnread)
	require.Equal(t, uint64(5), *decodedHead.Items[0].Badge.KeepUnread)
	// Trailing bytes must still fail.
	_, err = decodeConversationHeadsRequest(append(wire, 0x00))
	require.Error(t, err)

	readReq := CommittedReadsRequest{
		Persisted: false,
		Items: []CommittedReadRequest{
			{CommittedRead: CommittedRead{ChannelID: ch.ChannelID{ID: "ch-1", Type: 2}, Request: channelstore.ReadCommittedRequest{FromSeq: 10, Limit: 5, MaxBytes: 4096, Reverse: true, ClientMsgNo: "cmn-1"}}},
			{CommittedRead: CommittedRead{ChannelID: ch.ChannelID{ID: longID, Type: 1}, Request: channelstore.ReadCommittedRequest{FromSeq: 20, Limit: 10, MaxBytes: 8192, Reverse: false, ClientMsgNo: "cmn-long-" + strings.Repeat("y", 100)}}},
		},
	}
	readWire, err := encodeCommittedReadsRequestVersion(readReq, codecVersion)
	require.NoError(t, err)
	readWireCopy := append([]byte(nil), readWire...)
	decodedRead, err := decodeCommittedReadsRequest(readWireCopy)
	require.NoError(t, err)
	for i := range readWireCopy {
		readWireCopy[i] = 0xBB
	}
	require.Len(t, decodedRead.Items, 2)
	require.Equal(t, "ch-1", decodedRead.Items[0].ChannelID.ID)
	require.Equal(t, "cmn-1", decodedRead.Items[0].Request.ClientMsgNo)
	require.Equal(t, longID, decodedRead.Items[1].ChannelID.ID)
	require.Equal(t, readReq.Items[1].Request.ClientMsgNo, decodedRead.Items[1].Request.ClientMsgNo)
	_, err = decodeCommittedReadsRequest(append(readWire, 0x01))
	require.Error(t, err)
}
