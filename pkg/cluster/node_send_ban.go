package cluster

import (
	"context"
	"fmt"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/proxy"
)

// SendPermissionRoutes projects owned rows from one immutable publication without
// copying peer lists. Local epochs remain receiver-only; the RPC carries Slot
// authority and the origin's diagnostic revision.
func (n *Node) SendPermissionRoutes(keys []string) []proxy.SendPermissionRoute {
	if len(keys) == 0 {
		return []proxy.SendPermissionRoute{}
	}
	return n.SendPermissionRoutesInto(make([]proxy.SendPermissionRoute, len(keys)), keys)
}

// SendPermissionRoutesInto projects owned rows directly into dst (reusing dst
// when cap(dst) >= len(keys)) without allocating an intermediate route slice.
func (n *Node) SendPermissionRoutesInto(dst []proxy.SendPermissionRoute, keys []string) []proxy.SendPermissionRoute {
	var out []proxy.SendPermissionRoute
	if cap(dst) >= len(keys) {
		out = dst[:len(keys)]
	} else {
		out = make([]proxy.SendPermissionRoute, len(keys))
	}
	if len(keys) == 0 {
		return out
	}
	if err := n.ensureForeground(); err != nil {
		for i := range out {
			out[i] = proxy.SendPermissionRoute{Err: err}
		}
		return out
	}
	view := n.loadRouteAuthorityReadView()
	if view == nil || view.table == nil {
		err := mapRouteError(routing.ErrRouteNotReady)
		for i := range out {
			out[i] = proxy.SendPermissionRoute{Err: err}
		}
		return out
	}
	epochs := view.epochs
	for i, key := range keys {
		a, hashSlot, err := view.table.RouteAuthorityKey(key)
		if err != nil {
			out[i] = proxy.SendPermissionRoute{
				Err: mapRouteError(fmt.Errorf("route authority key index=%d key=%q hashSlot=%d: %w", i, key, hashSlot, err)),
			}
			continue
		}
		var localEpoch uint64
		if int(a.HashSlot) < len(epochs) {
			localEpoch = epochs[a.HashSlot]
		}
		out[i] = proxy.SendPermissionRoute{
			HashSlot:            a.HashSlot,
			LocalAuthorityEpoch: localEpoch,
			Fence: proxy.SendPermissionFence{
				SlotID:        uint64(a.SlotID),
				LeaderNodeID:  a.LeaderNodeID,
				LeaderTerm:    a.LeaderTerm,
				ConfigEpoch:   a.ConfigEpoch,
				RouteRevision: a.RouteRevision,
			},
		}
	}
	return out
}

// SetSendBanMetadata changes exactly one entity through the Slot apply path.
func (n *Node) SetSendBanMetadata(ctx context.Context, q metadb.SendBanMutation) (metadb.SendBanResult, error) {
	if err := n.ensureForeground(); err != nil {
		return metadb.SendBanResult{}, err
	}
	if n.defaultSlotProxy == nil {
		return metadb.SendBanResult{}, ErrNotStarted
	}
	return n.defaultSlotProxy.ApplySendBan(ctx, q)
}

// ReadSendPermissionMetadataBatch uses fresh Slot barriers and node envelopes.
func (n *Node) ReadSendPermissionMetadataBatch(ctx context.Context, q []proxy.PermissionMetadataRead) []proxy.PermissionMetadataReadResult {
	return n.ReadSendPermissionMetadataBatchInto(ctx, q, nil)
}

// ReadSendPermissionMetadataBatchInto uses fresh Slot barriers and node envelopes,
// reusing dst when it has sufficient capacity.
func (n *Node) ReadSendPermissionMetadataBatchInto(ctx context.Context, q []proxy.PermissionMetadataRead, dst []proxy.PermissionMetadataReadResult) []proxy.PermissionMetadataReadResult {
	if err := n.ensureForeground(); err != nil {
		var out []proxy.PermissionMetadataReadResult
		if cap(dst) >= len(q) {
			out = dst[:len(q)]
			clear(out)
		} else {
			out = make([]proxy.PermissionMetadataReadResult, len(q))
		}
		for i := range out {
			out[i].Err = err
		}
		return out
	}
	if n.defaultSlotProxy == nil {
		var out []proxy.PermissionMetadataReadResult
		if cap(dst) >= len(q) {
			out = dst[:len(q)]
			clear(out)
		} else {
			out = make([]proxy.PermissionMetadataReadResult, len(q))
		}
		for i := range out {
			out[i].Err = ErrNotStarted
		}
		return out
	}
	return n.defaultSlotProxy.ReadSendPermissionMetadataBatchInto(ctx, q, dst)
}

// readSendPermissionMetadataBatchDirect executes an already-batched fresh Slot
// read directly without entering the gateway send-permission cohort window.
func (n *Node) readSendPermissionMetadataBatchDirect(ctx context.Context, q []proxy.PermissionMetadataRead) []proxy.PermissionMetadataReadResult {
	if err := n.ensureForeground(); err != nil {
		out := make([]proxy.PermissionMetadataReadResult, len(q))
		for i := range out {
			out[i].Err = err
		}
		return out
	}
	if n.defaultSlotProxy == nil {
		out := make([]proxy.PermissionMetadataReadResult, len(q))
		for i := range out {
			out[i].Err = ErrNotStarted
		}
		return out
	}
	return n.defaultSlotProxy.ReadSendPermissionMetadataBatchDirect(ctx, q)
}

// UpdateChannelInfoMetadata applies business flags without overwriting policy.
func (n *Node) UpdateChannelInfoMetadata(ctx context.Context, q metadb.ChannelInfoMutation) (metadb.SendBanResult, error) {
	if err := n.ensureForeground(); err != nil {
		return metadb.SendBanResult{}, err
	}
	if n.defaultSlotProxy == nil {
		return metadb.SendBanResult{}, ErrNotStarted
	}
	return n.defaultSlotProxy.UpdateChannelInfo(ctx, q)
}

// AcquireSendPermissionRead holds maintenance admission through the barrier,
// pinned snapshot and final fence validation, so restore cannot cut between them.
func (n *Node) AcquireSendPermissionRead(ctx context.Context) (func(), error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if err := n.ensureForeground(); err != nil {
		return nil, err
	}
	return n.acquireWriteAdmission()
}
