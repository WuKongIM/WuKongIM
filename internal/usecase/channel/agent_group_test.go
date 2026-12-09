package channel

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

type fakeAgentGroupStore struct {
	recordingStore
	upsertCalls []metadb.AgentGroupUpsertMutation
	policyCalls []metadb.AgentGroupPolicyMutation
	addCalls    []metadb.AgentGroupMembersMutation
	removeCalls []metadb.AgentGroupRemoveMembersMutation
	attrCalls   []metadb.AgentGroupMemberAttrMutation

	nextResult metadb.AgentGroupMutationResult
	state      metadb.AgentGroupState
	pagePolicy metadb.AgentGroupPolicy
	pageFound  bool
	pageItems  []metadb.AgentGroupMember
	pageCursor string
	pageDone   bool
}

func (s *fakeAgentGroupStore) UpsertAgentGroup(_ context.Context, q metadb.AgentGroupUpsertMutation) (metadb.AgentGroupMutationResult, error) {
	s.upsertCalls = append(s.upsertCalls, q)
	res := s.nextResult
	if res.Status == "" {
		res.Status = metadb.AgentGroupStatusOK
	}
	return res, nil
}

func (s *fakeAgentGroupStore) UpdateAgentGroupPolicy(_ context.Context, q metadb.AgentGroupPolicyMutation) (metadb.AgentGroupMutationResult, error) {
	s.policyCalls = append(s.policyCalls, q)
	res := s.nextResult
	if res.Status == "" {
		res.Status = metadb.AgentGroupStatusOK
	}
	return res, nil
}

func (s *fakeAgentGroupStore) AddAgentGroupMembers(_ context.Context, q metadb.AgentGroupMembersMutation) (metadb.AgentGroupMutationResult, error) {
	s.addCalls = append(s.addCalls, q)
	res := s.nextResult
	if res.Status == "" {
		res.Status = metadb.AgentGroupStatusOK
	}
	return res, nil
}

func (s *fakeAgentGroupStore) RemoveAgentGroupMembers(_ context.Context, q metadb.AgentGroupRemoveMembersMutation) (metadb.AgentGroupMutationResult, error) {
	s.removeCalls = append(s.removeCalls, q)
	res := s.nextResult
	if res.Status == "" {
		res.Status = metadb.AgentGroupStatusOK
	}
	return res, nil
}

func (s *fakeAgentGroupStore) UpdateAgentGroupMemberAttributes(_ context.Context, q metadb.AgentGroupMemberAttrMutation) (metadb.AgentGroupMutationResult, error) {
	s.attrCalls = append(s.attrCalls, q)
	res := s.nextResult
	if res.Status == "" {
		res.Status = metadb.AgentGroupStatusOK
	}
	return res, nil
}

func (s *fakeAgentGroupStore) GetAgentGroupStateAuthoritative(_ context.Context, _ string, _ int64) (metadb.AgentGroupState, error) {
	return s.state, nil
}

func (s *fakeAgentGroupStore) ListAgentGroupMembersPageAuthoritative(_ context.Context, _ string, _ int64, _ string, _ int) (metadb.AgentGroupPolicy, bool, []metadb.AgentGroupMember, string, bool, error) {
	return s.pagePolicy, s.pageFound, s.pageItems, s.pageCursor, s.pageDone, nil
}

type agentGroupMembershipRecorder struct {
	upsertChunks    [][]string
	tombstoneChunks [][]string
}

func (r *agentGroupMembershipRecorder) UpsertChannelMemberships(_ context.Context, _ string, _ int64, uids []string, _, _ uint64, _ int64) error {
	r.upsertChunks = append(r.upsertChunks, append([]string(nil), uids...))
	return nil
}

func (r *agentGroupMembershipRecorder) TombstoneChannelMemberships(_ context.Context, _ string, _ int64, uids []string, _ uint64, _ int64) error {
	r.tombstoneChunks = append(r.tombstoneChunks, append([]string(nil), uids...))
	return nil
}

type recordingSubObserver struct {
	events []SubscriberMutationEvent
}

func (o *recordingSubObserver) ObserveSubscriberMutation(_ context.Context, evt SubscriberMutationEvent) {
	o.events = append(o.events, evt)
}

func boolPtr(v bool) *bool       { return &v }
func uint16Ptr(v uint16) *uint16 { return &v }

func TestAgentGroupRoleAliasesAndOverrides(t *testing.T) {
	store := &fakeAgentGroupStore{
		nextResult: metadb.AgentGroupMutationResult{
			Status:                    metadb.AgentGroupStatusOK,
			SubscriberMutationVersion: 2,
			AddedHumanUIDs:            []string{"alice", "obs"},
			AddedUIDs:                 []string{"alice", "agent:coord", "agent:ops", "agent:audit", "obs"},
		},
	}
	memberships := &agentGroupMembershipRecorder{}
	observer := &recordingSubObserver{}
	app := New(Options{
		Store:                      store,
		MembershipIndex:            memberships,
		SubscriberMutationObserver: observer,
		Now:                        func() time.Time { return time.Unix(1700000000, 0) },
	})

	err := app.Upsert(context.Background(), UpsertCommand{
		Info: Info{
			ChannelID:   "mission-1",
			ChannelType: ChannelTypeAgentGroup,
			AgentGroupPolicy: &AgentGroupPolicySpec{
				MaxConsecutiveAgentTurns: uint16Ptr(8),
				MaxHopDepth:              uint16Ptr(12),
			},
		},
		Reset:       true,
		Subscribers: []string{"alice"},
		MemberSpecs: []AgentGroupMemberSpec{
			{UID: "agent:coord", Role: "coordinator"},
			{UID: "agent:ops", Role: "agent"},
			{UID: "agent:audit", Role: "agent", WakeMode: "always", ReadOnly: boolPtr(true)},
			{UID: "obs", Role: "observer"},
		},
	})
	if err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	if len(store.upsertCalls) != 1 {
		t.Fatalf("upsert calls = %d, want 1", len(store.upsertCalls))
	}
	gotMembers := make(map[string]metadb.AgentGroupMember)
	for _, m := range store.upsertCalls[0].Members {
		gotMembers[m.UID] = m
	}
	if m := gotMembers["alice"]; m.ActorKind != metadb.AgentActorKindHuman || m.WakeMode != metadb.AgentWakeModeAlways || m.ReadOnly {
		t.Fatalf("alice attrs = %+v", m)
	}
	if m := gotMembers["agent:coord"]; m.ActorKind != metadb.AgentActorKindAgent || m.WakeMode != metadb.AgentWakeModeAlways || m.ReadOnly {
		t.Fatalf("agent:coord attrs = %+v", m)
	}
	if m := gotMembers["agent:ops"]; m.ActorKind != metadb.AgentActorKindAgent || m.WakeMode != metadb.AgentWakeModeTargeted || m.ReadOnly {
		t.Fatalf("agent:ops attrs = %+v", m)
	}
	if m := gotMembers["agent:audit"]; m.ActorKind != metadb.AgentActorKindAgent || m.WakeMode != metadb.AgentWakeModeAlways || !m.ReadOnly {
		t.Fatalf("agent:audit attrs = %+v", m)
	}
	if m := gotMembers["obs"]; m.ActorKind != metadb.AgentActorKindHuman || m.WakeMode != metadb.AgentWakeModeAlways || !m.ReadOnly {
		t.Fatalf("obs attrs = %+v", m)
	}
	if len(memberships.upsertChunks) != 1 || len(memberships.upsertChunks[0]) != 2 {
		t.Fatalf("human membership upsert chunks = %#v, want only 2 humans", memberships.upsertChunks)
	}
	if len(observer.events) != 1 || observer.events[0].SubscriberMutationVersion != 2 {
		t.Fatalf("observer events = %+v, want version 2", observer.events)
	}
}

func TestAgentGroupRejectionsAndChunkedHumanProjection(t *testing.T) {
	store := &fakeAgentGroupStore{}
	memberships := &agentGroupMembershipRecorder{}
	app := New(Options{Store: store, MembershipIndex: memberships})

	// Reject Large=true on type 12.
	if err := app.Upsert(context.Background(), UpsertCommand{
		Info: Info{ChannelID: "m1", ChannelType: ChannelTypeAgentGroup, Large: true},
	}); !errors.Is(err, ErrAgentGroupLargeUnsupported) {
		t.Fatalf("Upsert(Large=true) err = %v, want ErrAgentGroupLargeUnsupported", err)
	}
	// Reject AgentGroup fields on non-12 channel.
	if err := app.UpdateInfo(context.Background(), Info{
		ChannelID:        "g1",
		ChannelType:      2,
		AgentGroupPolicy: &AgentGroupPolicySpec{MaxConsecutiveAgentTurns: uint16Ptr(4)},
	}); !errors.Is(err, metadb.ErrInvalidArgument) {
		t.Fatalf("UpdateInfo(type=2 with policy) err = %v, want ErrInvalidArgument", err)
	}
	// Reject overlap between subscribers and member_specs.
	if err := app.Upsert(context.Background(), UpsertCommand{
		Info:        Info{ChannelID: "m1", ChannelType: ChannelTypeAgentGroup},
		Subscribers: []string{"alice"},
		MemberSpecs: []AgentGroupMemberSpec{{UID: "alice", Role: "human"}},
	}); !errors.Is(err, metadb.ErrInvalidArgument) {
		t.Fatalf("Upsert(overlap) err = %v, want ErrInvalidArgument", err)
	}
	// Reject out-of-range policy.
	if err := app.UpdateInfo(context.Background(), Info{
		ChannelID:        "m1",
		ChannelType:      ChannelTypeAgentGroup,
		AgentGroupPolicy: &AgentGroupPolicySpec{MaxConsecutiveAgentTurns: uint16Ptr(65)},
	}); !errors.Is(err, ErrAgentGroupInvalidPolicy) {
		t.Fatalf("UpdateInfo(policy=65) err = %v, want ErrAgentGroupInvalidPolicy", err)
	}

	// Chunked <=128 human UID projection for 300 added humans.
	humans := make([]string, 300)
	for i := range humans {
		humans[i] = fmt.Sprintf("u-%03d", i)
	}
	store.nextResult = metadb.AgentGroupMutationResult{
		Status:                    metadb.AgentGroupStatusOK,
		SubscriberMutationVersion: 5,
		AddedHumanUIDs:            humans,
		RemovedHumanUIDs:          humans[:150],
	}
	if err := app.AddSubscribers(context.Background(), SubscriberCommand{
		ChannelID:   "m1",
		ChannelType: ChannelTypeAgentGroup,
		Reset:       true,
		Subscribers: humans,
	}); err != nil {
		t.Fatalf("AddSubscribers(300 humans) err = %v", err)
	}
	if len(memberships.upsertChunks) != 3 || len(memberships.upsertChunks[0]) != 128 || len(memberships.upsertChunks[1]) != 128 || len(memberships.upsertChunks[2]) != 44 {
		t.Fatalf("upsert chunks = [%d,%d,%d] (len=%d), want [128,128,44]", len(memberships.upsertChunks[0]), len(memberships.upsertChunks[1]), len(memberships.upsertChunks[2]), len(memberships.upsertChunks))
	}
	if len(memberships.tombstoneChunks) != 2 || len(memberships.tombstoneChunks[0]) != 128 || len(memberships.tombstoneChunks[1]) != 22 {
		t.Fatalf("tombstone chunks len = %d, want [128,22]", len(memberships.tombstoneChunks))
	}
}

func TestAgentGroupMemberAttributesAndPartialPolicyUpdate(t *testing.T) {
	store := &fakeAgentGroupStore{
		state: metadb.AgentGroupState{
			ChannelExists: true,
			HasPolicy:     true,
			Policy: metadb.AgentGroupPolicy{
				ChannelID:                "m1",
				ChannelType:              metadb.ChannelTypeAgentGroup,
				MaxConsecutiveAgentTurns: 16,
				MaxHopDepth:              24,
			},
		},
		nextResult: metadb.AgentGroupMutationResult{
			Status:                    metadb.AgentGroupStatusOK,
			SubscriberMutationVersion: 9,
		},
	}
	observer := &recordingSubObserver{}
	app := New(Options{Store: store, SubscriberMutationObserver: observer})

	// Partial policy update preserves existing MaxHopDepth=24.
	if err := app.UpdateInfo(context.Background(), Info{
		ChannelID:        "m1",
		ChannelType:      ChannelTypeAgentGroup,
		AgentGroupPolicy: &AgentGroupPolicySpec{MaxConsecutiveAgentTurns: uint16Ptr(4)},
	}); err != nil {
		t.Fatalf("UpdateInfo(partial) err = %v", err)
	}
	if len(store.policyCalls) != 1 || store.policyCalls[0].Policy == nil ||
		store.policyCalls[0].Policy.MaxConsecutiveAgentTurns != 4 || store.policyCalls[0].Policy.MaxHopDepth != 24 {
		t.Fatalf("policy call = %+v, want turns=4 hop=24", store.policyCalls)
	}
	if len(observer.events) != 1 || observer.events[0].SubscriberMutationVersion != 9 {
		t.Fatalf("UpdateInfo observer events = %+v, want version 9", observer.events)
	}

	// Member attribute update maps actor_kind_immutable & member_not_found.
	store.nextResult = metadb.AgentGroupMutationResult{Status: metadb.AgentGroupStatusActorKindImmutable}
	if err := app.UpdateAgentGroupMemberAttributes(context.Background(), AgentGroupMemberAttrUpdateCommand{
		ChannelID:   "m1",
		ChannelType: ChannelTypeAgentGroup,
		Updates:     []AgentGroupMemberAttrUpdate{{UID: "agent:1", ActorKind: "human", WakeMode: "always"}},
	}); !errors.Is(err, ErrAgentGroupActorKindImmutable) {
		t.Fatalf("UpdateAgentGroupMemberAttributes(actor_kind conflict) err = %v, want ErrAgentGroupActorKindImmutable", err)
	}

	store.nextResult = metadb.AgentGroupMutationResult{Status: metadb.AgentGroupStatusMemberNotFound}
	if err := app.UpdateAgentGroupMemberAttributes(context.Background(), AgentGroupMemberAttrUpdateCommand{
		ChannelID:   "m1",
		ChannelType: ChannelTypeAgentGroup,
		Updates:     []AgentGroupMemberAttrUpdate{{UID: "missing", ReadOnly: boolPtr(true)}},
	}); !errors.Is(err, ErrAgentGroupMemberNotFound) {
		t.Fatalf("UpdateAgentGroupMemberAttributes(missing) err = %v, want ErrAgentGroupMemberNotFound", err)
	}
}
