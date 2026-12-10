package message

import (
	"context"
	"fmt"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

type contractPermBatchStore struct {
	facts map[PermissionRead]PermissionReadResult
}

func (s *contractPermBatchStore) ReadPermissionsBatch(_ context.Context, reads []PermissionRead) []PermissionReadResult {
	out := make([]PermissionReadResult, len(reads))
	for i, r := range reads {
		if res, ok := s.facts[r]; ok {
			out[i] = res
			continue
		}
		switch r.Kind {
		case PermissionReadUserSendPolicy:
			out[i] = PermissionReadResult{Found: true, UserPolicy: metadb.SendBanResult{Status: "ok"}}
		case PermissionReadChannel:
			out[i] = PermissionReadResult{
				Found: true,
				Channel: metadb.Channel{
					ChannelID:                r.ChannelID,
					ChannelType:              r.ChannelType,
					DirectoryProjectionState: metadb.DirectoryProjectionReady,
				},
				PersonDirectoryFence: metadb.PersonDirectoryAppendFence{
					ChannelEpoch:        2,
					LeaderEpoch:         3,
					RouteGeneration:     4,
					DirectoryGeneration: 5,
				},
			}
		case PermissionReadSubscriberContains:
			// Member in ordinary group, not in deny list.
			if len(r.ChannelID) > 0 && r.ChannelID[0] != '_' {
				out[i] = PermissionReadResult{Found: true, Value: true}
			} else {
				out[i] = PermissionReadResult{Found: false, Value: false}
			}
		case PermissionReadSubscriberHasAny:
			out[i] = PermissionReadResult{Found: false, Value: false}
		case PermissionReadAgentGroupMember:
			out[i] = PermissionReadResult{
				Found: true,
				AgentMember: metadb.AgentGroupMember{
					ChannelID:   r.ChannelID,
					ChannelType: r.ChannelType,
					UID:         r.UID,
					ActorKind:   0,
					ReadOnly:    false,
				},
			}
		}
	}
	return out
}

func TestCheckSendPermissionsBatchSmallAndLargeFactPlans(t *testing.T) {
	t.Parallel()

	app := New(Options{
		PermissionBatchStore: &contractPermBatchStore{},
	})

	// 1. Small single-item plan (<= 8 facts): person channel preserves PersonDirectoryFence.
	personItem := SendBatchItem{
		Context: context.Background(),
		Command: SendCommand{
			FromUID:                "u1",
			ChannelID:              "u2",
			ChannelType:            channelTypePerson,
			NormalizePersonChannel: true,
			Payload:                []byte("hi"),
		},
	}
	singleOut := app.checkSendPermissionsBatch(
		context.Background(),
		[]SendBatchItem{personItem},
		[]sendBatchPermissionGroup{{representative: 0, indexes: []int{0}}},
		[]int{0},
	)
	if len(singleOut) != 1 || singleOut[0].err != nil || singleOut[0].reason != ReasonSuccess {
		t.Fatalf("unexpected single person outcome: %+v", singleOut)
	}
	if !singleOut[0].hasPersonDirectoryFact || !singleOut[0].personDirectoryFactVal.PersonDirectoryFence.Valid() {
		t.Fatalf("expected valid personDirectoryFact, got has=%v fact=%+v", singleOut[0].hasPersonDirectoryFact, singleOut[0].personDirectoryFactVal)
	}

	// 2. Large multi-group plan (> 8 facts): exercises map fallback across mixed group + agent-group channels.
	const nGroups = 12
	items := make([]SendBatchItem, nGroups)
	groups := make([]sendBatchPermissionGroup, nGroups)
	indexes := make([]int, nGroups)
	for i := 0; i < nGroups; i++ {
		ct := channelTypeGroup
		if i%3 == 0 {
			ct = channelTypeAgentGroup
		}
		items[i] = SendBatchItem{
			Context: context.Background(),
			Command: SendCommand{
				FromUID:     fmt.Sprintf("u-%d", i),
				ChannelID:   fmt.Sprintf("ch-%d", i),
				ChannelType: ct,
				Payload:     []byte("msg"),
			},
		}
		groups[i] = sendBatchPermissionGroup{representative: i, indexes: []int{i}}
		indexes[i] = i
	}
	multiOut := app.checkSendPermissionsBatch(context.Background(), items, groups, indexes)
	if len(multiOut) != nGroups {
		t.Fatalf("len(multiOut)=%d want %d", len(multiOut), nGroups)
	}
	for i, o := range multiOut {
		if o.err != nil || o.reason != ReasonSuccess {
			t.Fatalf("group %d failed: %+v", i, o)
		}
	}
}
