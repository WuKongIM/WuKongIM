package node

import (
	"context"
	"fmt"

	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

type ownedResponseRPCNode interface {
	CallRPCOwned(context.Context, uint64, uint8, []byte) (transport.OwnedBuffer, error)
}

// DeliveryPushRPCServiceID is the cluster RPC service for owner-node delivery batches.
const DeliveryPushRPCServiceID uint8 = clusternet.RPCDeliveryPush

// DeliveryPushBatchRPCServiceID is the optional cluster RPC service for
// coalesced remote owner-node delivery push batches. Older peers without this
// service return clusternet.ErrServiceNotFound and callers fall back to single
// DeliveryPushRPCServiceID calls.
const DeliveryPushBatchRPCServiceID uint8 = clusternet.RPCDeliveryPushBatch

// HandleDeliveryPushRPC handles one encoded delivery push RPC payload.
func (a *Adapter) HandleDeliveryPushRPC(ctx context.Context, payload []byte) ([]byte, error) {
	if canonical := canonicalDeliveryOwnerPush(a); canonical != nil {
		if into, ok := canonical.(OnlineDeliveryOwnerPushInto); ok {
			scratch := deliveryDecodeScratchPool.Get().(*deliveryDecodeScratch)
			defer putDeliveryDecodeScratch(scratch)
			push, err := decodeOnlineDeliveryPushRequestInto(payload, scratch, true, into.SupportsBorrowedPayload())
			if err != nil {
				a.rpcLogger().Warn("delivery push rpc decode failed",
					wklog.Event("internal.access.node.delivery_push_decode_failed"),
					wklog.Int("payloadBytes", len(payload)),
					wklog.Error(err),
				)
				return nil, err
			}
			if err := into.PushOwnerInto(ctx, push, &scratch.result); err != nil {
				a.rpcLogger().Warn("delivery push rpc rejected",
					wklog.Event("internal.access.node.delivery_push_rejected"),
					wklog.Uint64("ownerNodeID", push.OwnerNodeID),
					wklog.ChannelID(push.Event.ChannelID),
					wklog.ChannelType(int64(push.Event.ChannelType)),
					wklog.Uint64("messageID", push.Event.MessageID),
					wklog.MessageSeq(push.Event.MessageSeq),
					wklog.Int("routes", len(push.Routes)),
					wklog.Error(err),
				)
				return encodeOnlineDeliveryPushResponse(rpcStatusRejected, onlinedelivery.OwnerPushResult{})
			}
			return encodeOnlineDeliveryPushResponse(rpcStatusOK, scratch.result)
		}
		push, err := decodeOnlineDeliveryPushRequest(payload)
		if err != nil {
			a.rpcLogger().Warn("delivery push rpc decode failed",
				wklog.Event("internal.access.node.delivery_push_decode_failed"),
				wklog.Int("payloadBytes", len(payload)),
				wklog.Error(err),
			)
			return nil, err
		}
		result, err := canonical.PushOwner(ctx, push)
		if err != nil {
			a.rpcLogger().Warn("delivery push rpc rejected",
				wklog.Event("internal.access.node.delivery_push_rejected"),
				wklog.Uint64("ownerNodeID", push.OwnerNodeID),
				wklog.ChannelID(push.Event.ChannelID),
				wklog.ChannelType(int64(push.Event.ChannelType)),
				wklog.Uint64("messageID", push.Event.MessageID),
				wklog.MessageSeq(push.Event.MessageSeq),
				wklog.Int("routes", len(push.Routes)),
				wklog.Error(err),
			)
			return encodeOnlineDeliveryPushResponse(rpcStatusRejected, onlinedelivery.OwnerPushResult{})
		}
		return encodeOnlineDeliveryPushResponse(rpcStatusOK, result)
	}
	req, err := decodeDeliveryPushRequest(payload)
	if err != nil {
		a.rpcLogger().Warn("delivery push rpc decode failed",
			wklog.Event("internal.access.node.delivery_push_decode_failed"),
			wklog.Int("payloadBytes", len(payload)),
			wklog.Error(err),
		)
		return nil, err
	}
	if a == nil || a.delivery == nil {
		return encodeDeliveryPushResponse(deliveryPushResponse{Status: rpcStatusRejected})
	}
	result, err := a.delivery.Push(ctx, req.Command)
	if err != nil {
		a.rpcLogger().Warn("delivery push rpc rejected",
			wklog.Event("internal.access.node.delivery_push_rejected"),
			wklog.Uint64("ownerNodeID", req.Command.OwnerNodeID),
			wklog.ChannelID(req.Command.Envelope.ChannelID),
			wklog.ChannelType(int64(req.Command.Envelope.ChannelType)),
			wklog.Uint64("messageID", req.Command.Envelope.MessageID),
			wklog.MessageSeq(req.Command.Envelope.MessageSeq),
			wklog.Int("routes", len(req.Command.Routes)),
			wklog.Error(err),
		)
		return encodeDeliveryPushResponse(deliveryPushResponse{Status: rpcStatusRejected})
	}
	return encodeDeliveryPushResponse(deliveryPushResponse{Status: rpcStatusOK, Result: result})
}

// HandleDeliveryPushRPCOwned handles one encoded delivery push RPC payload and
// writes canonical owner-push responses directly into a pooled transport slab.
func (a *Adapter) HandleDeliveryPushRPCOwned(ctx context.Context, payload []byte) (transport.EncodedRPCResponse, []byte, error) {
	if canonical := canonicalDeliveryOwnerPush(a); canonical != nil {
		if into, ok := canonical.(OnlineDeliveryOwnerPushInto); ok {
			scratch := deliveryDecodeScratchPool.Get().(*deliveryDecodeScratch)
			defer putDeliveryDecodeScratch(scratch)
			push, err := decodeOnlineDeliveryPushRequestInto(payload, scratch, true, into.SupportsBorrowedPayload())
			if err != nil {
				a.rpcLogger().Warn("delivery push rpc decode failed",
					wklog.Event("internal.access.node.delivery_push_decode_failed"),
					wklog.Int("payloadBytes", len(payload)),
					wklog.Error(err),
				)
				return transport.EncodedRPCResponse{}, nil, err
			}
			status := rpcStatusOK
			result := onlinedelivery.OwnerPushResult{}
			if err := into.PushOwnerInto(ctx, push, &scratch.result); err != nil {
				a.rpcLogger().Warn("delivery push rpc rejected",
					wklog.Event("internal.access.node.delivery_push_rejected"),
					wklog.Uint64("ownerNodeID", push.OwnerNodeID),
					wklog.ChannelID(push.Event.ChannelID),
					wklog.ChannelType(int64(push.Event.ChannelType)),
					wklog.Uint64("messageID", push.Event.MessageID),
					wklog.MessageSeq(push.Event.MessageSeq),
					wklog.Int("routes", len(push.Routes)),
					wklog.Error(err),
				)
				status = rpcStatusRejected
			} else {
				result = scratch.result
			}
			size := onlineDeliveryPushResponseSize(status, result)
			rb, dst := transport.AcquireRPCResponseBuffer(size)
			encoded := appendOnlineDeliveryPushResponse(dst, status, result)
			if finalized, ok := rb.TryFinalize(encoded); ok {
				return finalized, nil, nil
			}
			rb.Release()
			return transport.EncodedRPCResponse{}, encoded, nil
		}
		push, err := decodeOnlineDeliveryPushRequest(payload)
		if err != nil {
			a.rpcLogger().Warn("delivery push rpc decode failed",
				wklog.Event("internal.access.node.delivery_push_decode_failed"),
				wklog.Int("payloadBytes", len(payload)),
				wklog.Error(err),
			)
			return transport.EncodedRPCResponse{}, nil, err
		}
		result, err := canonical.PushOwner(ctx, push)
		status := rpcStatusOK
		if err != nil {
			a.rpcLogger().Warn("delivery push rpc rejected",
				wklog.Event("internal.access.node.delivery_push_rejected"),
				wklog.Uint64("ownerNodeID", push.OwnerNodeID),
				wklog.ChannelID(push.Event.ChannelID),
				wklog.ChannelType(int64(push.Event.ChannelType)),
				wklog.Uint64("messageID", push.Event.MessageID),
				wklog.MessageSeq(push.Event.MessageSeq),
				wklog.Int("routes", len(push.Routes)),
				wklog.Error(err),
			)
			status = rpcStatusRejected
			result = onlinedelivery.OwnerPushResult{}
		}
		size := onlineDeliveryPushResponseSize(status, result)
		rb, dst := transport.AcquireRPCResponseBuffer(size)
		encoded := appendOnlineDeliveryPushResponse(dst, status, result)
		if finalized, ok := rb.TryFinalize(encoded); ok {
			return finalized, nil, nil
		}
		rb.Release()
		return transport.EncodedRPCResponse{}, encoded, nil
	}
	resp, err := a.HandleDeliveryPushRPC(ctx, payload)
	return transport.EncodedRPCResponse{}, resp, err
}

// HandleDeliveryPushBatchRPC handles one coalesced WKVB1 delivery push batch RPC payload.
func (a *Adapter) HandleDeliveryPushBatchRPC(ctx context.Context, payload []byte) ([]byte, error) {
	scratch := deliveryBatchDecodeScratchPool.Get().(*deliveryBatchDecodeScratch)
	defer putDeliveryBatchDecodeScratch(scratch)
	if err := a.executeDeliveryPushBatchInto(ctx, payload, scratch); err != nil {
		return nil, err
	}
	size := onlineDeliveryPushBatchResponseSize(scratch.outcomes, scratch.retryableRoutes)
	return appendOnlineDeliveryPushBatchResponse(make([]byte, 0, size), scratch.outcomes, scratch.retryableRoutes), nil
}

// HandleDeliveryPushBatchRPCOwned handles one coalesced WKVB1 delivery push
// batch RPC payload and writes the compact WKVb1 response directly into a
// pooled transport response slab.
func (a *Adapter) HandleDeliveryPushBatchRPCOwned(ctx context.Context, payload []byte) (transport.EncodedRPCResponse, []byte, error) {
	scratch := deliveryBatchDecodeScratchPool.Get().(*deliveryBatchDecodeScratch)
	defer putDeliveryBatchDecodeScratch(scratch)
	if err := a.executeDeliveryPushBatchInto(ctx, payload, scratch); err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	size := onlineDeliveryPushBatchResponseSize(scratch.outcomes, scratch.retryableRoutes)
	rb, dst := transport.AcquireRPCResponseBuffer(size)
	encoded := appendOnlineDeliveryPushBatchResponse(dst, scratch.outcomes, scratch.retryableRoutes)
	if finalized, ok := rb.TryFinalize(encoded); ok {
		return finalized, nil, nil
	}
	rb.Release()
	return transport.EncodedRPCResponse{}, encoded, nil
}

func (a *Adapter) executeDeliveryPushBatchInto(ctx context.Context, payload []byte, scratch *deliveryBatchDecodeScratch) error {
	canonical := canonicalDeliveryOwnerPush(a)
	var (
		into          OnlineDeliveryOwnerPushInto
		hasInto       bool
		reuseRoutes   bool
		borrowPayload bool
	)
	if canonical != nil {
		into, hasInto = canonical.(OnlineDeliveryOwnerPushInto)
		if hasInto {
			reuseRoutes = true
			borrowPayload = into.SupportsBorrowedPayload()
		}
	}
	// Atomic decode-then-execute: validate every item in the batch before
	// invoking any owner-local delivery handler.
	itemCount, err := decodeOnlineDeliveryPushBatchRequestInto(payload, scratch, reuseRoutes, borrowPayload)
	if err != nil {
		a.rpcLogger().Warn("delivery push batch rpc decode failed",
			wklog.Event("internal.access.node.delivery_push_decode_failed"),
			wklog.Int("payloadBytes", len(payload)),
			wklog.Error(err),
		)
		return err
	}
	scratch.outcomes = scratch.outcomes[:0]
	scratch.retryableRoutes = scratch.retryableRoutes[:0]
	for i := 0; i < itemCount; i++ {
		push := scratch.pushes[i]
		var (
			acceptedCount int
			droppedCount  int
			retryable     []onlinedelivery.Route
			pushErr       error
		)
		switch {
		case hasInto:
			if err := into.PushOwnerInto(ctx, push, &scratch.pushResult); err != nil {
				pushErr = err
			} else {
				acceptedCount = len(scratch.pushResult.Accepted)
				droppedCount = len(scratch.pushResult.Dropped)
				retryable = scratch.pushResult.Retryable
			}
		case canonical != nil:
			res, err := canonical.PushOwner(ctx, push)
			if err != nil {
				pushErr = err
			} else {
				acceptedCount = len(res.Accepted)
				droppedCount = len(res.Dropped)
				retryable = res.Retryable
			}
		case a != nil && a.delivery != nil:
			res, err := a.delivery.Push(ctx, legacyDeliveryPushFromOnline(push))
			if err != nil {
				pushErr = err
			} else {
				onlineRes := onlineDeliveryResultFromLegacy(res)
				acceptedCount = len(onlineRes.Accepted)
				droppedCount = len(onlineRes.Dropped)
				retryable = onlineRes.Retryable
			}
		default:
			scratch.outcomes = append(scratch.outcomes, deliveryBatchServerOutcome{status: deliveryBatchStatusRejected})
			continue
		}
		if pushErr != nil {
			a.rpcLogger().Warn("delivery push rpc rejected",
				wklog.Event("internal.access.node.delivery_push_rejected"),
				wklog.Uint64("ownerNodeID", push.OwnerNodeID),
				wklog.ChannelID(push.Event.ChannelID),
				wklog.ChannelType(int64(push.Event.ChannelType)),
				wklog.Uint64("messageID", push.Event.MessageID),
				wklog.MessageSeq(push.Event.MessageSeq),
				wklog.Int("routes", len(push.Routes)),
				wklog.Error(pushErr),
			)
			scratch.outcomes = append(scratch.outcomes, deliveryBatchServerOutcome{status: deliveryBatchStatusRejected})
			continue
		}
		rStart := len(scratch.retryableRoutes)
		if len(retryable) > 0 {
			scratch.retryableRoutes = append(scratch.retryableRoutes, retryable...)
		}
		rEnd := len(scratch.retryableRoutes)
		scratch.outcomes = append(scratch.outcomes, deliveryBatchServerOutcome{
			status:         deliveryBatchStatusOK,
			accepted:       acceptedCount,
			dropped:        droppedCount,
			retryableStart: rStart,
			retryableEnd:   rEnd,
		})
	}
	return nil
}

type canonicalDeliveryOwnerPushProvider interface {
	onlineDeliveryOwnerPush() OnlineDeliveryOwnerPush
}

func canonicalDeliveryOwnerPush(a *Adapter) OnlineDeliveryOwnerPush {
	if a == nil || a.delivery == nil {
		return nil
	}
	if provider, ok := a.delivery.(canonicalDeliveryOwnerPushProvider); ok {
		return provider.onlineDeliveryOwnerPush()
	}
	if direct, ok := a.delivery.(OnlineDeliveryOwnerPush); ok {
		return direct
	}
	return nil
}

// PushBatch forwards one owner-node delivery batch to nodeID.
func (c *Client) PushBatch(ctx context.Context, nodeID uint64, cmd runtimedelivery.PushCommand) (runtimedelivery.PushResult, error) {
	if c == nil || c.node == nil {
		return runtimedelivery.PushResult{}, fmt.Errorf("internal/access/node: delivery rpc client not configured")
	}
	body, err := encodeDeliveryPushRequest(deliveryPushRequest{Command: cmd})
	if err != nil {
		return runtimedelivery.PushResult{}, err
	}
	var resp deliveryPushResponse
	if ownedNode, ok := c.node.(ownedResponseRPCNode); ok {
		respBuf, callErr := ownedNode.CallRPCOwned(ctx, nodeID, DeliveryPushRPCServiceID, body)
		if callErr != nil {
			return runtimedelivery.PushResult{}, callErr
		}
		resp, err = decodeDeliveryPushResponse(respBuf.Bytes())
		respBuf.Release()
	} else {
		respBody, callErr := c.node.CallRPC(ctx, nodeID, DeliveryPushRPCServiceID, body)
		if callErr != nil {
			return runtimedelivery.PushResult{}, callErr
		}
		resp, err = decodeDeliveryPushResponse(respBody)
	}
	if err != nil {
		return runtimedelivery.PushResult{}, err
	}
	switch resp.Status {
	case rpcStatusOK:
		return resp.Result, nil
	case rpcStatusRejected:
		return runtimedelivery.PushResult{}, fmt.Errorf("internal/access/node: delivery rpc rejected")
	default:
		return runtimedelivery.PushResult{}, fmt.Errorf("internal/access/node: unknown delivery rpc status %q", resp.Status)
	}
}

// DoesNotRetainDeliveryPayload reports that Client synchronously serializes
// OwnerPush payloads into transport request buffers before returning.
func (c *Client) DoesNotRetainDeliveryPayload() bool {
	return c != nil
}

// PushOwner forwards a canonical owner push through the lossless delivery wire
// version selected for its content. It never downgrades an extended envelope.
func (c *Client) PushOwner(ctx context.Context, cmd onlinedelivery.OwnerPush) (onlinedelivery.OwnerPushResult, error) {
	if c == nil || c.node == nil {
		return onlinedelivery.OwnerPushResult{}, fmt.Errorf("internal/access/node: delivery rpc client not configured")
	}
	magic, size, err := onlineDeliveryPushRequestMagicAndSize(cmd)
	if err != nil {
		return onlinedelivery.OwnerPushResult{}, err
	}
	var (
		status string
		result onlinedelivery.OwnerPushResult
	)
	if ownedBufNode, ok := c.node.(ownedBufferRPCNode); ok {
		rb, dst := transport.AcquireRPCRequestBuffer(size)
		frame := appendOnlineDeliveryPushRequest(dst, cmd, magic)
		reqBuf := rb.Finalize(frame)
		respBuf, callErr := ownedBufNode.CallRPCOwnedBuffer(ctx, cmd.OwnerNodeID, DeliveryPushRPCServiceID, reqBuf)
		if callErr != nil {
			return onlinedelivery.OwnerPushResult{}, callErr
		}
		status, result, err = decodeOnlineDeliveryPushResponse(respBuf.Bytes())
		respBuf.Release()
	} else if ownedNode, ok := c.node.(ownedResponseRPCNode); ok {
		body := appendOnlineDeliveryPushRequest(make([]byte, 0, size), cmd, magic)
		respBuf, callErr := ownedNode.CallRPCOwned(ctx, cmd.OwnerNodeID, DeliveryPushRPCServiceID, body)
		if callErr != nil {
			return onlinedelivery.OwnerPushResult{}, callErr
		}
		status, result, err = decodeOnlineDeliveryPushResponse(respBuf.Bytes())
		respBuf.Release()
	} else {
		body := appendOnlineDeliveryPushRequest(make([]byte, 0, size), cmd, magic)
		respBody, callErr := c.node.CallRPC(ctx, cmd.OwnerNodeID, DeliveryPushRPCServiceID, body)
		if callErr != nil {
			return onlinedelivery.OwnerPushResult{}, callErr
		}
		status, result, err = decodeOnlineDeliveryPushResponse(respBody)
	}
	if err != nil {
		return onlinedelivery.OwnerPushResult{}, err
	}
	switch status {
	case rpcStatusOK:
		return result, nil
	case rpcStatusRejected:
		return onlinedelivery.OwnerPushResult{}, fmt.Errorf("internal/access/node: delivery rpc rejected")
	default:
		return onlinedelivery.OwnerPushResult{}, fmt.Errorf("internal/access/node: unknown delivery rpc status %q", status)
	}
}

var _ runtimedelivery.RemoteOwnerCountPusher = (*Client)(nil)

// PushOwnerCounts forwards a canonical owner push and decodes only exact
// Accepted/Dropped counts alongside any Retryable routes, avoiding route-slice
// and string-arena allocations for accepted and dropped outcomes.
func (c *Client) PushOwnerCounts(ctx context.Context, cmd onlinedelivery.OwnerPush) (runtimedelivery.OwnerPushCountResult, error) {
	if c == nil || c.node == nil {
		return runtimedelivery.OwnerPushCountResult{}, fmt.Errorf("internal/access/node: delivery rpc client not configured")
	}
	magic, size, err := onlineDeliveryPushRequestMagicAndSize(cmd)
	if err != nil {
		return runtimedelivery.OwnerPushCountResult{}, err
	}
	return c.pushOwnerCountsSingleEncoded(ctx, cmd, magic, size)
}

func (c *Client) pushOwnerCountsSingleEncoded(
	ctx context.Context,
	cmd onlinedelivery.OwnerPush,
	magic [5]byte,
	size int,
) (runtimedelivery.OwnerPushCountResult, error) {
	var (
		status        string
		acceptedCount int
		retryable     []onlinedelivery.Route
		droppedCount  int
		err           error
	)
	if ownedBufNode, ok := c.node.(ownedBufferRPCNode); ok {
		rb, dst := transport.AcquireRPCRequestBuffer(size)
		frame := appendOnlineDeliveryPushRequest(dst, cmd, magic)
		reqBuf := rb.Finalize(frame)
		respBuf, callErr := ownedBufNode.CallRPCOwnedBuffer(ctx, cmd.OwnerNodeID, DeliveryPushRPCServiceID, reqBuf)
		if callErr != nil {
			return runtimedelivery.OwnerPushCountResult{}, callErr
		}
		status, acceptedCount, retryable, droppedCount, err = decodeOnlineDeliveryPushResponseCounts(respBuf.Bytes())
		respBuf.Release()
	} else if ownedNode, ok := c.node.(ownedResponseRPCNode); ok {
		body := appendOnlineDeliveryPushRequest(make([]byte, 0, size), cmd, magic)
		respBuf, callErr := ownedNode.CallRPCOwned(ctx, cmd.OwnerNodeID, DeliveryPushRPCServiceID, body)
		if callErr != nil {
			return runtimedelivery.OwnerPushCountResult{}, callErr
		}
		status, acceptedCount, retryable, droppedCount, err = decodeOnlineDeliveryPushResponseCounts(respBuf.Bytes())
		respBuf.Release()
	} else {
		body := appendOnlineDeliveryPushRequest(make([]byte, 0, size), cmd, magic)
		respBody, callErr := c.node.CallRPC(ctx, cmd.OwnerNodeID, DeliveryPushRPCServiceID, body)
		if callErr != nil {
			return runtimedelivery.OwnerPushCountResult{}, callErr
		}
		status, acceptedCount, retryable, droppedCount, err = decodeOnlineDeliveryPushResponseCounts(respBody)
	}
	return deliveryPushCountResultFromStatus(status, acceptedCount, retryable, droppedCount, err)
}

func (c *Client) callSingleDeliveryPushPreEncoded(
	ctx context.Context,
	ownerNodeID uint64,
	rawFrame []byte,
) (runtimedelivery.OwnerPushCountResult, error) {
	var (
		status        string
		acceptedCount int
		retryable     []onlinedelivery.Route
		droppedCount  int
		err           error
	)
	if ownedBufNode, ok := c.node.(ownedBufferRPCNode); ok {
		rb, dst := transport.AcquireRPCRequestBuffer(len(rawFrame))
		dst = append(dst, rawFrame...)
		reqBuf := rb.Finalize(dst)
		respBuf, callErr := ownedBufNode.CallRPCOwnedBuffer(ctx, ownerNodeID, DeliveryPushRPCServiceID, reqBuf)
		if callErr != nil {
			return runtimedelivery.OwnerPushCountResult{}, callErr
		}
		status, acceptedCount, retryable, droppedCount, err = decodeOnlineDeliveryPushResponseCounts(respBuf.Bytes())
		respBuf.Release()
	} else if ownedNode, ok := c.node.(ownedResponseRPCNode); ok {
		respBuf, callErr := ownedNode.CallRPCOwned(ctx, ownerNodeID, DeliveryPushRPCServiceID, rawFrame)
		if callErr != nil {
			return runtimedelivery.OwnerPushCountResult{}, callErr
		}
		status, acceptedCount, retryable, droppedCount, err = decodeOnlineDeliveryPushResponseCounts(respBuf.Bytes())
		respBuf.Release()
	} else {
		respBody, callErr := c.node.CallRPC(ctx, ownerNodeID, DeliveryPushRPCServiceID, rawFrame)
		if callErr != nil {
			return runtimedelivery.OwnerPushCountResult{}, callErr
		}
		status, acceptedCount, retryable, droppedCount, err = decodeOnlineDeliveryPushResponseCounts(respBody)
	}
	return deliveryPushCountResultFromStatus(status, acceptedCount, retryable, droppedCount, err)
}

func deliveryPushCountResultFromStatus(
	status string,
	acceptedCount int,
	retryable []onlinedelivery.Route,
	droppedCount int,
	decodeErr error,
) (runtimedelivery.OwnerPushCountResult, error) {
	if decodeErr != nil {
		return runtimedelivery.OwnerPushCountResult{}, decodeErr
	}
	switch status {
	case rpcStatusOK:
		return runtimedelivery.OwnerPushCountResult{
			Accepted:  acceptedCount,
			Retryable: retryable,
			Dropped:   droppedCount,
		}, nil
	case rpcStatusRejected:
		return runtimedelivery.OwnerPushCountResult{}, fmt.Errorf("internal/access/node: delivery rpc rejected")
	default:
		return runtimedelivery.OwnerPushCountResult{}, fmt.Errorf("internal/access/node: unknown delivery rpc status %q", status)
	}
}
