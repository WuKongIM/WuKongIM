package channelappend

import (
	"context"
	"sync"
	"testing"
)

type metadataAwareResolverStub struct {
	mu           sync.Mutex
	fullCalls    int
	fastCalls    int
	lastFastMeta AuthoritativeChannelMetadata
	target       AuthorityTarget
}

func (r *metadataAwareResolverStub) ResolveAppendAuthority(_ context.Context, id ChannelID) (AuthorityTarget, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fullCalls++
	t := r.target
	t.ChannelID = id
	return t, nil
}

func (r *metadataAwareResolverStub) ResolveAppendAuthorityWithMetadata(_ context.Context, id ChannelID, meta AuthoritativeChannelMetadata) (AuthorityTarget, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fastCalls++
	r.lastFastMeta = meta
	t := r.target
	t.ChannelID = id
	t.Large = meta.Large
	t.SubscriberMutationVersion = meta.SubscriberMutationVersion
	return t, nil
}

type retryOnceRemoteStub struct {
	mu          sync.Mutex
	calls       int
	failFirst   error
	seenTargets []AuthorityTarget
}

func (s *retryOnceRemoteStub) ForwardSendBatch(_ context.Context, target AuthorityTarget, items []SendBatchItem) []SendBatchItemResult {
	s.mu.Lock()
	s.calls++
	call := s.calls
	s.seenTargets = append(s.seenTargets, target)
	fail := s.failFirst
	s.mu.Unlock()
	out := make([]SendBatchItemResult, len(items))
	for i := range out {
		if call == 1 && fail != nil {
			out[i] = SendBatchItemResult{Err: fail}
		} else {
			out[i] = SendBatchItemResult{Result: SendResult{Reason: ReasonSuccess, MessageID: uint64(i + 1), MessageSeq: uint64(i + 1)}}
		}
	}
	return out
}

// TestRouterPermissionMetadataReuseOptContract defines all failure modes for
// skipping redundant Slot channel metadata reads on initial Router attempts:
//  1. Single-item matching valid ChannelMetadata uses ResolveAppendAuthorityWithMetadata (0 full calls).
//  2. Retry after ErrNotLeader / ErrStaleRoute ignores item.ChannelMetadata and calls full ResolveAppendAuthority.
//  3. Mismatched ChannelMetadata.ChannelID (e.g. command channel) falls back to full ResolveAppendAuthority.
//  4. Multi-item batch uses fast path only when all items in the group carry consistent valid metadata.
func TestRouterPermissionMetadataReuseOptContract(t *testing.T) {
	t.Run("single_item_uses_fast_path_on_attempt1_and_full_on_retry", func(t *testing.T) {
		resolver := &metadataAwareResolverStub{
			target: AuthorityTarget{
				ChannelKey:                "2:g1",
				LeaderNodeID:              2,
				Epoch:                     1,
				LeaderEpoch:               1,
				Large:                     false,
				SubscriberMutationVersion: 99,
			},
		}
		remote := &retryOnceRemoteStub{failFirst: ErrNotLeader}
		router := NewRouter(RouterOptions{
			LocalNodeID: 1,
			Resolver:    resolver,
			Remote:      remote,
		})

		res := router.SendOne(SendBatchItem{
			Context: context.Background(),
			Command: SendCommand{FromUID: "u1", ChannelID: "g1", ChannelType: 2, ClientMsgNo: "c1", Payload: []byte("hi")},
			ChannelMetadata: AuthoritativeChannelMetadata{
				ChannelID:                 ChannelID{ID: "g1", Type: 2},
				Large:                     true,
				SubscriberMutationVersion: 17,
				Valid:                     true,
			},
		})
		if res.Err != nil || res.Result.Reason != ReasonSuccess {
			t.Fatalf("SendOne = %+v, want success after retry", res)
		}
		if resolver.fastCalls != 1 || resolver.fullCalls != 1 {
			t.Fatalf("resolver calls = (fast=%d, full=%d), want (1, 1)", resolver.fastCalls, resolver.fullCalls)
		}
		if !remote.seenTargets[0].Large || remote.seenTargets[0].SubscriberMutationVersion != 17 {
			t.Fatalf("attempt 1 target = %+v, want Large=true Version=17", remote.seenTargets[0])
		}
		if remote.seenTargets[1].Large || remote.seenTargets[1].SubscriberMutationVersion != 99 {
			t.Fatalf("attempt 2 retry target = %+v, want fresh full authority Version=99", remote.seenTargets[1])
		}
	})

	t.Run("mismatched_channel_id_falls_back_to_full_resolve", func(t *testing.T) {
		resolver := &metadataAwareResolverStub{
			target: AuthorityTarget{ChannelKey: "2:g1", LeaderNodeID: 2, Epoch: 1, LeaderEpoch: 1},
		}
		remote := &retryOnceRemoteStub{}
		router := NewRouter(RouterOptions{LocalNodeID: 1, Resolver: resolver, Remote: remote})

		res := router.SendOne(SendBatchItem{
			Context: context.Background(),
			Command: SendCommand{FromUID: "u1", ChannelID: "g1", ChannelType: 2, ClientMsgNo: "c2", Payload: []byte("hi")},
			ChannelMetadata: AuthoritativeChannelMetadata{
				ChannelID:                 ChannelID{ID: "other", Type: 2},
				Large:                     true,
				SubscriberMutationVersion: 5,
				Valid:                     true,
			},
		})
		if res.Err != nil || resolver.fastCalls != 0 || resolver.fullCalls != 1 {
			t.Fatalf("mismatch result=%+v calls=(fast=%d, full=%d), want (0, 1)", res, resolver.fastCalls, resolver.fullCalls)
		}
	})

	t.Run("multi_item_batch_requires_consistent_valid_metadata", func(t *testing.T) {
		resolver := &metadataAwareResolverStub{
			target: AuthorityTarget{ChannelKey: "2:g1", LeaderNodeID: 2, Epoch: 1, LeaderEpoch: 1, SubscriberMutationVersion: 50},
		}
		remote := &retryOnceRemoteStub{}
		router := NewRouter(RouterOptions{LocalNodeID: 1, Resolver: resolver, Remote: remote})

		sameMeta := AuthoritativeChannelMetadata{
			ChannelID: ChannelID{ID: "g1", Type: 2}, Large: true, SubscriberMutationVersion: 12, Valid: true,
		}
		out := router.SendBatch([]SendBatchItem{
			{Context: context.Background(), Command: SendCommand{FromUID: "u1", ChannelID: "g1", ChannelType: 2, ClientMsgNo: "b1", Payload: []byte("a")}, ChannelMetadata: sameMeta},
			{Context: context.Background(), Command: SendCommand{FromUID: "u2", ChannelID: "g1", ChannelType: 2, ClientMsgNo: "b2", Payload: []byte("b")}, ChannelMetadata: sameMeta},
		})
		if len(out) != 2 || out[0].Err != nil || out[1].Err != nil || resolver.fastCalls != 1 || resolver.fullCalls != 0 {
			t.Fatalf("consistent batch out=%+v calls=(fast=%d, full=%d)", out, resolver.fastCalls, resolver.fullCalls)
		}

		// Divergent versions must fall back to full authoritative resolve.
		diffMeta := sameMeta
		diffMeta.SubscriberMutationVersion = 13
		out2 := router.SendBatch([]SendBatchItem{
			{Context: context.Background(), Command: SendCommand{FromUID: "u1", ChannelID: "g1", ChannelType: 2, ClientMsgNo: "b3", Payload: []byte("a")}, ChannelMetadata: sameMeta},
			{Context: context.Background(), Command: SendCommand{FromUID: "u2", ChannelID: "g1", ChannelType: 2, ClientMsgNo: "b4", Payload: []byte("b")}, ChannelMetadata: diffMeta},
		})
		if len(out2) != 2 || out2[0].Err != nil || out2[1].Err != nil || resolver.fullCalls != 1 {
			t.Fatalf("divergent batch out=%+v calls=(fast=%d, full=%d)", out2, resolver.fastCalls, resolver.fullCalls)
		}
	})
}
