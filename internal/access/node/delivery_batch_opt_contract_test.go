package node

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

type deliveryBatchRecordingPushInto struct {
	mu               sync.Mutex
	supportsBorrowed bool
	received         []onlinedelivery.OwnerPush
	borrowedPayloads [][]byte
	borrowedPubMeta  [][]byte
	fn               func(ctx context.Context, push onlinedelivery.OwnerPush, dst *onlinedelivery.OwnerPushResult) error
}

func (h *deliveryBatchRecordingPushInto) SupportsBorrowedPayload() bool {
	return h.supportsBorrowed
}

func (h *deliveryBatchRecordingPushInto) PushOwner(ctx context.Context, push onlinedelivery.OwnerPush) (onlinedelivery.OwnerPushResult, error) {
	var res onlinedelivery.OwnerPushResult
	err := h.PushOwnerInto(ctx, push, &res)
	return res, err
}

func (h *deliveryBatchRecordingPushInto) PushOwnerInto(ctx context.Context, push onlinedelivery.OwnerPush, dst *onlinedelivery.OwnerPushResult) error {
	h.mu.Lock()
	h.received = append(h.received, push.Clone())
	h.borrowedPayloads = append(h.borrowedPayloads, push.Event.Payload)
	h.borrowedPubMeta = append(h.borrowedPubMeta, push.Event.PublicationMetadata)
	fn := h.fn
	h.mu.Unlock()
	if fn != nil {
		return fn(ctx, push, dst)
	}
	dst.Accepted = append(dst.Accepted[:0], push.Routes...)
	dst.Retryable = dst.Retryable[:0]
	dst.Dropped = dst.Dropped[:0]
	return nil
}

type deliveryBatchScriptedRPCNode struct {
	adapter       *Adapter
	corruptOnFree bool

	mu               sync.Mutex
	singleCalls      int
	batchCalls       int
	unsupportedBatch bool
	panicBatch       bool
	blockCh          chan struct{}
	onBatchCall      func(ctx context.Context, nodeID uint64, payload []byte)
	onSingleCall     func(ctx context.Context, nodeID uint64, payload []byte)
}

func (n *deliveryBatchScriptedRPCNode) CallRPC(ctx context.Context, nodeID uint64, serviceID uint8, payload []byte) ([]byte, error) {
	return n.dispatch(ctx, nodeID, serviceID, payload)
}

func (n *deliveryBatchScriptedRPCNode) CallRPCOwned(ctx context.Context, nodeID uint64, serviceID uint8, payload []byte) (transport.OwnedBuffer, error) {
	raw, err := n.dispatch(ctx, nodeID, serviceID, payload)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	return transport.NewOwnedBuffer(raw, func([]byte) {
		if n.corruptOnFree {
			for i := range raw {
				raw[i] = 0xDD
			}
		}
	}), nil
}

func (n *deliveryBatchScriptedRPCNode) CallRPCOwnedBuffer(ctx context.Context, nodeID uint64, serviceID uint8, req transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	reqBytes := append([]byte(nil), req.Bytes()...)
	req.Release()
	return n.CallRPCOwned(ctx, nodeID, serviceID, reqBytes)
}

func (n *deliveryBatchScriptedRPCNode) dispatch(ctx context.Context, nodeID uint64, serviceID uint8, payload []byte) ([]byte, error) {
	n.mu.Lock()
	unsupported := n.unsupportedBatch
	panicBatch := n.panicBatch
	blockCh := n.blockCh
	onBatch := n.onBatchCall
	onSingle := n.onSingleCall
	switch serviceID {
	case DeliveryPushRPCServiceID:
		n.singleCalls++
	case DeliveryPushBatchRPCServiceID:
		n.batchCalls++
	}
	n.mu.Unlock()

	if blockCh != nil {
		select {
		case <-blockCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	switch serviceID {
	case DeliveryPushRPCServiceID:
		if onSingle != nil {
			onSingle(ctx, nodeID, payload)
		}
		enc, fb, err := n.adapter.HandleDeliveryPushRPCOwned(ctx, payload)
		if err != nil {
			return nil, err
		}
		if fb != nil {
			return fb, nil
		}
		out := append([]byte(nil), enc.PayloadBytes()...)
		enc.Release()
		return out, nil
	case DeliveryPushBatchRPCServiceID:
		if onBatch != nil {
			onBatch(ctx, nodeID, payload)
		}
		if panicBatch {
			panic("injected delivery batch panic")
		}
		if unsupported {
			return nil, fmt.Errorf("%w: node %d service %d", clusternet.ErrServiceNotFound, nodeID, serviceID)
		}
		enc, fb, err := n.adapter.HandleDeliveryPushBatchRPCOwned(ctx, payload)
		if err != nil {
			return nil, err
		}
		if fb != nil {
			return fb, nil
		}
		out := append([]byte(nil), enc.PayloadBytes()...)
		enc.Release()
		return out, nil
	default:
		return nil, fmt.Errorf("%w: node %d service %d", clusternet.ErrServiceNotFound, nodeID, serviceID)
	}
}

func (n *deliveryBatchScriptedRPCNode) counts() (singleCalls, batchCalls int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.singleCalls, n.batchCalls
}

// noDoneTokenContext mimics delivery.planDeadlineContext: supports
// InstallLocalTimerNotifyToken / DetachLocalTimerNotifyToken and fails the test
// if Done() is ever materialized.
type noDoneTokenContext struct {
	mu       sync.Mutex
	deadline time.Time
	err      error
	doneHit  atomic.Bool
	nextTok  uint64
	notifies map[uint64]func()
	timer    *time.Timer
}

func newNoDoneTokenContext(timeout time.Duration) (*noDoneTokenContext, func()) {
	c := &noDoneTokenContext{
		deadline: time.Now().Add(timeout),
		notifies: make(map[uint64]func()),
	}
	c.timer = time.AfterFunc(timeout, func() {
		c.terminate(context.DeadlineExceeded)
	})
	return c, func() {
		c.terminate(context.Canceled)
	}
}

func (c *noDoneTokenContext) terminate(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	if c.timer != nil {
		c.timer.Stop()
	}
	fns := make([]func(), 0, len(c.notifies))
	for _, fn := range c.notifies {
		fns = append(fns, fn)
	}
	clear(c.notifies)
	c.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func (c *noDoneTokenContext) Deadline() (time.Time, bool) { return c.deadline, true }
func (c *noDoneTokenContext) Done() <-chan struct{} {
	c.doneHit.Store(true)
	ch := make(chan struct{})
	if c.Err() != nil {
		close(ch)
	}
	return ch
}
func (c *noDoneTokenContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}
func (c *noDoneTokenContext) Value(any) any { return nil }

func (c *noDoneTokenContext) InstallLocalTimerNotifyToken(notify func()) (<-chan struct{}, uint64, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return nil, 0, false, true
	}
	c.nextTok++
	tok := c.nextTok
	c.notifies[tok] = notify
	return nil, tok, true, false
}

func (c *noDoneTokenContext) DetachLocalTimerNotifyToken(tok uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.notifies, tok)
}

func makeBatchTestOwnerPush(ownerNodeID, msgID uint64, channelID, uid, clientMsgNo string, v2 bool, pubMeta []byte) onlinedelivery.OwnerPush {
	env := channelappendcontract.CommittedEnvelope{
		MessageID:       msgID,
		MessageSeq:      msgID,
		ChannelID:       channelID,
		ChannelType:     2,
		FromUID:         "sender-1",
		SenderNodeID:    1,
		SenderSessionID: 100 + msgID,
		ClientMsgNo:     clientMsgNo,
		RedDot:          msgID%2 == 1,
		Payload:         []byte(fmt.Sprintf("payload-%d", msgID)),
	}
	if v2 {
		env.Setting = 0x05
		env.Topic = "topic-v2"
		env.Expire = 3600
		env.ServerTimestampMS = 1_788_323_400_000 + int64(msgID)
		env.SyncOnce = true
		env.PublicationMetadata = pubMeta
	}
	return onlinedelivery.OwnerPush{
		OwnerNodeID: ownerNodeID,
		Event:       env,
		Routes: []onlinedelivery.Route{
			{
				UID:         uid,
				OwnerNodeID: ownerNodeID,
				OwnerBootID: 7,
				OwnerSeq:    msgID,
				SessionID:   1000 + msgID,
				DeviceID:    "dev-shared",
				DeviceFlag:  1,
				DeviceLevel: 1,
			},
		},
	}
}

// TestDeliveryPushBatchCodecAndHandlerOptContract defines all wire codec,
// per-item isolation, anti-pinning, borrowed-payload, and allocation contracts
// for RPCDeliveryPushBatch before implementation.
func TestDeliveryPushBatchCodecAndHandlerOptContract(t *testing.T) {
	pubMeta := deliveryPublicationFixture(t)

	t.Run("mixed_v1_v2_roundtrip_and_per_item_isolation", func(t *testing.T) {
		p0 := makeBatchTestOwnerPush(2, 101, "ch-1", "u-1", "cmn-101", false, nil)
		p0.Event.MessageScopedUIDs = []string{"u-1"}
		p0.Routes = append(p0.Routes, onlinedelivery.Route{
			UID: "u-2", OwnerNodeID: 2, OwnerBootID: 7, OwnerSeq: 102, SessionID: 1002, DeviceID: "dev-shared", DeviceFlag: 2, DeviceLevel: 0,
		})
		p1 := makeBatchTestOwnerPush(2, 102, "ch-2", "u-3", "cmn-102", true, pubMeta)
		p2 := makeBatchTestOwnerPush(2, 103, "ch-3", "u-4", "cmn-103", false, nil)
		p2.Event.Payload = nil

		handler := &deliveryBatchRecordingPushInto{
			supportsBorrowed: true,
			fn: func(_ context.Context, push onlinedelivery.OwnerPush, dst *onlinedelivery.OwnerPushResult) error {
				switch push.Event.MessageID {
				case 101:
					dst.Accepted = append(dst.Accepted[:0], push.Routes[0])
					dst.Retryable = append(dst.Retryable[:0], push.Routes[1])
					dst.Dropped = dst.Dropped[:0]
					return nil
				case 102:
					return errors.New("owner rejected item 102")
				default:
					dst.Accepted = dst.Accepted[:0]
					dst.Retryable = dst.Retryable[:0]
					dst.Dropped = append(dst.Dropped[:0], push.Routes...)
					return nil
				}
			},
		}
		adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(handler)})

		reqBytes, err := encodeOnlineDeliveryPushBatchRequest([]onlinedelivery.OwnerPush{p0, p1, p2})
		if err != nil {
			t.Fatalf("encodeOnlineDeliveryPushBatchRequest: %v", err)
		}
		enc, fb, err := adapter.HandleDeliveryPushBatchRPCOwned(context.Background(), reqBytes)
		if err != nil {
			t.Fatalf("HandleDeliveryPushBatchRPCOwned: %v", err)
		}
		var respBytes []byte
		if fb != nil {
			respBytes = fb
		} else {
			respBytes = append([]byte(nil), enc.PayloadBytes()...)
			enc.Release()
		}

		// Plain handler must produce byte-for-byte identical response.
		plainResp, err := adapter.HandleDeliveryPushBatchRPC(context.Background(), reqBytes)
		if err != nil {
			t.Fatalf("HandleDeliveryPushBatchRPC: %v", err)
		}
		if !bytes.Equal(respBytes, plainResp) {
			t.Fatalf("owned vs plain batch response mismatch: %x vs %x", respBytes, plainResp)
		}

		outcomes, err := decodeOnlineDeliveryPushBatchResponse(respBytes, 3, nil)
		if err != nil {
			t.Fatalf("decodeOnlineDeliveryPushBatchResponse: %v", err)
		}
		if len(outcomes) != 3 {
			t.Fatalf("outcomes len = %d, want 3", len(outcomes))
		}
		if outcomes[0].status != deliveryBatchStatusOK || outcomes[0].accepted != 1 || outcomes[0].dropped != 0 || len(outcomes[0].retryable) != 1 || outcomes[0].retryable[0].UID != "u-2" {
			t.Fatalf("item 0 outcome = %+v", outcomes[0])
		}
		if outcomes[1].status != deliveryBatchStatusRejected {
			t.Fatalf("item 1 outcome = %+v, want rejected", outcomes[1])
		}
		if outcomes[2].status != deliveryBatchStatusOK || outcomes[2].accepted != 0 || outcomes[2].dropped != 1 || len(outcomes[2].retryable) != 0 {
			t.Fatalf("item 2 outcome = %+v", outcomes[2])
		}

		// Verify payload borrowing capped capacity & preserved v2 metadata.
		if got := handler.received[1].Event; got.Setting != p1.Event.Setting || got.Topic != p1.Event.Topic || got.Expire != p1.Event.Expire || got.ServerTimestampMS != p1.Event.ServerTimestampMS || !got.SyncOnce || !bytes.Equal(got.PublicationMetadata, pubMeta) {
			t.Fatalf("v2 fields lost across batch codec: got=%+v want=%+v", got, p1.Event)
		}
		if cap(handler.borrowedPayloads[0]) != len(handler.borrowedPayloads[0]) {
			t.Fatalf("borrowed payload cap=%d len=%d, want 3-index capped slice", cap(handler.borrowedPayloads[0]), len(handler.borrowedPayloads[0]))
		}
		if cap(handler.borrowedPubMeta[1]) != len(handler.borrowedPubMeta[1]) {
			t.Fatalf("borrowed pubMeta cap=%d len=%d, want 3-index capped slice", cap(handler.borrowedPubMeta[1]), len(handler.borrowedPubMeta[1]))
		}
		if handler.borrowedPayloads[2] != nil {
			t.Fatalf("empty payload should remain nil, got len=%d", len(handler.borrowedPayloads[2]))
		}
	})

	t.Run("non_borrowed_handler_detaches_payloads", func(t *testing.T) {
		var retained [][]byte
		handler := &deliveryBatchRecordingPushInto{
			supportsBorrowed: false,
			fn: func(_ context.Context, push onlinedelivery.OwnerPush, dst *onlinedelivery.OwnerPushResult) error {
				retained = append(retained, push.Event.Payload, push.Event.PublicationMetadata)
				dst.Accepted = append(dst.Accepted[:0], push.Routes...)
				return nil
			},
		}
		adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(handler)})
		p := makeBatchTestOwnerPush(2, 201, "ch-nb", "u-nb", "cmn-nb", true, pubMeta)
		raw, err := encodeOnlineDeliveryPushBatchRequest([]onlinedelivery.OwnerPush{p})
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		enc, fb, err := adapter.HandleDeliveryPushBatchRPCOwned(context.Background(), raw)
		if err != nil {
			t.Fatalf("HandleDeliveryPushBatchRPCOwned: %v", err)
		}
		if fb == nil {
			enc.Release()
		}
		for i := range raw {
			raw[i] = 0xAA
		}
		if !bytes.Equal(retained[0], p.Event.Payload) {
			t.Fatalf("non-borrowed payload aliased request buffer: got=%q want=%q", retained[0], p.Event.Payload)
		}
		if !bytes.Equal(retained[1], pubMeta) {
			t.Fatalf("non-borrowed pubMeta aliased request buffer")
		}
	})

	t.Run("malformed_frames_rejected_atomically_before_execution", func(t *testing.T) {
		var execCalls atomic.Int32
		handler := &deliveryBatchRecordingPushInto{
			supportsBorrowed: true,
			fn: func(_ context.Context, _ onlinedelivery.OwnerPush, _ *onlinedelivery.OwnerPushResult) error {
				execCalls.Add(1)
				return nil
			},
		}
		adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(handler)})

		valid, err := encodeOnlineDeliveryPushBatchRequest([]onlinedelivery.OwnerPush{
			makeBatchTestOwnerPush(2, 301, "ch-val", "u-val", "cmn-301", false, nil),
		})
		if err != nil {
			t.Fatalf("encode valid: %v", err)
		}

		// Bad magic, empty count, >32 items, truncated, trailing bytes, bad second item.
		badMagic := bytes.Clone(valid)
		badMagic[4] = 9
		zeroItems := append(append([]byte(nil), deliveryPushBatchRequestMagic[:]...), 0)
		tooManyItems := append(append([]byte(nil), deliveryPushBatchRequestMagic[:]...), maxDeliveryPushBatchItems+1)
		trailing := append(bytes.Clone(valid), 0x00)
		// Batch of 2 where item 1 is valid and item 2 has corrupt inner magic: item 1 MUST NOT execute.
		validItem, _ := encodeOnlineDeliveryPushRequest(makeBatchTestOwnerPush(2, 302, "ch-val", "u-val", "cmn-302", false, nil))
		twoWithBadSecond := append([]byte(nil), deliveryPushBatchRequestMagic[:]...)
		twoWithBadSecond = appendUvarint(twoWithBadSecond, 2)
		twoWithBadSecond = appendUvarint(twoWithBadSecond, uint64(len(validItem)))
		twoWithBadSecond = append(twoWithBadSecond, validItem...)
		twoWithBadSecond = appendUvarint(twoWithBadSecond, 5)
		twoWithBadSecond = append(twoWithBadSecond, 'B', 'A', 'D', '!', 1)

		for _, tc := range []struct {
			name string
			body []byte
		}{
			{"bad_magic", badMagic},
			{"zero_items", zeroItems},
			{"too_many_items", tooManyItems},
			{"truncated", valid[:len(valid)-1]},
			{"trailing", trailing},
			{"second_item_corrupt", twoWithBadSecond},
		} {
			if _, _, err := adapter.HandleDeliveryPushBatchRPCOwned(context.Background(), tc.body); err == nil {
				t.Fatalf("%s: expected error, got nil", tc.name)
			}
		}
		if execCalls.Load() != 0 {
			t.Fatalf("malformed frames triggered %d handler executions, want 0", execCalls.Load())
		}

		// Malformed responses.
		badRespMagic := []byte{'W', 'K', 'V', 'b', 9, 1, 0, 0, 0, 0}
		badStatus := []byte{'W', 'K', 'V', 'b', 1, 1, 2}
		wrongCount := []byte{'W', 'K', 'V', 'b', 1, 2, 1, 1}
		trailingResp := []byte{'W', 'K', 'V', 'b', 1, 1, 1, 0xFF}
		for _, tc := range []struct {
			name string
			resp []byte
		}{
			{"bad_resp_magic", badRespMagic},
			{"bad_status", badStatus},
			{"wrong_count", wrongCount},
			{"trailing_resp", trailingResp},
		} {
			if _, err := decodeOnlineDeliveryPushBatchResponse(tc.resp, 1, nil); err == nil {
				t.Fatalf("%s: expected decode error, got nil", tc.name)
			}
		}
	})

	t.Run("ack_tracker_anti_pinning_cold_channel_and_uid_not_in_batch_arena", func(t *testing.T) {
		// Use unique cold strings that will miss the 2-hit intern cache.
		p0 := makeBatchTestOwnerPush(2, 401, "cold-ch-antipin-unique-alpha-1", "cold-uid-antipin-unique-alpha-1", "cmn-antipin-1", false, nil)
		p1 := makeBatchTestOwnerPush(2, 402, "cold-ch-antipin-unique-beta-2", "cold-uid-antipin-unique-beta-2", "cmn-antipin-2", false, nil)
		raw, err := encodeOnlineDeliveryPushBatchRequest([]onlinedelivery.OwnerPush{p0, p1})
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		scratch := deliveryBatchDecodeScratchPool.Get().(*deliveryBatchDecodeScratch)
		defer putDeliveryBatchDecodeScratch(scratch)
		n, err := decodeOnlineDeliveryPushBatchRequestInto(raw, scratch, true, true)
		if err != nil || n != 2 {
			t.Fatalf("decode = (%d, %v)", n, err)
		}
		// ClientMsgNo of item 0 and item 1 MUST share the exact same batch arena string backing.
		cmn0 := scratch.pushes[0].Event.ClientMsgNo
		cmn1 := scratch.pushes[1].Event.ClientMsgNo
		pCmn0 := uintptr(unsafe.Pointer(unsafe.StringData(cmn0)))
		pCmn1 := uintptr(unsafe.Pointer(unsafe.StringData(cmn1)))
		if pCmn1 < pCmn0 || pCmn1-pCmn0 >= uintptr(len(scratch.arena)) {
			t.Fatalf("ClientMsgNo strings did not pack into one shared batch arena: delta=%d arenaLen=%d", pCmn1-pCmn0, len(scratch.arena))
		}
		// Cold ChannelID and route UID MUST NOT point inside the batch arena.
		arenaStart := pCmn0
		arenaEnd := arenaStart + uintptr(len(scratch.arena))
		for i := 0; i < 2; i++ {
			chPtr := uintptr(unsafe.Pointer(unsafe.StringData(scratch.pushes[i].Event.ChannelID)))
			uidPtr := uintptr(unsafe.Pointer(unsafe.StringData(scratch.pushes[i].Routes[0].UID)))
			if chPtr >= arenaStart && chPtr < arenaEnd {
				t.Fatalf("item %d cold ChannelID pinned batch-wide string arena", i)
			}
			if uidPtr >= arenaStart && uidPtr < arenaEnd {
				t.Fatalf("item %d cold route UID pinned batch-wide string arena", i)
			}
		}
	})

	t.Run("eight_item_batch_shared_arena_alloc_budget", func(t *testing.T) {
		if raceEnabled {
			t.Skip("alloc count check skipped under -race")
		}
		pushes := make([]onlinedelivery.OwnerPush, 8)
		for i := range pushes {
			pushes[i] = makeBatchTestOwnerPush(
				2,
				uint64(500+i),
				fmt.Sprintf("warm-ch-%d", i),
				fmt.Sprintf("warm-uid-%d", i),
				fmt.Sprintf("unique-cmn-alloc-budget-%d", i),
				false,
				nil,
			)
		}
		raw, err := encodeOnlineDeliveryPushBatchRequest(pushes)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		noop := &deliveryBatchRecordingPushInto{
			supportsBorrowed: true,
			fn: func(_ context.Context, push onlinedelivery.OwnerPush, dst *onlinedelivery.OwnerPushResult) error {
				dst.Accepted = append(dst.Accepted[:0], push.Routes...)
				dst.Retryable = dst.Retryable[:0]
				dst.Dropped = dst.Dropped[:0]
				return nil
			},
		}
		// Bypass recording slice append inside benchmarked handler.
		fastAdapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(&optContractDeliveryOwnerPushInto{supportsBorrowed: true})})
		_ = noop
		// Warm 2-hit string interning and sync.Pools.
		for i := 0; i < 6; i++ {
			enc, fb, callErr := fastAdapter.HandleDeliveryPushBatchRPCOwned(context.Background(), raw)
			if callErr != nil {
				t.Fatalf("warmup: %v", callErr)
			}
			if fb == nil {
				enc.Release()
			}
		}
		allocs := testing.AllocsPerRun(200, func() {
			enc, fb, callErr := fastAdapter.HandleDeliveryPushBatchRPCOwned(context.Background(), raw)
			if callErr != nil {
				t.Fatalf("call: %v", callErr)
			}
			if fb == nil {
				enc.Release()
			}
		})
		if allocs > 2 {
			t.Fatalf("8-item HandleDeliveryPushBatchRPCOwned allocs/op = %.2f, want <= 2 (1 shared arena string for all 8 ClientMsgNos)", allocs)
		}
	})
}

// TestDeliveryPushBatchClientCoalescingOptContract defines all adaptive
// coalescing, fast-path, payload non-retention, cancellation handoff,
// ErrServiceNotFound rolling-upgrade fallback, panic, and Close contracts.
func TestDeliveryPushBatchClientCoalescingOptContract(t *testing.T) {
	t.Run("interface_and_non_retaining_payload_contract", func(t *testing.T) {
		var nilClient *DeliveryPushBatchClient
		if nilClient.DoesNotRetainDeliveryPayload() {
			t.Fatal("nil DeliveryPushBatchClient must report DoesNotRetainDeliveryPayload() == false")
		}
		c := NewDeliveryPushBatchClient(nil, DeliveryPushBatchOptions{})
		defer c.Close()
		if !c.DoesNotRetainDeliveryPayload() {
			t.Fatal("DeliveryPushBatchClient must report DoesNotRetainDeliveryPayload() == true")
		}
		var _ runtimedelivery.RemoteOwnerPusher = c
		var _ runtimedelivery.RemoteOwnerCountPusher = c
	})

	t.Run("idle_sequential_zero_wait_fast_path", func(t *testing.T) {
		handler := &deliveryBatchRecordingPushInto{supportsBorrowed: true}
		adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(handler)})
		rpcNode := &deliveryBatchScriptedRPCNode{adapter: adapter}
		client := NewDeliveryPushBatchClient(rpcNode, DeliveryPushBatchOptions{
			CoalesceWindow: 200 * time.Millisecond,
		})
		defer client.Close()

		start := time.Now()
		for i := 0; i < 20; i++ {
			push := makeBatchTestOwnerPush(2, uint64(1+i), "ch-seq", "u-seq", fmt.Sprintf("cmn-seq-%d", i), false, nil)
			res, err := client.PushOwnerCounts(context.Background(), push)
			if err != nil || res.Accepted != 1 || res.Dropped != 0 || len(res.Retryable) != 0 {
				t.Fatalf("seq call %d = (%+v, %v)", i, res, err)
			}
		}
		if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
			t.Fatalf("20 sequential idle calls took %v, expected 0us fast path (window=200ms)", elapsed)
		}
		single, batch := rpcNode.counts()
		if single != 20 || batch != 0 {
			t.Fatalf("sequential idle calls used single=%d batch=%d, want single=20 batch=0", single, batch)
		}
	})

	t.Run("concurrent_burst_coalescing_and_per_item_outcomes", func(t *testing.T) {
		gate := make(chan struct{})
		firstEntered := make(chan struct{})
		var enteredOnce sync.Once
		handler := &deliveryBatchRecordingPushInto{
			supportsBorrowed: true,
			fn: func(_ context.Context, push onlinedelivery.OwnerPush, dst *onlinedelivery.OwnerPushResult) error {
				if push.Event.MessageID == 1002 {
					return errors.New("reject 1002")
				}
				if push.Event.MessageID == 1003 {
					dst.Accepted = dst.Accepted[:0]
					dst.Retryable = append(dst.Retryable[:0], push.Routes...)
					dst.Dropped = dst.Dropped[:0]
					return nil
				}
				dst.Accepted = append(dst.Accepted[:0], push.Routes...)
				dst.Retryable = dst.Retryable[:0]
				dst.Dropped = dst.Dropped[:0]
				return nil
			},
		}
		adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(handler)})
		rpcNode := &deliveryBatchScriptedRPCNode{
			adapter: adapter,
			onSingleCall: func(_ context.Context, _ uint64, _ []byte) {
				enteredOnce.Do(func() { close(firstEntered) })
				<-gate
			},
		}
		client := NewDeliveryPushBatchClient(rpcNode, DeliveryPushBatchOptions{
			CoalesceWindow: 40 * time.Millisecond,
			MaxItems:       16,
		})
		defer client.Close()

		// Launch 1 inflight call to open burst concurrency, then 8 concurrent calls that must coalesce.
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			push := makeBatchTestOwnerPush(2, 1000, "ch-b", "u-0", "cmn-1000", false, nil)
			if res, err := client.PushOwnerCounts(context.Background(), push); err != nil || res.Accepted != 1 {
				t.Errorf("seed push = (%+v, %v)", res, err)
			}
		}()
		<-firstEntered

		errs := make([]error, 8)
		results := make([]runtimedelivery.OwnerPushCountResult, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				msgID := uint64(1001 + idx)
				push := makeBatchTestOwnerPush(2, msgID, "ch-b", fmt.Sprintf("u-%d", idx), fmt.Sprintf("cmn-%d", msgID), false, nil)
				results[idx], errs[idx] = client.PushOwnerCounts(context.Background(), push)
			}(i)
		}
		// Let the 8 goroutines enter the wave, then unblock the seed RPC.
		time.Sleep(15 * time.Millisecond)
		close(gate)
		wg.Wait()

		for i := 0; i < 8; i++ {
			msgID := uint64(1001 + i)
			switch msgID {
			case 1002:
				if errs[i] == nil {
					t.Fatalf("msgID 1002 expected rejection error, got nil")
				}
			case 1003:
				if errs[i] != nil || len(results[i].Retryable) != 1 || results[i].Accepted != 0 {
					t.Fatalf("msgID 1003 = (%+v, %v), want 1 retryable", results[i], errs[i])
				}
			default:
				if errs[i] != nil || results[i].Accepted != 1 || len(results[i].Retryable) != 0 {
					t.Fatalf("msgID %d = (%+v, %v), want accepted=1", msgID, results[i], errs[i])
				}
			}
		}
		single, batch := rpcNode.counts()
		if single != 1 || batch == 0 || batch > 2 {
			t.Fatalf("coalesced counts single=%d batch=%d, want single=1 and batch in [1,2]", single, batch)
		}
	})

	t.Run("early_flush_on_max_items_and_oversized_bypass", func(t *testing.T) {
		gate := make(chan struct{})
		firstEntered := make(chan struct{})
		var enteredOnce sync.Once
		handler := &deliveryBatchRecordingPushInto{supportsBorrowed: true}
		adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(handler)})
		rpcNode := &deliveryBatchScriptedRPCNode{
			adapter: adapter,
			onSingleCall: func(_ context.Context, _ uint64, _ []byte) {
				enteredOnce.Do(func() { close(firstEntered) })
				<-gate
			},
		}
		client := NewDeliveryPushBatchClient(rpcNode, DeliveryPushBatchOptions{
			CoalesceWindow: 500 * time.Millisecond,
			MaxItems:       4,
			MaxBytes:       512,
		})
		defer client.Close()

		var seedWG sync.WaitGroup
		seedWG.Add(1)
		go func() {
			defer seedWG.Done()
			_, _ = client.PushOwnerCounts(context.Background(), makeBatchTestOwnerPush(2, 2000, "ch-e", "u-0", "cmn-2000", false, nil))
		}()
		<-firstEntered

		start := time.Now()
		var burstWG sync.WaitGroup
		for i := 0; i < 4; i++ {
			burstWG.Add(1)
			go func(idx int) {
				defer burstWG.Done()
				res, err := client.PushOwnerCounts(context.Background(), makeBatchTestOwnerPush(2, uint64(2001+idx), "ch-e", "u-1", fmt.Sprintf("cmn-e-%d", idx), false, nil))
				if err != nil || res.Accepted != 1 {
					t.Errorf("early flush item %d = (%+v, %v)", idx, res, err)
				}
			}(i)
		}
		burstWG.Wait()
		if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
			t.Fatalf("MaxItems=4 early flush took %v (window=500ms)", elapsed)
		}
		close(gate)
		seedWG.Wait()

		// Oversized single item bypasses coalescing and goes directly via single RPC.
		beforeSingle, beforeBatch := rpcNode.counts()
		big := makeBatchTestOwnerPush(2, 2099, "ch-big", "u-big", "cmn-big", false, nil)
		big.Event.Payload = bytes.Repeat([]byte("X"), 1024)
		if res, err := client.PushOwnerCounts(context.Background(), big); err != nil || res.Accepted != 1 {
			t.Fatalf("oversized push = (%+v, %v)", res, err)
		}
		afterSingle, afterBatch := rpcNode.counts()
		if afterSingle != beforeSingle+1 || afterBatch != beforeBatch {
			t.Fatalf("oversized item did not bypass batching: single %d->%d batch %d->%d", beforeSingle, afterSingle, beforeBatch, afterBatch)
		}
	})

	t.Run("collector_cancel_promotes_live_follower_and_post_seal_cancel_isolation", func(t *testing.T) {
		seedGate := make(chan struct{})
		seedEntered := make(chan struct{})
		var seedOnce sync.Once
		batchGate := make(chan struct{})
		batchStarted := make(chan struct{})
		var batchOnce sync.Once
		var batchCtxCanceled atomic.Bool

		handler := &deliveryBatchRecordingPushInto{supportsBorrowed: true}
		adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(handler)})
		rpcNode := &deliveryBatchScriptedRPCNode{
			adapter: adapter,
			onSingleCall: func(_ context.Context, _ uint64, _ []byte) {
				seedOnce.Do(func() { close(seedEntered) })
				<-seedGate
			},
			onBatchCall: func(ctx context.Context, _ uint64, _ []byte) {
				batchOnce.Do(func() { close(batchStarted) })
				select {
				case <-batchGate:
				case <-ctx.Done():
					batchCtxCanceled.Store(true)
				}
			},
		}
		client := NewDeliveryPushBatchClient(rpcNode, DeliveryPushBatchOptions{
			CoalesceWindow: 60 * time.Millisecond,
			MaxItems:       16,
		})
		defer client.Close()

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = client.PushOwnerCounts(context.Background(), makeBatchTestOwnerPush(2, 3000, "ch-c", "u-0", "cmn-3000", false, nil))
		}()
		<-seedEntered

		// Caller 1 becomes wave collector, Caller 2 & 3 join as followers.
		ctx1, cancel1 := context.WithCancel(context.Background())
		ctx2, cancel2 := context.WithCancel(context.Background())
		defer cancel2()
		ctx3 := context.Background()

		p1 := makeBatchTestOwnerPush(2, 3001, "ch-c", "u-1", "cmn-3001", false, nil)
		p2 := makeBatchTestOwnerPush(2, 3002, "ch-c", "u-2", "cmn-3002", false, nil)
		p3 := makeBatchTestOwnerPush(2, 3003, "ch-c", "u-3", "cmn-3003", false, nil)

		err1Ch := make(chan error, 1)
		err2Ch := make(chan error, 1)
		res3Ch := make(chan runtimedelivery.OwnerPushCountResult, 1)
		err3Ch := make(chan error, 1)

		go func() {
			_, err := client.PushOwnerCounts(ctx1, p1)
			// Immediately corrupt caller 1's payload after return to prove non-retention.
			for i := range p1.Event.Payload {
				p1.Event.Payload[i] = 0xFF
			}
			err1Ch <- err
		}()
		time.Sleep(5 * time.Millisecond)
		go func() {
			_, err := client.PushOwnerCounts(ctx2, p2)
			err2Ch <- err
		}()
		go func() {
			res, err := client.PushOwnerCounts(ctx3, p3)
			res3Ch <- res
			err3Ch <- err
		}()
		time.Sleep(10 * time.Millisecond)

		// Cancel collector (Caller 1) pre-seal; follower must take over and dispatch batch for 2 & 3!
		cancel1()
		if err := <-err1Ch; !errors.Is(err, context.Canceled) {
			t.Fatalf("pre-seal canceled collector err = %v, want context.Canceled", err)
		}

		// Wait until promoted follower seals and dispatches the batch RPC.
		select {
		case <-batchStarted:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("promoted follower did not dispatch batch after collector canceled")
		}

		// Cancel Caller 2 post-seal while batch RPC is blocked; Caller 2 must return immediately while Caller 3 still succeeds!
		cancel2()
		select {
		case err := <-err2Ch:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("post-seal canceled member err = %v, want context.Canceled", err)
			}
		case <-time.After(200 * time.Millisecond):
			t.Fatal("post-seal canceled member blocked on in-flight batch")
		}
		if batchCtxCanceled.Load() {
			t.Fatal("batchCtx must NOT cancel while live Caller 3 is still waiting")
		}

		close(batchGate)
		close(seedGate)
		if err := <-err3Ch; err != nil {
			t.Fatalf("live Caller 3 err = %v", err)
		}
		if res := <-res3Ch; res.Accepted != 1 {
			t.Fatalf("live Caller 3 res = %+v, want Accepted=1", res)
		}
		wg.Wait()
	})

	t.Run("no_done_channel_materialized_on_token_context", func(t *testing.T) {
		seedGate := make(chan struct{})
		seedEntered := make(chan struct{})
		var seedOnce sync.Once
		handler := &deliveryBatchRecordingPushInto{supportsBorrowed: true}
		adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(handler)})
		rpcNode := &deliveryBatchScriptedRPCNode{
			adapter: adapter,
			onSingleCall: func(_ context.Context, _ uint64, _ []byte) {
				seedOnce.Do(func() { close(seedEntered) })
				<-seedGate
			},
		}
		client := NewDeliveryPushBatchClient(rpcNode, DeliveryPushBatchOptions{
			CoalesceWindow: 20 * time.Millisecond,
		})
		defer client.Close()

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = client.PushOwnerCounts(context.Background(), makeBatchTestOwnerPush(2, 4000, "ch-nd", "u-0", "cmn-4000", false, nil))
		}()
		<-seedEntered

		ctxA, cancelA := newNoDoneTokenContext(5 * time.Second)
		defer cancelA()
		ctxB, cancelB := newNoDoneTokenContext(5 * time.Second)
		defer cancelB()

		wg.Add(2)
		go func() {
			defer wg.Done()
			res, err := client.PushOwnerCounts(ctxA, makeBatchTestOwnerPush(2, 4001, "ch-nd", "u-1", "cmn-4001", false, nil))
			if err != nil || res.Accepted != 1 {
				t.Errorf("ctxA push = (%+v, %v)", res, err)
			}
		}()
		go func() {
			defer wg.Done()
			res, err := client.PushOwnerCounts(ctxB, makeBatchTestOwnerPush(2, 4002, "ch-nd", "u-2", "cmn-4002", false, nil))
			if err != nil || res.Accepted != 1 {
				t.Errorf("ctxB push = (%+v, %v)", res, err)
			}
		}()
		time.Sleep(10 * time.Millisecond)
		close(seedGate)
		wg.Wait()

		if ctxA.doneHit.Load() || ctxB.doneHit.Load() {
			t.Fatalf("Done() was materialized on token-notifier contexts: ctxA=%v ctxB=%v", ctxA.doneHit.Load(), ctxB.doneHit.Load())
		}
	})

	t.Run("rolling_upgrade_err_service_not_found_fallback_and_cooldown", func(t *testing.T) {
		seedGate := make(chan struct{})
		seedEntered := make(chan struct{})
		var seedOnce sync.Once
		handler := &deliveryBatchRecordingPushInto{supportsBorrowed: true}
		adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(handler)})
		rpcNode := &deliveryBatchScriptedRPCNode{
			adapter:          adapter,
			unsupportedBatch: true,
			onSingleCall: func(_ context.Context, _ uint64, _ []byte) {
				seedOnce.Do(func() { close(seedEntered) })
				<-seedGate
			},
		}
		client := NewDeliveryPushBatchClient(rpcNode, DeliveryPushBatchOptions{
			CoalesceWindow:           20 * time.Millisecond,
			UnsupportedRetryInterval: 30 * time.Second,
		})
		defer client.Close()

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := client.PushOwnerCounts(context.Background(), makeBatchTestOwnerPush(2, 5000, "ch-ru", "u-0", "cmn-5000", false, nil))
			if err != nil || res.Accepted != 1 {
				t.Errorf("seed push = (%+v, %v)", res, err)
			}
		}()
		<-seedEntered

		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				res, err := client.PushOwnerCounts(context.Background(), makeBatchTestOwnerPush(2, uint64(5001+idx), "ch-ru", fmt.Sprintf("u-%d", idx), fmt.Sprintf("cmn-ru-%d", idx), false, nil))
				if err != nil || res.Accepted != 1 {
					t.Errorf("fallback item %d = (%+v, %v)", idx, res, err)
				}
			}(i)
		}
		time.Sleep(10 * time.Millisecond)
		close(seedGate)
		wg.Wait()

		_, batchAfterFirst := rpcNode.counts()
		if batchAfterFirst != 1 {
			t.Fatalf("expected 1 batch probe triggering fallback, got %d", batchAfterFirst)
		}

		// Subsequent concurrent calls during cooldown MUST route directly to single RPC without probing batch again.
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				res, err := client.PushOwnerCounts(context.Background(), makeBatchTestOwnerPush(2, uint64(5010+idx), "ch-ru", "u-c", fmt.Sprintf("cmn-ru2-%d", idx), false, nil))
				if err != nil || res.Accepted != 1 {
					t.Errorf("cooldown item %d = (%+v, %v)", idx, res, err)
				}
			}(i)
		}
		wg.Wait()
		_, batchAfterSecond := rpcNode.counts()
		if batchAfterSecond != batchAfterFirst {
			t.Fatalf("peer in unsupported cooldown probed batch RPC again: %d -> %d", batchAfterFirst, batchAfterSecond)
		}
	})

	t.Run("panic_isolation_and_close_fallback", func(t *testing.T) {
		seedGate := make(chan struct{})
		seedEntered := make(chan struct{})
		var seedOnce sync.Once
		handler := &deliveryBatchRecordingPushInto{supportsBorrowed: true}
		adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(handler)})
		rpcNode := &deliveryBatchScriptedRPCNode{
			adapter:    adapter,
			panicBatch: true,
			onSingleCall: func(_ context.Context, _ uint64, _ []byte) {
				seedOnce.Do(func() { close(seedEntered) })
				<-seedGate
			},
		}
		client := NewDeliveryPushBatchClient(rpcNode, DeliveryPushBatchOptions{
			CoalesceWindow: 15 * time.Millisecond,
		})

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = client.PushOwnerCounts(context.Background(), makeBatchTestOwnerPush(2, 6000, "ch-p", "u-0", "cmn-6000", false, nil))
		}()
		<-seedEntered

		panicErrs := make([]error, 3)
		for i := 0; i < 3; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, panicErrs[idx] = client.PushOwnerCounts(context.Background(), makeBatchTestOwnerPush(2, uint64(6001+idx), "ch-p", "u-p", fmt.Sprintf("cmn-p-%d", idx), false, nil))
			}(i)
		}
		time.Sleep(10 * time.Millisecond)
		close(seedGate)
		wg.Wait()

		for i, err := range panicErrs {
			if err == nil {
				t.Fatalf("panic item %d expected error, got nil", i)
			}
		}

		// Close must be idempotent and subsequent calls fall back cleanly to single RPC.
		client.Close()
		client.Close()
		res, err := client.PushOwnerCounts(context.Background(), makeBatchTestOwnerPush(2, 6099, "ch-p", "u-p", "cmn-6099", false, nil))
		if err != nil || res.Accepted != 1 {
			t.Fatalf("post-Close PushOwnerCounts = (%+v, %v)", res, err)
		}
	})

	t.Run("concurrent_race_stress_and_no_goroutine_leak", func(t *testing.T) {
		handler := &deliveryBatchRecordingPushInto{supportsBorrowed: true}
		adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(handler)})
		rpcNode := &deliveryBatchScriptedRPCNode{adapter: adapter, corruptOnFree: true}
		client := NewDeliveryPushBatchClient(rpcNode, DeliveryPushBatchOptions{
			CoalesceWindow: 2 * time.Millisecond,
			MaxItems:       8,
		})

		beforeG := runtime.NumGoroutine()
		var wg sync.WaitGroup
		for w := 0; w < 16; w++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				for iter := 0; iter < 80; iter++ {
					ownerNodeID := uint64(2 + (worker+iter)%2)
					msgID := uint64(worker*1000 + iter + 1)
					push := makeBatchTestOwnerPush(ownerNodeID, msgID, fmt.Sprintf("ch-%d", iter%8), fmt.Sprintf("u-%d", worker), fmt.Sprintf("cmn-%d-%d", worker, iter), iter%4 == 0, nil)
					ctx := context.Background()
					var cancel func()
					if iter%17 == 0 {
						ctx, cancel = context.WithTimeout(ctx, 500*time.Microsecond)
					}
					res, err := client.PushOwnerCounts(ctx, push)
					if cancel != nil {
						cancel()
					}
					// Immediately mutate caller payload after return to catch any retention race.
					for i := range push.Event.Payload {
						push.Event.Payload[i] = 0xEE
					}
					if err != nil {
						if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
							t.Errorf("unexpected stress error: %v", err)
							return
						}
						continue
					}
					if res.Accepted != 1 {
						t.Errorf("unexpected accepted=%d", res.Accepted)
						return
					}
				}
			}(w)
		}
		wg.Wait()
		if spawns := client.workerSpawns.Load(); spawns > maxDeliveryBatchPoolWorkers {
			t.Fatalf("pooled batch worker spawns = %d, want <= %d", spawns, maxDeliveryBatchPoolWorkers)
		}
		client.Close()

		// Allow runtime scheduler a brief settle and verify no persistent goroutines leaked.
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			if runtime.NumGoroutine() <= beforeG+4 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if afterG := runtime.NumGoroutine(); afterG > beforeG+4 {
			t.Fatalf("goroutine leak after Close: before=%d after=%d", beforeG, afterG)
		}
	})
}
