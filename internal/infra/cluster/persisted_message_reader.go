package cluster

import (
	"context"

	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	pkgcluster "github.com/WuKongIM/WuKongIM/pkg/cluster"
	clusterchannels "github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

// PersistedMessageReadNode exposes authority-routed disk reads without runtime activation.
type PersistedMessageReadNode interface {
	ReadChannelPersistedBatch(context.Context, []clusterchannels.CommittedRead) ([]clusterchannels.CommittedReadResult, error)
}

// PersistedMessageReader supplies record scans exclusively for conversation previews.
type PersistedMessageReader struct{ node PersistedMessageReadNode }

func NewPersistedMessageReader(node PersistedMessageReadNode) *PersistedMessageReader {
	return &PersistedMessageReader{node: node}
}

// ReadPersistedMessages preserves byte-limited continuation and all item failures.
func (r *PersistedMessageReader) ReadPersistedMessages(ctx context.Context, queries []message.MessageScanQuery) ([]message.MessageScanResult, error) {
	if r == nil || r.node == nil {
		return nil, message.ErrMessageReaderRequired
	}
	lease := readpool.FromContext(ctx)
	reads := messageScanReadsWithLease(queries, lease)
	batch, err := r.node.ReadChannelPersistedBatch(ctx, reads)
	if err != nil {
		return nil, mapAppendError(err)
	}
	if len(batch) != len(reads) {
		return nil, message.ErrSyncBatchResultMismatch
	}
	_, ownedNode := r.node.(*pkgcluster.Node)
	results := infraMsgScanResultSlicePool.MakeLen(lease, len(batch))
	totalMsgs := 0
	for i := range batch {
		if batch[i].Err == nil {
			totalMsgs += len(batch[i].Read.Messages)
		}
	}
	var msgSlab []message.SyncedMessage
	if totalMsgs > 0 {
		msgSlab = infraSyncedMsgSlicePool.MakeLen(lease, totalMsgs)
	}
	slabPos := 0
	for i, item := range batch {
		results[i].Err = mapAppendError(item.Err)
		if item.Err != nil {
			continue
		}
		n := len(item.Read.Messages)
		if n == 0 {
			results[i].Messages = []message.SyncedMessage{}
		} else {
			dst := msgSlab[slabPos : slabPos+n : slabPos+n]
			slabPos += n
			if ownedNode {
				copyOwnedMessagesFromChannel(dst, item.Read.Messages)
			} else {
				copyCommittedMessagesFromChannel(dst, item.Read.Messages)
			}
			results[i].Messages = dst
		}
		// A short byte-limited scan is not proof that the requested range ended.
		if n > 0 {
			q := queries[i]
			if q.Reverse {
				results[i].HasMore = item.Read.NextSeq >= max(uint64(1), q.MinSeq)
			} else {
				results[i].HasMore = item.Read.NextSeq > 0 && (q.MaxSeq == 0 || item.Read.NextSeq <= q.MaxSeq)
			}
		}
	}
	return results, nil
}
