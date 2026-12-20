package cluster

import (
	"context"
	"errors"
	"fmt"

	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/cluster"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/propose"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// ChannelAppendAuthorityNode is the narrow cluster surface needed to resolve channel append authorities.
type ChannelAppendAuthorityNode interface {
	// NodeID returns the local cluster node id.
	NodeID() uint64
	// ResolveChannelAppendAuthority resolves the channel append authority.
	ResolveChannelAppendAuthority(context.Context, channelruntime.ChannelID) (channelruntime.Meta, error)
	// GetChannelMetadataAuthoritative reads recipient metadata from the current Slot leader.
	GetChannelMetadataAuthoritative(context.Context, string, int64) (metadb.Channel, error)
}

// channelAppendAuthorityInvalidator invalidates one exact append-authority
// version without evicting a concurrently installed newer route.
type channelAppendAuthorityInvalidator interface {
	// InvalidateChannelAppendAuthority invalidates the matching leader and
	// generation fences for id.
	InvalidateChannelAppendAuthority(channelruntime.ChannelID, uint64, uint64, uint64, uint64)
}

// ChannelAppendRemoteForwarder forwards sends to a remote channel authority.
type ChannelAppendRemoteForwarder interface {
	// ForwardSendBatch forwards items to the resolved channel authority target.
	ForwardSendBatch(context.Context, channelappend.AuthorityTarget, []channelappend.SendBatchItem) []channelappend.SendBatchItemResult
}

// ChannelAppendClient adapts cluster channel authority resolution to channelappend ports.
type ChannelAppendClient struct {
	node     ChannelAppendAuthorityNode
	remote   ChannelAppendRemoteForwarder
	metadata *ChannelAppendMetadataCache
}

var _ channelappend.AuthorityResolver = (*ChannelAppendClient)(nil)
var _ channelappend.AuthorityInvalidator = (*ChannelAppendClient)(nil)
var _ channelappend.RemoteForwarder = (*ChannelAppendClient)(nil)

// NewChannelAppendClient creates a cluster-backed channel append client.
func NewChannelAppendClient(node ChannelAppendAuthorityNode, remote ChannelAppendRemoteForwarder, metadata *ChannelAppendMetadataCache) *ChannelAppendClient {
	return &ChannelAppendClient{node: node, remote: remote, metadata: metadata}
}

// resolveRuntimeAuthority maps cached/fresh cluster runtime metadata to an
// AuthorityTarget without reading mutable channel recipient metadata.
func (c *ChannelAppendClient) resolveRuntimeAuthority(ctx context.Context, id channelappend.ChannelID) (channelappend.AuthorityTarget, error) {
	if err := contextError(ctx); err != nil {
		return channelappend.AuthorityTarget{}, err
	}
	if c == nil || c.node == nil {
		return channelappend.AuthorityTarget{}, channelappend.ErrRouteNotReady
	}
	var (
		meta channelruntime.Meta
		err  error
	)
	if ro, ok := c.node.(interface {
		ResolveChannelAppendAuthorityReadOnly(context.Context, channelruntime.ChannelID) (channelruntime.Meta, error)
	}); ok {
		meta, err = ro.ResolveChannelAppendAuthorityReadOnly(ctx, channelruntime.ChannelID{ID: id.ID, Type: id.Type})
	} else {
		meta, err = c.node.ResolveChannelAppendAuthority(ctx, channelruntime.ChannelID{ID: id.ID, Type: id.Type})
	}
	if err != nil {
		return channelappend.AuthorityTarget{}, mapChannelAppendRouteError(err)
	}
	target := channelAppendTargetFromMeta(meta)
	if target.LeaderNodeID == 0 {
		return channelappend.AuthorityTarget{}, fmt.Errorf("%w: channel leader is unknown", channelappend.ErrRouteNotReady)
	}
	if target.ChannelID != id {
		return channelappend.AuthorityTarget{}, channelappend.ErrStaleRoute
	}
	return target, nil
}

// ResolveAppendAuthorityWithMetadata resolves runtime append authority and
// applies freshly observed authoritative mutable channel metadata from the same
// SEND's permission check, skipping a redundant Slot channel-metadata RPC.
func (c *ChannelAppendClient) ResolveAppendAuthorityWithMetadata(ctx context.Context, id channelappend.ChannelID, meta channelappend.AuthoritativeChannelMetadata) (channelappend.AuthorityTarget, error) {
	if !meta.Valid || meta.ChannelID != id {
		return c.ResolveAppendAuthority(ctx, id)
	}
	target, err := c.resolveRuntimeAuthority(ctx, id)
	if err != nil {
		return channelappend.AuthorityTarget{}, err
	}
	target.Large = meta.Large
	target.SubscriberMutationVersion = meta.SubscriberMutationVersion
	return target, nil
}

// ResolveAppendAuthority maps channel runtime metadata to a channelappend authority target.
func (c *ChannelAppendClient) ResolveAppendAuthority(ctx context.Context, id channelappend.ChannelID) (channelappend.AuthorityTarget, error) {
	target, err := c.resolveRuntimeAuthority(ctx, id)
	if err != nil {
		return channelappend.AuthorityTarget{}, err
	}
	// Person recipients are fixed by the canonical channel identity. Mutable
	// membership must read the current durable version on every routed batch:
	// API observers update only their own node, so a cache hit elsewhere can
	// keep delivering to removed members indefinitely. The versioned recipient
	// snapshot still avoids rereading subscriber pages when membership is stable.
	person := id.Type == personAppendMetadataChannelType
	var cacheGeneration uint64
	if person {
		if metadata, ok := c.metadata.Lookup(id); ok {
			applyChannelAppendMetadata(&target, metadata)
			return target, nil
		}
		cacheGeneration = c.metadata.Generation()
	}
	channel, err := c.node.GetChannelMetadataAuthoritative(ctx, id.ID, int64(id.Type))
	if err != nil && !errors.Is(err, metadb.ErrNotFound) {
		return channelappend.AuthorityTarget{}, mapChannelAppendRouteError(err)
	}
	if err == nil {
		metadata := ChannelAppendMetadata{
			Large:                     channel.Large != 0,
			SubscriberMutationVersion: channel.SubscriberMutationVersion,
			DirectoryProjectionState:  channel.DirectoryProjectionState,
		}
		applyChannelAppendMetadata(&target, metadata)
		if person {
			c.metadata.StoreIfGeneration(id, metadata, cacheGeneration)
		}
	}
	return target, nil
}

// InvalidateAppendAuthority removes only the failed authority version cached by
// the hosted Channel service. Concurrently installed newer metadata remains cached.
func (c *ChannelAppendClient) InvalidateAppendAuthority(id channelappend.ChannelID, target channelappend.AuthorityTarget) {
	if c == nil || c.node == nil {
		return
	}
	invalidator, ok := c.node.(channelAppendAuthorityInvalidator)
	if !ok {
		return
	}
	invalidator.InvalidateChannelAppendAuthority(
		channelruntime.ChannelID{ID: id.ID, Type: id.Type},
		target.LeaderNodeID,
		target.Epoch,
		target.LeaderEpoch,
		target.RouteGeneration,
	)
}

func applyChannelAppendMetadata(target *channelappend.AuthorityTarget, metadata ChannelAppendMetadata) {
	target.Large = metadata.Large
	target.SubscriberMutationVersion = metadata.SubscriberMutationVersion
}

type singleChannelAppendRemote interface {
	ForwardSendOne(context.Context, channelappend.AuthorityTarget, channelappend.SendBatchItem) channelappend.SendBatchItemResult
}

// ForwardSendBatch forwards items to a remote channel authority without interpreting results.
func (c *ChannelAppendClient) ForwardSendBatch(ctx context.Context, target channelappend.AuthorityTarget, items []channelappend.SendBatchItem) []channelappend.SendBatchItemResult {
	if err := contextError(ctx); err != nil {
		return channelAppendClusterErrors(len(items), err)
	}
	if c == nil || c.remote == nil {
		return channelAppendClusterErrors(len(items), channelappend.ErrRouteNotReady)
	}
	return c.remote.ForwardSendBatch(ctx, target, items)
}

// ForwardSendOne forwards a single SEND item to a remote channel authority
// without allocating temporary request/result slices when supported by remote.
func (c *ChannelAppendClient) ForwardSendOne(ctx context.Context, target channelappend.AuthorityTarget, item channelappend.SendBatchItem) channelappend.SendBatchItemResult {
	if err := contextError(ctx); err != nil {
		return channelappend.SendBatchItemResult{Err: err}
	}
	if c == nil || c.remote == nil {
		return channelappend.SendBatchItemResult{Err: channelappend.ErrRouteNotReady}
	}
	if single, ok := c.remote.(singleChannelAppendRemote); ok {
		return single.ForwardSendOne(ctx, target, item)
	}
	results := c.remote.ForwardSendBatch(ctx, target, []channelappend.SendBatchItem{item})
	if len(results) != 1 {
		return channelappend.SendBatchItemResult{Err: channelappend.ErrAppendResultMissing}
	}
	return results[0]
}

func channelAppendTargetFromMeta(meta channelruntime.Meta) channelappend.AuthorityTarget {
	return channelappend.AuthorityTarget{
		ChannelID:       channelappend.ChannelID{ID: meta.ID.ID, Type: meta.ID.Type},
		ChannelKey:      string(meta.Key),
		LeaderNodeID:    uint64(meta.Leader),
		Epoch:           meta.Epoch,
		LeaderEpoch:     meta.LeaderEpoch,
		RouteGeneration: meta.RouteGeneration,
		WriteFenced:     meta.WriteFence.Set(),
	}
}

func channelAppendClusterErrors(n int, err error) []channelappend.SendBatchItemResult {
	results := make([]channelappend.SendBatchItemResult, n)
	for i := range results {
		results[i].Err = err
	}
	return results
}

func mapChannelAppendRouteError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case appendErrorMatches(err, channelruntime.ErrNotLeader), appendErrorMatches(err, propose.ErrNotLeader), errors.Is(err, cluster.ErrNotLeader):
		return fmt.Errorf("%w: %w", channelappend.ErrNotChannelAuthority, err)
	case appendErrorMatches(err, channelruntime.ErrStaleMeta):
		return fmt.Errorf("%w: %w", channelappend.ErrStaleRoute, err)
	case appendErrorMatches(err, channelruntime.ErrNotReady),
		appendErrorIsChannelPlacementUnavailable(err),
		errors.Is(err, cluster.ErrRouteNotReady),
		errors.Is(err, cluster.ErrNoSlotLeader),
		errors.Is(err, cluster.ErrNotStarted),
		errors.Is(err, cluster.ErrStopping):
		return fmt.Errorf("%w: %w", channelappend.ErrRouteNotReady, err)
	default:
		return err
	}
}
