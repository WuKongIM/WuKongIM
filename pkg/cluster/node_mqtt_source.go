package cluster

import (
	"context"
	"errors"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	slotproxy "github.com/WuKongIM/WuKongIM/pkg/slot/proxy"
)

// EnsureChannelMQTTSource routes source protection through the hosted Channel
// service. Foreground admission and the exact caller fences remain mandatory.
func (n *Node) EnsureChannelMQTTSource(ctx context.Context, req ch.MQTTSourceRequest) (ch.MQTTSourceSnapshot, error) {
	if err := ctxErr(ctx); err != nil {
		return ch.MQTTSourceSnapshot{}, err
	}
	if err := n.ensureForeground(); err != nil {
		return ch.MQTTSourceSnapshot{}, err
	}
	if n.channels == nil {
		return ch.MQTTSourceSnapshot{}, ErrNotStarted
	}
	activator, ok := n.channels.(ch.MQTTSourceActivator)
	if !ok {
		return ch.MQTTSourceSnapshot{}, ch.ErrInvalidConfig
	}
	return activator.EnsureMQTTSource(ctx, req)
}

// GetChannelRuntimeMetaFresh returns one bounded, freshly confirmed Slot read.
// A discarded stale-route result permits one fresh read within the same context.
func (n *Node) GetChannelRuntimeMetaFresh(ctx context.Context, id string, typ int64) (metadb.ChannelRuntimeMeta, error) {
	return n.getChannelRuntimeMetaFresh(ctx, id, typ, false)
}

// GetChannelRuntimeMetaFreshReadOnly performs the same bounded, freshly
// confirmed Slot read while allowing local leader cache hits to borrow
// immutable Replicas/ISR slices without cloning. Callers must not mutate the
// returned slices.
func (n *Node) GetChannelRuntimeMetaFreshReadOnly(ctx context.Context, id string, typ int64) (metadb.ChannelRuntimeMeta, error) {
	return n.getChannelRuntimeMetaFresh(ctx, id, typ, true)
}

func (n *Node) getChannelRuntimeMetaFresh(ctx context.Context, id string, typ int64, readOnly bool) (metadb.ChannelRuntimeMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := withBoundedTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return metadb.ChannelRuntimeMeta{}, err
	}
	s, err := n.mqttMetadataStore()
	if err != nil {
		return metadb.ChannelRuntimeMeta{}, err
	}
	var meta metadb.ChannelRuntimeMeta
	if readOnly {
		meta, err = s.GetChannelRuntimeMetaFreshReadOnly(ctx, id, typ)
	} else {
		meta, err = s.GetChannelRuntimeMetaFresh(ctx, id, typ)
	}
	if !errors.Is(err, slotproxy.ErrReadStaleRoute) {
		return meta, err
	}
	if err := ctx.Err(); err != nil {
		return metadb.ChannelRuntimeMeta{}, err
	}
	s, err = n.mqttMetadataStore()
	if err != nil {
		return metadb.ChannelRuntimeMeta{}, err
	}
	if readOnly {
		return s.GetChannelRuntimeMetaFreshReadOnly(ctx, id, typ)
	}
	return s.GetChannelRuntimeMetaFresh(ctx, id, typ)
}

func (s defaultChannelRuntimeMetaStore) GetChannelRuntimeMetaFresh(ctx context.Context, id string, typ int64) (metadb.ChannelRuntimeMeta, error) {
	if s.node == nil {
		return metadb.ChannelRuntimeMeta{}, ErrNotStarted
	}
	return s.node.GetChannelRuntimeMetaFresh(ctx, id, typ)
}

func (s defaultChannelRuntimeMetaStore) GetChannelRuntimeMetaFreshReadOnly(ctx context.Context, id string, typ int64) (metadb.ChannelRuntimeMeta, error) {
	if s.node == nil {
		return metadb.ChannelRuntimeMeta{}, ErrNotStarted
	}
	return s.node.GetChannelRuntimeMetaFreshReadOnly(ctx, id, typ)
}
