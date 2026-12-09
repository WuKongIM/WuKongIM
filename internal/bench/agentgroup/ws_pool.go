package agentgroup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	pkgjsonrpc "github.com/WuKongIM/WuKongIM/pkg/protocol/jsonrpc"
	"github.com/gorilla/websocket"
)

const maxBenchWSReadBytes = 2 << 20

type wsReply struct {
	result json.RawMessage
	errObj *pkgjsonrpc.ErrorObject
	err    error
}

type recvObserver func(role memberRole, memberIdx int, clientMsgNo string, recvAt time.Time)

// wsMemberConn manages one authenticated JSON-RPC 2.0 WebSocket subscriber/sender connection.
type wsMemberConn struct {
	uid       string
	token     string
	deviceID  string
	role      memberRole
	memberIdx int
	timeout   time.Duration

	conn    *websocket.Conn
	writeMu sync.Mutex

	pendingMu sync.Mutex
	pending   map[string]chan wsReply
	reqSeq    atomic.Uint64

	observerMu sync.RWMutex
	observer   recvObserver

	stopOnce sync.Once
	stopCh   chan struct{}
}

func dialWSMemberConn(
	ctx context.Context,
	wsURL string,
	uid string,
	token string,
	deviceID string,
	role memberRole,
	memberIdx int,
	timeout time.Duration,
) (*wsMemberConn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dialer := websocket.Dialer{
		HandshakeTimeout: timeout,
		ReadBufferSize:   8192,
		WriteBufferSize:  8192,
	}
	conn, _, err := dialer.DialContext(dialCtx, wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("dial ws %s: %w", wsURL, err)
	}
	conn.SetReadLimit(maxBenchWSReadBytes)

	mc := &wsMemberConn{
		uid:       uid,
		token:     token,
		deviceID:  deviceID,
		role:      role,
		memberIdx: memberIdx,
		timeout:   timeout,
		conn:      conn,
		pending:   make(map[string]chan wsReply, 8),
		stopCh:    make(chan struct{}),
	}

	go mc.readLoop()

	reqID := mc.nextReqID("c")
	reply, err := mc.call(dialCtx, reqID, map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"method":  pkgjsonrpc.MethodConnect,
		"params": map[string]any{
			"uid":             uid,
			"token":           token,
			"deviceId":        deviceID,
			"deviceFlag":      int(pkgjsonrpc.DeviceWeb),
			"clientTimestamp": time.Now().UnixMilli(),
		},
	})
	if err != nil {
		mc.Close()
		return nil, fmt.Errorf("ws connect %s: %w", uid, err)
	}
	if reply.errObj != nil {
		mc.Close()
		return nil, fmt.Errorf("ws connect %s rejected (code=%d): %s", uid, reply.errObj.Code, reply.errObj.Message)
	}
	return mc, nil
}

func (c *wsMemberConn) SetObserver(fn recvObserver) {
	c.observerMu.Lock()
	c.observer = fn
	c.observerMu.Unlock()
}

func (c *wsMemberConn) Close() {
	c.stopOnce.Do(func() {
		close(c.stopCh)
		_ = c.conn.Close()
		c.failPending(errors.New("ws connection closed"))
	})
}

func (c *wsMemberConn) Ping(ctx context.Context) error {
	pingCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	reqID := c.nextReqID("p")
	reply, err := c.call(pingCtx, reqID, map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"method":  pkgjsonrpc.MethodPing,
	})
	if err != nil {
		return err
	}
	if reply.errObj != nil {
		return fmt.Errorf("ping error code=%d: %s", reply.errObj.Code, reply.errObj.Message)
	}
	return nil
}

// Send dispatches a JSON-RPC `send` frame with AgentRouting metadata and waits for SENDACK.
func (c *wsMemberConn) Send(
	ctx context.Context,
	channelID string,
	clientMsgNo string,
	payloadJSON []byte,
	wakeUIDs []string,
	wakeAll bool,
	traceID string,
) (time.Duration, error) {
	sendCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	ar := map[string]any{}
	if len(wakeUIDs) > 0 {
		ar["wakeUids"] = wakeUIDs
	}
	if wakeAll {
		ar["wakeAll"] = true
	}
	if traceID != "" {
		ar["traceId"] = traceID
	}

	reqID := c.nextReqID("s")
	started := time.Now()
	reply, err := c.call(sendCtx, reqID, map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"method":  pkgjsonrpc.MethodSend,
		"params": map[string]any{
			"channelId":    channelID,
			"channelType":  int(frame.ChannelTypeAgentGroup),
			"clientMsgNo":  clientMsgNo,
			"payload":      json.RawMessage(payloadJSON),
			"agentRouting": ar,
		},
	})
	dur := time.Since(started)
	if err != nil {
		return dur, err
	}
	if reply.errObj != nil {
		return dur, fmt.Errorf("send rpc error code=%d: %s", reply.errObj.Code, reply.errObj.Message)
	}
	var res pkgjsonrpc.SendResult
	if err := json.Unmarshal(reply.result, &res); err != nil {
		return dur, fmt.Errorf("decode sendack: %w", err)
	}
	rc := frame.ReasonCode(res.ReasonCode)
	if rc != frame.ReasonSuccess {
		return dur, fmt.Errorf("sendack rejected reason_code=%d (%s)", res.ReasonCode, rc.String())
	}
	return dur, nil
}

func (c *wsMemberConn) nextReqID(prefix string) string {
	return fmt.Sprintf("%s%d", prefix, c.reqSeq.Add(1))
}

func (c *wsMemberConn) writeJSON(payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(c.timeout))
	return c.conn.WriteMessage(websocket.TextMessage, raw)
}

func (c *wsMemberConn) call(ctx context.Context, reqID string, payload any) (wsReply, error) {
	ch := make(chan wsReply, 1)
	c.pendingMu.Lock()
	select {
	case <-c.stopCh:
		c.pendingMu.Unlock()
		return wsReply{}, errors.New("ws connection closed")
	default:
		c.pending[reqID] = ch
	}
	c.pendingMu.Unlock()

	if err := c.writeJSON(payload); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, reqID)
		c.pendingMu.Unlock()
		return wsReply{}, err
	}

	select {
	case rep := <-ch:
		return rep, rep.err
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, reqID)
		c.pendingMu.Unlock()
		return wsReply{}, ctx.Err()
	case <-c.stopCh:
		return wsReply{}, errors.New("ws connection closed")
	}
}

func (c *wsMemberConn) failPending(err error) {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	for id, ch := range c.pending {
		delete(c.pending, id)
		select {
		case ch <- wsReply{err: err}:
		default:
		}
	}
}

func (c *wsMemberConn) readLoop() {
	defer func() {
		c.failPending(errors.New("ws read loop ended"))
	}()
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var env struct {
			ID     json.RawMessage         `json:"id"`
			Method string                  `json:"method"`
			Params json.RawMessage         `json:"params"`
			Result json.RawMessage         `json:"result"`
			Error  *pkgjsonrpc.ErrorObject `json:"error"`
		}
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		if len(env.ID) > 0 && string(env.ID) != "null" && env.Method == "" {
			var idStr string
			if err := json.Unmarshal(env.ID, &idStr); err != nil {
				idStr = string(env.ID)
			}
			c.pendingMu.Lock()
			ch, ok := c.pending[idStr]
			if ok {
				delete(c.pending, idStr)
			}
			c.pendingMu.Unlock()
			if ok {
				ch <- wsReply{result: env.Result, errObj: env.Error}
			}
			continue
		}
		if env.Method == pkgjsonrpc.MethodRecv {
			c.handleRecv(env.Params)
		}
	}
}

func (c *wsMemberConn) handleRecv(rawParams json.RawMessage) {
	recvAt := time.Now()
	var p struct {
		Header      *pkgjsonrpc.Header `json:"header,omitempty"`
		MessageID   string             `json:"messageId"`
		MessageSeq  uint64             `json:"messageSeq"`
		ClientMsgNo string             `json:"clientMsgNo"`
	}
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return
	}
	ackParams := map[string]any{
		"messageId":  p.MessageID,
		"messageSeq": p.MessageSeq,
	}
	if p.Header != nil {
		ackParams["header"] = p.Header
	}
	_ = c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  pkgjsonrpc.MethodRecvAck,
		"params":  ackParams,
	})

	c.observerMu.RLock()
	obs := c.observer
	c.observerMu.RUnlock()
	if obs != nil {
		obs(c.role, c.memberIdx, p.ClientMsgNo, recvAt)
	}
}
