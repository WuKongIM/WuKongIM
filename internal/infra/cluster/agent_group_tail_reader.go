package cluster

import (
	"context"
	"errors"

	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	clusterchannels "github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const (
	agentGroupTailMaxBytesPerPage = 16 << 20
	agentGroupTailMaxPages        = 8
)

// AgentGroupTailReadNode reads original committed channel records without edit overlays.
type AgentGroupTailReadNode interface {
	ReadChannelOriginalCommittedBatch(context.Context, []clusterchannels.CommittedRead) ([]clusterchannels.CommittedReadResult, error)
}

// AgentGroupTailReader adapts cluster original-committed reverse scans for channelappend
// cold-start and Leader-failover anti-loop guard rebuilds (bounded to <=64 records).
type AgentGroupTailReader struct {
	node AgentGroupTailReadNode
}

var _ channelappend.AgentGroupTailReader = (*AgentGroupTailReader)(nil)

// NewAgentGroupTailReader constructs a bounded AgentGroup tail reader.
func NewAgentGroupTailReader(node AgentGroupTailReadNode) *AgentGroupTailReader {
	return &AgentGroupTailReader{node: node}
}

// ReadAgentGroupCommittedTail reads at most limit recent committed records in descending
// sequence order (newest first) at or below beforeSeq (0 starts from the latest record).
// Missing/empty channels return an empty slice without error.
func (r *AgentGroupTailReader) ReadAgentGroupCommittedTail(ctx context.Context, channelID channelappend.ChannelID, beforeSeq uint64, limit int) ([]channelappend.AgentGroupTailRecord, error) {
	if r == nil || r.node == nil || limit <= 0 {
		return nil, nil
	}
	if limit > int(metadb.AgentGroupMaxPolicyLimit) {
		limit = int(metadb.AgentGroupMaxPolicyLimit)
	}
	target := channelruntime.ChannelID{ID: channelID.ID, Type: channelID.Type}
	fromSeq := maxUint64()
	maxSeq := maxUint64()
	if beforeSeq > 0 {
		fromSeq = beforeSeq
		maxSeq = beforeSeq
	}
	records := make([]channelappend.AgentGroupTailRecord, 0, limit)

	for page := 0; page < agentGroupTailMaxPages && len(records) < limit; page++ {
		remaining := limit - len(records)
		results, err := r.node.ReadChannelOriginalCommittedBatch(ctx, []clusterchannels.CommittedRead{{
			ChannelID: target,
			Request: channelstore.ReadCommittedRequest{
				FromSeq:  fromSeq,
				MinSeq:   1,
				MaxSeq:   maxSeq,
				Limit:    remaining,
				MaxBytes: agentGroupTailMaxBytesPerPage,
				Reverse:  true,
			},
		}})
		if err != nil {
			mapped := mapAppendError(err)
			if errors.Is(mapped, channelappend.ErrChannelNotFound) || errors.Is(err, metadb.ErrNotFound) || errors.Is(err, channelruntime.ErrChannelNotFound) {
				return records, nil
			}
			return nil, mapped
		}
		if len(results) != 1 {
			return nil, channelappend.ErrAppendFailed
		}
		item := results[0]
		if item.Err != nil {
			mapped := mapAppendError(item.Err)
			if errors.Is(mapped, channelappend.ErrChannelNotFound) || errors.Is(item.Err, metadb.ErrNotFound) || errors.Is(item.Err, channelruntime.ErrChannelNotFound) {
				return records, nil
			}
			return nil, mapped
		}
		msgs := item.Read.Messages
		if len(msgs) == 0 {
			break
		}
		// ReadCommitted with Reverse: true returns ascending or descending depending on store; normalize newest-first.
		// Check order and iterate from highest seq to lowest seq.
		if len(msgs) >= 2 && msgs[0].MessageSeq < msgs[len(msgs)-1].MessageSeq {
			for i := len(msgs) - 1; i >= 0 && len(records) < limit; i-- {
				records = append(records, agentGroupTailRecordFromMessage(msgs[i]))
			}
		} else {
			for i := 0; i < len(msgs) && len(records) < limit; i++ {
				records = append(records, agentGroupTailRecordFromMessage(msgs[i]))
			}
		}
		lowestSeq := records[len(records)-1].MessageSeq
		if !item.ContentTruncated || lowestSeq <= 1 {
			break
		}
		fromSeq = lowestSeq - 1
		maxSeq = lowestSeq - 1
	}
	return records, nil
}

func agentGroupTailRecordFromMessage(msg channelruntime.Message) channelappend.AgentGroupTailRecord {
	return channelappend.AgentGroupTailRecord{
		MessageSeq:          msg.MessageSeq,
		FromUID:             msg.FromUID,
		SyncOnce:            msg.SyncOnce,
		NoPersist:           false,
		PublicationMetadata: cloneBytes(msg.PublicationMetadata),
	}
}
