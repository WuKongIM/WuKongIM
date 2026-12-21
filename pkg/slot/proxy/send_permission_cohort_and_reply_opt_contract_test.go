package proxy

import (
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// TestSendPermissionCohortInlineMembersAndReplyInternOptContract defines all
// failure modes for:
//  1. assignSendPermissionMemberLocked adding up to sendPermissionCohortMaxCalls
//     (64) members onto a pooled sendPermissionCohort incurs 0 heap allocs.
//  2. decodeSendPermissionReplyJSONInto interns warm repeated Channel.ChannelID
//     and Group.Status without allocating a per-reply string(d.strBuf) arena
//     (0 allocs/op in steady state), while preserving exact values for cold
//     and escaped strings.
func TestSendPermissionCohortInlineMembersAndReplyInternOptContract(t *testing.T) {
	// 1. Cohort inline members must absorb up to sendPermissionCohortMaxCalls (64) with 0 allocs.
	store := &Store{}
	members := make([]sendPermissionCohortMember, sendPermissionCohortMaxCalls)
	// Warm one cohort in pool.
	c0 := store.newSendPermissionCohortLocked(time.Time{})
	store.permissionCohortWG.Done()
	delete(store.permissionCohorts, c0)
	c0.cancel()
	store.recycleSendPermissionCohortLocked(c0)

	allocsCohort := testing.AllocsPerRun(50, func() {
		c := store.newSendPermissionCohortLocked(time.Time{})
		for i := range members {
			store.assignSendPermissionMemberLocked(c, &members[i])
		}
		store.permissionCohortWG.Done()
		delete(store.permissionCohorts, c)
		c.members = nil
		c.cancel()
		store.recycleSendPermissionCohortLocked(c)
	})
	if allocsCohort > 0 {
		t.Fatalf("assignSendPermissionMemberLocked(64 members) allocs/op = %.2f, want 0", allocsCohort)
	}

	// 2. decodeSendPermissionReplyJSONInto must achieve 0 allocs/op on warm replies.
	reply := sendPermissionReply{
		Format: 2,
		Groups: []sendPermissionGroupReply{
			{
				Fence:  SendPermissionFence{SlotID: 1, LeaderNodeID: 1, LeaderTerm: 2, ConfigEpoch: 3},
				Status: "ok",
				Results: []sendPermissionValue{
					{
						Index: 0,
						Kind:  PermissionMetadataReadChannel,
						Fact: metadb.PermissionFact{
							Found: true,
							Channel: metadb.Channel{
								ChannelID:   "g-perm-reply-hot-001",
								ChannelType: 2,
							},
						},
					},
					{
						Index: 1,
						Kind:  PermissionMetadataReadUserSendPolicy,
						Fact: metadb.PermissionFact{
							Found: true,
							UserPolicy: metadb.SendBanResult{
								Status:  "ok",
								SendBan: 0,
							},
						},
					},
				},
			},
		},
	}
	raw, err := encodeSendPermissionReplyJSON(reply)
	if err != nil {
		t.Fatalf("encodeSendPermissionReplyJSON: %v", err)
	}

	var (
		out       sendPermissionReply
		groupsDst = make([]sendPermissionGroupReply, 0, 8)
		valuesDst = make([]sendPermissionValue, 0, 16)
	)
	// Warm 2-hit interner + decoder pools.
	for i := 0; i < 4; i++ {
		groupsDst, valuesDst, err = decodeSendPermissionReplyJSONInto(raw, &out, groupsDst, valuesDst)
		if err != nil {
			t.Fatalf("warmup decodeSendPermissionReplyJSONInto: %v", err)
		}
	}
	if len(out.Groups) != 1 || out.Groups[0].Status != "ok" || len(out.Groups[0].Results) != 2 ||
		out.Groups[0].Results[0].Fact.Channel.ChannelID != "g-perm-reply-hot-001" ||
		out.Groups[0].Results[1].Fact.UserPolicy.Status != "ok" {
		t.Fatalf("decoded warm reply mismatch: %+v", out)
	}

	allocsReply := testing.AllocsPerRun(200, func() {
		var decErr error
		groupsDst, valuesDst, decErr = decodeSendPermissionReplyJSONInto(raw, &out, groupsDst, valuesDst)
		if decErr != nil {
			t.Fatalf("decodeSendPermissionReplyJSONInto: %v", decErr)
		}
	})
	if allocsReply > 0 {
		t.Fatalf("warm decodeSendPermissionReplyJSONInto allocs/op = %.2f, want 0", allocsReply)
	}

	// Verify cold / escaped ChannelID decodes identically without aliasing raw.
	coldReply := sendPermissionReply{
		Format: 2,
		Groups: []sendPermissionGroupReply{{
			Fence:  SendPermissionFence{SlotID: 2, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1},
			Status: "ok",
			Results: []sendPermissionValue{{
				Index: 0,
				Kind:  PermissionMetadataReadChannel,
				Fact: metadb.PermissionFact{
					Found:   true,
					Channel: metadb.Channel{ChannelID: "cold\"escaped\\chan-99999", ChannelType: 2},
				},
			}},
		}},
	}
	coldRaw, err := encodeSendPermissionReplyJSON(coldReply)
	if err != nil {
		t.Fatalf("encode cold reply: %v", err)
	}
	_, _, err = decodeSendPermissionReplyJSONInto(coldRaw, &out, groupsDst, valuesDst)
	if err != nil {
		t.Fatalf("decode cold reply: %v", err)
	}
	gotID := out.Groups[0].Results[0].Fact.Channel.ChannelID
	for i := range coldRaw {
		coldRaw[i] = 'X'
	}
	if gotID != "cold\"escaped\\chan-99999" {
		t.Fatalf("cold escaped ChannelID = %q, want unaliased original", gotID)
	}
}
