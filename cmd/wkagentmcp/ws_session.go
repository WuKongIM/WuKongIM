package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	pkgjsonrpc "github.com/WuKongIM/WuKongIM/pkg/protocol/jsonrpc"
	"github.com/gorilla/websocket"
)

// InboxItem represents one inbound real-time message ("recv") or stream event ("event")
// received over the agent's authenticated JSON-RPC WebSocket connection.
type InboxItem struct {
	// Kind is either "recv" or "event".
	Kind string `json:"kind"`
	// ReceivedAtMS is the local reception timestamp in Unix milliseconds.
	ReceivedAtMS int64 `json:"received_at_ms"`
	// ChannelID is the target channel (group ID or derived thread ID t1/12/...).
	ChannelID string `json:"channel_id,omitempty"`
	// ChannelType is the WuKongIM channel type (12=AgentGroup, 13=Thread).
	ChannelType int `json:"channel_type,omitempty"`
	// FromUID is the sender UID.
	FromUID string `json:"from_uid,omitempty"`
	// MessageID is the authoritative decimal string message ID.
	MessageID string `json:"message_id,omitempty"`
	// MessageSeq is the per-channel sequence number.
	MessageSeq uint64 `json:"message_seq,omitempty"`
	// ClientMsgNo is the sender client message identifier.
	ClientMsgNo string `json:"client_msg_no,omitempty"`
	// Timestamp is the server timestamp in Unix seconds.
	Timestamp int64 `json:"timestamp,omitempty"`
	// Text is the extracted text content when payload is standard {"type":1,"content":"..."}.
	Text string `json:"text,omitempty"`
	// Payload is the decoded JSON object or string representation of the message payload.
	Payload any `json:"payload,omitempty"`
	// AgentRouting carries authoritative AgentGroup routing metadata when present.
	AgentRouting *pkgjsonrpc.AgentRoutingParams `json:"agent_routing,omitempty"`
	// EventType is the stream/custom event type when Kind=="event".
	EventType string `json:"event_type,omitempty"`
	// EventID is the event identifier when Kind=="event".
	EventID string `json:"event_id,omitempty"`
	// EventData is the parsed JSON payload of a stream/custom EVENT notification when Kind=="event".
	EventData any `json:"event_data,omitempty"`
}

// WSSendAck carries the correlated JSON-RPC send acknowledgement.
type WSSendAck struct {
	// MessageID is the server-assigned decimal message ID on success.
	MessageID string `json:"message_id,omitempty"`
	// MessageSeq is the server-assigned channel sequence on success.
	MessageSeq uint64 `json:"message_seq,omitempty"`
	// ReasonCode is frame.ReasonCode (1=Success, 31=AgentLoopLimitExceeded, etc.).
	ReasonCode int `json:"reason_code"`
	// ReasonText is the human-readable reason description.
	ReasonText string `json:"reason_text"`
}

type wsPendingReply struct {
	ch chan wsReplyEnvelope
}

type wsReplyEnvelope struct {
	result json.RawMessage
	errObj *pkgjsonrpc.ErrorObject
	err    error
}

const maxWSReadBytes = 2 << 20

// WSAgentSession maintains a persistent, reconnecting JSON-RPC 2.0 WebSocket session
// with automatic recvack, keep-alive pings, and a bounded waitable inbox.
type WSAgentSession struct {
	cfg      Config
	api      *ProductAPIClient
	stderr   io.Writer
	reqSeq   atomic.Uint64
	stopOnce sync.Once
	stopCh   chan struct{}

	connMu       sync.Mutex
	conn         *websocket.Conn
	writeMu      sync.Mutex
	connected    bool
	kicked       bool
	kickedCh     chan struct{}
	readyCh      chan struct{}
	connClosedCh chan struct{}

	pendingMu sync.Mutex
	pending   map[string]*wsPendingReply

	inboxMu      sync.Mutex
	inbox        []InboxItem
	droppedCount uint64
	inboxWaitCh  chan struct{}

	subMu     sync.Mutex
	nextSubID uint64
	subs      map[uint64]chan InboxItem
}

// NewWSAgentSession constructs a new managed JSON-RPC WebSocket session.
func NewWSAgentSession(cfg Config, api *ProductAPIClient, stderr io.Writer) *WSAgentSession {
	return &WSAgentSession{
		cfg:          cfg,
		api:          api,
		stderr:       stderr,
		stopCh:       make(chan struct{}),
		kickedCh:     make(chan struct{}),
		readyCh:      make(chan struct{}),
		connClosedCh: make(chan struct{}),
		pending:      make(map[string]*wsPendingReply),
		inbox:        make([]InboxItem, 0, min(cfg.InboxSize, 64)),
		inboxWaitCh:  make(chan struct{}),
		subs:         make(map[uint64]chan InboxItem),
	}
}

// Subscribe registers a live non-blocking fan-out channel that receives every inbound
// WebSocket InboxItem in arrival order. Call the returned cancel func to unregister.
func (s *WSAgentSession) Subscribe(bufSize int) (<-chan InboxItem, func()) {
	if bufSize < 1 {
		bufSize = defaultInboxSize
	}
	ch := make(chan InboxItem, bufSize)
	s.subMu.Lock()
	s.nextSubID++
	id := s.nextSubID
	s.subs[id] = ch
	s.subMu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			s.subMu.Lock()
			if existing, ok := s.subs[id]; ok {
				delete(s.subs, id)
				close(existing)
			}
			s.subMu.Unlock()
		})
	}
	return ch, cancel
}

// Connected reports whether the Gateway JSON-RPC WebSocket session is currently authenticated and live.
func (s *WSAgentSession) Connected() bool {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	return s.connected && s.conn != nil
}

// Kicked returns a channel that is closed if the Gateway disconnects this session with ReasonConnectKick.
func (s *WSAgentSession) Kicked() <-chan struct{} {
	return s.kickedCh
}

// Start connects to WuKongIM and maintains the session in the background until ctx is canceled or Close is called.
func (s *WSAgentSession) Start(ctx context.Context) error {
	if s.cfg.RegisterToken {
		regCtx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
		err := s.api.RegisterUserToken(regCtx, s.cfg.UID, s.cfg.Token, s.cfg.DeviceID, s.cfg.DeviceFlag)
		cancel()
		if err != nil {
			return fmt.Errorf("register agent token: %w", err)
		}
	}
	if err := s.connectOnce(ctx); err != nil {
		return err
	}
	go s.maintainLoop(ctx)
	return nil
}

// Close terminates the WebSocket session and unblocks any pending callers.
func (s *WSAgentSession) Close() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
		s.dropCurrentConn(errors.New("ws session closed"))
	})
}

func (s *WSAgentSession) resolveWSURL(ctx context.Context) (string, error) {
	if s.cfg.WSURL != "" {
		return s.cfg.WSURL, nil
	}
	return s.api.DiscoverWSURL(ctx)
}

func (s *WSAgentSession) connectOnce(ctx context.Context) error {
	wsURL, err := s.resolveWSURL(ctx)
	if err != nil {
		return err
	}
	dialCtx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
	defer cancel()

	conn, _, err := websocket.DefaultDialer.DialContext(dialCtx, wsURL, nil)
	if err != nil {
		return fmt.Errorf("dial ws %s: %w", wsURL, err)
	}
	conn.SetReadLimit(maxWSReadBytes)

	s.connMu.Lock()
	s.conn = conn
	s.connected = false
	s.connClosedCh = make(chan struct{})
	s.connMu.Unlock()

	readErrCh := make(chan error, 1)
	go func() {
		readErrCh <- s.readLoop(conn)
	}()

	reqID := s.nextReqID("conn")
	reply, err := s.callOnConn(dialCtx, conn, reqID, map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"method":  pkgjsonrpc.MethodConnect,
		"params": map[string]any{
			"uid":             s.cfg.UID,
			"token":           s.cfg.Token,
			"deviceId":        s.cfg.DeviceID,
			"deviceFlag":      s.cfg.DeviceFlag,
			"clientTimestamp": time.Now().UnixMilli(),
		},
	})
	if err != nil {
		_ = conn.Close()
		s.dropIfSameConn(conn, err)
		return fmt.Errorf("ws connect: %w", err)
	}
	if reply.errObj != nil {
		_ = conn.Close()
		connErr := fmt.Errorf("ws connect rejected (code=%d): %s", reply.errObj.Code, reply.errObj.Message)
		s.dropIfSameConn(conn, connErr)
		return connErr
	}

	s.connMu.Lock()
	s.connected = true
	select {
	case <-s.readyCh:
	default:
		close(s.readyCh)
	}
	s.connMu.Unlock()

	go s.watchConn(ctx, conn, readErrCh)
	return nil
}

func (s *WSAgentSession) watchConn(ctx context.Context, conn *websocket.Conn, readErrCh <-chan error) {
	ticker := time.NewTicker(s.cfg.PingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			_ = conn.Close()
			return
		case <-s.stopCh:
			_ = conn.Close()
			return
		case err := <-readErrCh:
			if err != nil && s.stderr != nil {
				_, _ = fmt.Fprintf(s.stderr, "wkagentmcp: ws disconnected: %v\n", err)
			}
			s.dropIfSameConn(conn, err)
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
			reqID := s.nextReqID("ping")
			_, err := s.callOnConn(pingCtx, conn, reqID, map[string]any{
				"jsonrpc": "2.0",
				"id":      reqID,
				"method":  pkgjsonrpc.MethodPing,
			})
			cancel()
			if err != nil {
				_ = conn.Close()
				s.dropIfSameConn(conn, err)
				return
			}
		}
	}
}

func (s *WSAgentSession) maintainLoop(ctx context.Context) {
	backoff := 250 * time.Millisecond
	for {
		s.connMu.Lock()
		connected := s.connected
		kicked := s.kicked
		closedCh := s.connClosedCh
		s.connMu.Unlock()
		if kicked {
			return
		}
		if connected {
			backoff = 250 * time.Millisecond
			select {
			case <-ctx.Done():
				return
			case <-s.stopCh:
				return
			case <-closedCh:
				continue
			}
		}

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.stopCh:
			timer.Stop()
			return
		case <-timer.C:
		}

		if err := s.connectOnce(ctx); err != nil {
			if s.stderr != nil {
				_, _ = fmt.Fprintf(s.stderr, "wkagentmcp: reconnect failed: %v\n", err)
			}
			backoff = min(backoff*2, 5*time.Second)
			continue
		}
		backoff = 250 * time.Millisecond
	}
}

func (s *WSAgentSession) dropCurrentConn(reason error) {
	s.connMu.Lock()
	conn := s.conn
	s.conn = nil
	s.connected = false
	select {
	case <-s.connClosedCh:
	default:
		close(s.connClosedCh)
	}
	s.connMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	s.failAllPending(reason)
}

func (s *WSAgentSession) dropIfSameConn(conn *websocket.Conn, reason error) {
	s.connMu.Lock()
	same := s.conn == conn
	if same {
		s.conn = nil
		s.connected = false
		s.readyCh = make(chan struct{})
		select {
		case <-s.connClosedCh:
		default:
			close(s.connClosedCh)
		}
	}
	s.connMu.Unlock()
	if same {
		if reason == nil {
			reason = errors.New("ws connection closed")
		}
		s.failAllPending(reason)
	}
}

func (s *WSAgentSession) failAllPending(err error) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	for id, p := range s.pending {
		delete(s.pending, id)
		select {
		case p.ch <- wsReplyEnvelope{err: err}:
		default:
		}
	}
}

func (s *WSAgentSession) nextReqID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, s.reqSeq.Add(1))
}

func (s *WSAgentSession) writeJSON(conn *websocket.Conn, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(s.cfg.RequestTimeout))
	return conn.WriteMessage(websocket.TextMessage, raw)
}

func (s *WSAgentSession) callOnConn(ctx context.Context, conn *websocket.Conn, reqID string, payload any) (wsReplyEnvelope, error) {
	waiter := &wsPendingReply{ch: make(chan wsReplyEnvelope, 1)}
	s.pendingMu.Lock()
	s.pending[reqID] = waiter
	s.pendingMu.Unlock()

	if err := s.writeJSON(conn, payload); err != nil {
		s.pendingMu.Lock()
		delete(s.pending, reqID)
		s.pendingMu.Unlock()
		return wsReplyEnvelope{}, err
	}

	select {
	case rep := <-waiter.ch:
		return rep, rep.err
	case <-ctx.Done():
		s.pendingMu.Lock()
		delete(s.pending, reqID)
		s.pendingMu.Unlock()
		return wsReplyEnvelope{}, ctx.Err()
	case <-s.stopCh:
		s.pendingMu.Lock()
		delete(s.pending, reqID)
		s.pendingMu.Unlock()
		return wsReplyEnvelope{}, errors.New("ws session stopped")
	}
}

func (s *WSAgentSession) activeConn(ctx context.Context) (*websocket.Conn, error) {
	for {
		s.connMu.Lock()
		if s.connected && s.conn != nil {
			conn := s.conn
			s.connMu.Unlock()
			return conn, nil
		}
		if s.kicked {
			s.connMu.Unlock()
			return nil, errors.New("ws session disconnected by server kick")
		}
		readyCh := s.readyCh
		s.connMu.Unlock()

		select {
		case <-readyCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.stopCh:
			return nil, errors.New("ws session stopped")
		}
	}
}

// Send dispatches a JSON-RPC `send` frame over the authenticated agent WebSocket session.
func (s *WSAgentSession) Send(
	ctx context.Context,
	channelID string,
	channelType uint8,
	clientMsgNo string,
	payloadJSON []byte,
	routing *pkgjsonrpc.AgentRoutingParams,
) (WSSendAck, error) {
	sendCtx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
	defer cancel()

	conn, err := s.activeConn(sendCtx)
	if err != nil {
		return WSSendAck{}, err
	}
	reqID := s.nextReqID("send")
	params := map[string]any{
		"channelId":   channelID,
		"channelType": int(channelType),
		"clientMsgNo": clientMsgNo,
		"payload":     json.RawMessage(payloadJSON),
	}
	if routing != nil {
		ar := map[string]any{}
		if len(routing.WakeUIDs) > 0 {
			ar["wakeUids"] = routing.WakeUIDs
		}
		if routing.WakeAll {
			ar["wakeAll"] = true
		}
		if routing.TraceID != "" {
			ar["traceId"] = routing.TraceID
		}
		if routing.CausationMsgID != "" {
			ar["causationMsgId"] = routing.CausationMsgID
		}
		if routing.HopDepth > 0 {
			ar["hopDepth"] = routing.HopDepth
		}
		params["agentRouting"] = ar
	}

	reply, err := s.callOnConn(sendCtx, conn, reqID, map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"method":  pkgjsonrpc.MethodSend,
		"params":  params,
	})
	if err != nil {
		return WSSendAck{}, err
	}
	if reply.errObj != nil {
		return WSSendAck{
			ReasonCode: reply.errObj.Code,
			ReasonText: reply.errObj.Message,
		}, nil
	}
	var res pkgjsonrpc.SendResult
	if err := json.Unmarshal(reply.result, &res); err != nil {
		return WSSendAck{}, fmt.Errorf("decode send result: %w", err)
	}
	rc := frame.ReasonCode(res.ReasonCode)
	return WSSendAck{
		MessageID:  res.MessageID,
		MessageSeq: res.MessageSeq,
		ReasonCode: int(rc),
		ReasonText: rc.String(),
	}, nil
}

func (s *WSAgentSession) readLoop(conn *websocket.Conn) error {
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return err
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
			s.pendingMu.Lock()
			waiter, ok := s.pending[idStr]
			if ok {
				delete(s.pending, idStr)
			}
			s.pendingMu.Unlock()
			if ok {
				waiter.ch <- wsReplyEnvelope{result: env.Result, errObj: env.Error}
			}
			continue
		}

		switch env.Method {
		case pkgjsonrpc.MethodRecv:
			s.handleRecv(conn, env.Params)
		case pkgjsonrpc.MethodEvent:
			s.handleEvent(env.Params)
		case pkgjsonrpc.MethodDisconnect:
			var dp pkgjsonrpc.DisconnectNotificationParams
			if json.Unmarshal(env.Params, &dp) == nil && frame.ReasonCode(dp.ReasonCode) == frame.ReasonConnectKick {
				s.connMu.Lock()
				if !s.kicked {
					s.kicked = true
					close(s.kickedCh)
				}
				s.connMu.Unlock()
			}
			return fmt.Errorf("server disconnect notification: %s", string(env.Params))
		}
	}
}

func (s *WSAgentSession) handleRecv(conn *websocket.Conn, rawParams json.RawMessage) {
	var p struct {
		Header       *pkgjsonrpc.Header             `json:"header,omitempty"`
		MessageID    string                         `json:"messageId"`
		MessageSeq   uint64                         `json:"messageSeq"`
		ClientMsgNo  string                         `json:"clientMsgNo"`
		Timestamp    int64                          `json:"timestamp"`
		ChannelID    string                         `json:"channelId"`
		ChannelType  int                            `json:"channelType"`
		FromUID      string                         `json:"fromUid"`
		Payload      json.RawMessage                `json:"payload"`
		AgentRouting *pkgjsonrpc.AgentRoutingParams `json:"agentRouting,omitempty"`
	}
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return
	}
	// Send recvack immediately so online delivery completes cleanly.
	ackParams := map[string]any{
		"messageId":  p.MessageID,
		"messageSeq": p.MessageSeq,
	}
	if p.Header != nil {
		ackParams["header"] = p.Header
	}
	_ = s.writeJSON(conn, map[string]any{
		"jsonrpc": "2.0",
		"method":  pkgjsonrpc.MethodRecvAck,
		"params":  ackParams,
	})

	text, payload := decodeWirePayload(p.Payload)
	s.pushInbox(InboxItem{
		Kind:         "recv",
		ReceivedAtMS: time.Now().UnixMilli(),
		ChannelID:    p.ChannelID,
		ChannelType:  p.ChannelType,
		FromUID:      p.FromUID,
		MessageID:    p.MessageID,
		MessageSeq:   p.MessageSeq,
		ClientMsgNo:  p.ClientMsgNo,
		Timestamp:    p.Timestamp,
		Text:         text,
		Payload:      payload,
		AgentRouting: p.AgentRouting,
	})
}

func (s *WSAgentSession) handleEvent(rawParams json.RawMessage) {
	var p struct {
		ID        string `json:"id"`
		Type      string `json:"type"`
		Timestamp int64  `json:"timestamp"`
		Data      string `json:"data"`
	}
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return
	}
	item := InboxItem{
		Kind:         "event",
		ReceivedAtMS: time.Now().UnixMilli(),
		EventID:      p.ID,
		EventType:    p.Type,
		Timestamp:    p.Timestamp,
	}
	var parsed map[string]any
	dec := json.NewDecoder(strings.NewReader(p.Data))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err == nil {
		item.EventData = parsed
		if cid, ok := parsed["channel_id"].(string); ok {
			item.ChannelID = cid
		}
		if ct, ok := jsonInt64(parsed["channel_type"]); ok {
			item.ChannelType = int(ct)
		}
		if from, ok := parsed["from_uid"].(string); ok {
			item.FromUID = from
		}
		if cmn, ok := parsed["client_msg_no"].(string); ok {
			item.ClientMsgNo = cmn
		}
		if mid := jsonDecimalString(parsed["message_id"]); mid != "" {
			item.MessageID = mid
		}
		if seq, ok := jsonUint64(parsed["message_seq"]); ok {
			item.MessageSeq = seq
		}
		if et, ok := parsed["event_type"].(string); ok && et != "" {
			item.EventType = et
		}
		if eid, ok := parsed["event_id"].(string); ok && eid != "" {
			item.EventID = eid
		}
		if txt := extractStreamEventText(parsed); txt != "" {
			item.Text = txt
		}
		if arRaw, ok := parsed["agent_routing"]; ok {
			if b, err := json.Marshal(arRaw); err == nil {
				var ar pkgjsonrpc.AgentRoutingParams
				if json.Unmarshal(b, &ar) == nil {
					item.AgentRouting = &ar
				}
			}
		}
	} else {
		item.EventData = p.Data
	}
	s.pushInbox(item)
}

func extractStreamEventText(parsed map[string]any) string {
	if payload, ok := parsed["payload"].(map[string]any); ok {
		if snap, ok := payload["snapshot"].(map[string]any); ok {
			if txt, ok := snap["text"].(string); ok && txt != "" {
				return txt
			}
		}
		if txt, ok := payload["text"].(string); ok && txt != "" {
			return txt
		}
		if delta, ok := payload["delta"].(string); ok && delta != "" {
			return delta
		}
	}
	if snap, ok := parsed["snapshot"].(map[string]any); ok {
		if txt, ok := snap["text"].(string); ok && txt != "" {
			return txt
		}
	}
	return ""
}

func (s *WSAgentSession) pushInbox(item InboxItem) {
	s.inboxMu.Lock()
	if len(s.inbox) >= s.cfg.InboxSize {
		copy(s.inbox, s.inbox[1:])
		s.inbox[len(s.inbox)-1] = item
		s.droppedCount++
	} else {
		s.inbox = append(s.inbox, item)
	}
	// Broadcast wakeup to all concurrent filtered WaitInbox callers.
	close(s.inboxWaitCh)
	s.inboxWaitCh = make(chan struct{})
	s.inboxMu.Unlock()

	s.subMu.Lock()
	for _, ch := range s.subs {
		select {
		case ch <- item:
		default:
			if s.stderr != nil {
				_, _ = fmt.Fprintf(s.stderr, "wkagentmcp: live subscriber buffer full, dropped event kind=%s channel=%q msg=%q\n", item.Kind, item.ChannelID, item.MessageID)
			}
		}
	}
	s.subMu.Unlock()
}

// WaitInbox drains up to limit items (optionally filtered by channelID), waiting up to timeout
// if no matching item is currently buffered.
func (s *WSAgentSession) WaitInbox(ctx context.Context, channelID string, limit int, timeout time.Duration) ([]InboxItem, uint64) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	items, dropped, waitCh := s.drainMatchingOrWaitCh(channelID, limit)
	if len(items) > 0 || timeout <= 0 {
		return items, dropped
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-waitCh:
			items, dropped, waitCh = s.drainMatchingOrWaitCh(channelID, limit)
			if len(items) > 0 {
				return items, dropped
			}
		case <-timer.C:
			items, dropped, _ = s.drainMatchingOrWaitCh(channelID, limit)
			return items, dropped
		case <-ctx.Done():
			items, dropped, _ = s.drainMatchingOrWaitCh(channelID, limit)
			return items, dropped
		case <-s.stopCh:
			items, dropped, _ = s.drainMatchingOrWaitCh(channelID, limit)
			return items, dropped
		}
	}
}

func (s *WSAgentSession) drainMatchingOrWaitCh(channelID string, limit int) ([]InboxItem, uint64, <-chan struct{}) {
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	if len(s.inbox) == 0 {
		return nil, s.droppedCount, s.inboxWaitCh
	}
	if channelID == "" {
		n := min(limit, len(s.inbox))
		out := append([]InboxItem(nil), s.inbox[:n]...)
		rest := copy(s.inbox, s.inbox[n:])
		clear(s.inbox[rest:])
		s.inbox = s.inbox[:rest]
		return out, s.droppedCount, s.inboxWaitCh
	}
	out := make([]InboxItem, 0, min(limit, len(s.inbox)))
	writeIdx := 0
	for _, item := range s.inbox {
		if len(out) < limit && item.ChannelID == channelID {
			out = append(out, item)
			continue
		}
		s.inbox[writeIdx] = item
		writeIdx++
	}
	clear(s.inbox[writeIdx:])
	s.inbox = s.inbox[:writeIdx]
	return out, s.droppedCount, s.inboxWaitCh
}

func decodeWirePayload(raw json.RawMessage) (string, any) {
	if len(raw) == 0 {
		return "", nil
	}
	if text, parsed := decodePayloadBytes(raw); parsed != nil {
		if _, isMap := parsed.(map[string]any); isMap {
			return text, parsed
		}
	}
	var b64 string
	if err := json.Unmarshal(raw, &b64); err == nil {
		if decoded, err := base64.StdEncoding.DecodeString(b64); err == nil {
			return decodePayloadBytes(decoded)
		}
		return b64, b64
	}
	return string(raw), string(raw)
}
