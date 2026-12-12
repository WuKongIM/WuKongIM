package service

import (
	"context"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/reactor"
)

func (c *cluster) ApplyMeta(meta ch.Meta) error {
	return c.applyMeta(context.Background(), meta)
}

// ApplyMetaContext applies authoritative metadata while letting request-owned
// cold reads bound quorum recovery and store activation.
func (c *cluster) ApplyMetaContext(ctx context.Context, meta ch.Meta) error {
	return c.applyMeta(ctx, meta)
}

func (c *cluster) applyMeta(ctx context.Context, meta ch.Meta) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if meta.Key == "" {
		meta.Key = ch.ChannelKeyForID(meta.ID)
	}
	pooledFuture := c.group.AcquireFuture()
	future, err := c.group.Submit(ctx, meta.Key, reactor.Event{Kind: reactor.EventApplyMeta, Key: meta.Key, Meta: meta, Future: pooledFuture})
	if err != nil {
		c.group.ReleaseFuture(pooledFuture)
		return err
	}
	_, err, completed := future.AwaitStatus(ctx)
	if completed {
		c.group.ReleaseFuture(future)
	}
	return err
}
