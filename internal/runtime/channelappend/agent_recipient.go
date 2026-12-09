package channelappend

import (
	"context"

	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

func (p commitPorts) observeDeliveryRecipients(scope, outcome string, count int) {
	if p.agentGroupMetrics != nil && count > 0 {
		p.agentGroupMetrics.ObserveAgentGroupDeliveryRecipients(scope, outcome, count)
	}
}

func (p commitPorts) isAgentGroupSystemUID(uid string) bool {
	return p.systemUIDs != nil && p.systemUIDs.IsSystemUID(uid)
}

// dispatchAgentGroupRecipients enforces Spec §4.2 and §4.3 Selective Wakeup truth tables
// for ChannelTypeAgentGroup (12) and its derived Thread channels (t1/12/...) across both
// ModeDurable and ModeTransient dispatches.
func dispatchAgentGroupRecipients(
	ctx context.Context,
	mode onlinedelivery.Mode,
	target AuthorityTarget,
	parentID string,
	isThread bool,
	event CommittedEnvelope,
	ports commitPorts,
) (recipientDispatchResult, error) {
	if ports.agentGroupStates == nil {
		if isThread {
			return dispatchSubscriberPagesForChannel(ctx, mode, ChannelID{ID: parentID, Type: channelTypeAgentGroup}, event, ports)
		}
		return dispatchSubscriberPages(ctx, mode, event, ports)
	}
	if err := contextErr(ctx); err != nil {
		return recipientDispatchResult{}, withPostCommitFailureDetail(err, PostCommitFailureDetail{Phase: "context"})
	}
	state, err := ports.agentGroupStates.GetAgentGroupStateAuthoritative(ctx, parentID, metadb.ChannelTypeAgentGroup)
	if err != nil {
		return recipientDispatchResult{}, withPostCommitFailureDetail(err, PostCommitFailureDetail{Phase: "agent_group_state"})
	}
	if !state.ChannelExists || len(state.Members) == 0 {
		return recipientDispatchResult{}, nil
	}

	routing, _, _ := publication.DecodeAgentRouting(event.PublicationMetadata)
	isStreamBase := (event.Setting & legacySettingStreamBit) != 0

	scope := "group"
	if isThread {
		scope = "thread"
	}

	memberSet := make(map[string]metadb.AgentGroupMember, len(state.Members))
	for _, m := range state.Members {
		memberSet[m.UID] = m
	}

	senderIsAgent := false
	if event.FromUID != "" && !ports.isAgentGroupSystemUID(event.FromUID) {
		if sender, ok := memberSet[event.FromUID]; ok && sender.ActorKind == metadb.AgentActorKindAgent {
			senderIsAgent = true
		}
	}

	wakeSet := make(map[string]struct{}, len(routing.WakeUIDs))
	skippedNonMember := 0
	for _, uid := range routing.WakeUIDs {
		if _, isMember := memberSet[uid]; !isMember {
			skippedNonMember++
			continue
		}
		wakeSet[uid] = struct{}{}
	}
	ports.observeDeliveryRecipients(scope, "skipped_non_member", skippedNonMember)

	selected := make([]Recipient, 0, len(state.Members))
	skippedTargeted := 0
	skippedSelfAgent := 0

	for _, m := range state.Members {
		// Always exclude agent sender self to eliminate self-wakeup loops.
		if senderIsAgent && m.UID == event.FromUID {
			skippedSelfAgent++
			continue
		}

		if isStreamBase {
			// Spec §4.3 Stage 1: stream base skips all targeted members and all writable thread agents.
			if m.WakeMode != metadb.AgentWakeModeAlways {
				skippedTargeted++
				continue
			}
			if isThread && m.ActorKind == metadb.AgentActorKindAgent && !m.ReadOnly {
				skippedTargeted++
				continue
			}
			selected = append(selected, Recipient{UID: m.UID})
			continue
		}

		// Spec §4.2: ordinary durable or transient message.
		_, targeted := wakeSet[m.UID]
		explicitlyWoken := routing.WakeAll || targeted
		if isThread {
			if m.ActorKind == metadb.AgentActorKindAgent && !m.ReadOnly {
				if !explicitlyWoken {
					skippedTargeted++
					continue
				}
			} else if m.WakeMode == metadb.AgentWakeModeTargeted && !explicitlyWoken {
				skippedTargeted++
				continue
			}
		} else {
			if m.WakeMode == metadb.AgentWakeModeTargeted && !explicitlyWoken {
				skippedTargeted++
				continue
			}
		}
		selected = append(selected, Recipient{UID: m.UID})
	}

	ports.observeDeliveryRecipients(scope, "skipped_self_agent", skippedSelfAgent)
	ports.observeDeliveryRecipients(scope, "skipped_targeted", skippedTargeted)
	ports.observeDeliveryRecipients(scope, "delivered", len(selected))

	if len(selected) == 0 {
		return recipientDispatchResult{}, nil
	}
	_, dispatchErr := dispatchRecipientSetResultForMode(ctx, mode, event, selected, ports)
	return recipientDispatchResult{}, dispatchErr
}
