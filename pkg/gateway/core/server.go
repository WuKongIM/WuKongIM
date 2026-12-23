package core

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/protocol"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

var (
	ErrNilRegistry       = errors.New("gateway/core: nil registry")
	ErrNilOptions        = errors.New("gateway/core: nil options")
	ErrDecodeNoProgress  = errors.New("gateway/core: decode returned frames without consuming bytes")
	ErrInvalidDecodeStep = errors.New("gateway/core: decode consumed invalid byte count")
)

const (
	authStatusOK   = "ok"
	authStatusFail = "fail"

	authFailureNone                    = "none"
	authFailureQueueFull               = "auth_queue_full"
	authFailureUnknown                 = "unknown"
	authFailureProtocolViolation       = "protocol_violation"
	authFailureAuthenticatorError      = "authenticator_error"
	authFailureActivationError         = "activation_error"
	authFailureActivationRouteNotReady = "activation_route_not_ready"
	authFailureActivationNotLeader     = "activation_not_leader"
	authFailureActivationStaleRoute    = "activation_stale_route"
	authFailureActivationCtxCanceled   = "activation_context_canceled"
	authFailureActivationCtxDeadline   = "activation_context_deadline"
	authFailureConnackAuthFail         = "connack_auth_fail"
	authFailureConnackBan              = "connack_ban"
	authFailureConnackClientKeyEmpty   = "connack_client_key_empty"
	authFailureConnackRateLimit        = "connack_rate_limit"
	authFailureConnackSystemError      = "connack_system_error"
	authFailureConnackProtocolUpgrade  = "connack_protocol_upgrade_required"
	authFailureConnackNonSuccessReason = "connack_non_success"
	authFailureConnackWriteError       = "connack_write_error"
)

type Server struct {
	registry   *Registry
	options    gatewaytypes.Options
	dispatcher dispatcher
	sessions   *session.Manager

	// packetBytes accounts for independent auth and dispatch work until completion.
	packetBytes   atomic.Int64
	nextSessionID atomic.Uint64
	accepting     atomic.Bool

	lifecycleMu sync.Mutex
	mu          sync.RWMutex
	started     bool
	stopped     bool
	listeners   []*listenerRuntime
	states      map[connKey]*sessionState

	// idleTracker schedules read-idle deadlines without scanning all live sessions.
	idleTracker *idleTracker
	// idleMonitorStop stops the shared idle monitor when idle timeouts are enabled.
	idleMonitorStop chan struct{}
	// async owns gateway auth and SEND executors backed by the shared async runtime.
	async    atomic.Pointer[asyncRuntime]
	workerWG sync.WaitGroup
}

type listenerRuntime struct {
	options       gatewaytypes.ListenerOptions
	factory       transport.Factory
	adapter       protocol.Adapter
	packetAdapter protocol.PacketAdapter
	// webSocket declares protocol wire requirements for the transport binding.
	webSocket protocol.WebSocketPolicy
	// auth declares the selected wire protocol's CONNECT handshake requirement.
	auth    protocol.ConnectAuthenticationPolicy
	tracker protocol.ReplyTokenTracker
	// ownsDecodedFrames allows SEND async dispatch to retain decoded payload bytes without copying.
	ownsDecodedFrames bool
	listener          transport.Listener
	eventNetwork      string
	eventProtocol     string
}

type connKey struct {
	listener string
	connID   uint64
}

type sessionState struct {
	server         *Server
	listener       *listenerRuntime
	conn           transport.Conn
	session        session.Session
	key            connKey
	closeSessionFn func(gatewaytypes.CloseReason, error)

	inboundMu    sync.Mutex
	inbound      []byte
	decodeBuf    [8]frame.Frame
	decodeRelBuf [8]gatewaytypes.FrameReleaser

	metaMu           sync.RWMutex
	closeReasonValue gatewaytypes.CloseReason
	// closeErrs preserves close errors until lifecycle callbacks are safe to emit.
	closeErrs []error
	// closeNotified prevents duplicate OnSessionError/OnSessionClose callbacks.
	closeNotified bool
	closing       bool
	authenticated bool
	authPending   bool
	authRequired  bool
	// openPending gates post-CONNACK frames while the successful authentication
	// worker finishes the write and starts OnSessionOpen.
	openPending    bool
	openDispatched bool
	openCompleted  bool
	openDone       chan struct{}

	closeOnce sync.Once
	// idleHeapIdxPlusOne stores this session's 1-based position in idleTracker.heap
	// (0 means untracked); packed into closeOnce trailing padding, protected by idleTracker.mu.
	idleHeapIdxPlusOne int32
	closedCh           chan struct{}

	requestContext       context.Context
	cancelRequestContext context.CancelFunc

	lastReadActivity atomic.Int64
	// readIdleOverride holds an immutable protocol-negotiated timeout, if any.
	readIdleOverride atomic.Pointer[time.Duration]
}

// SessionSummary contains aggregate gateway session counts for drain safety.
type SessionSummary struct {
	// GatewaySessions counts all sessions currently tracked by gateway core.
	GatewaySessions int
	// SessionsByListener groups tracked sessions by listener name.
	SessionsByListener map[string]int
	// AcceptingNewSessions reports whether new connection admission is enabled.
	AcceptingNewSessions bool
}

func NewServer(registry *Registry, opts *gatewaytypes.Options) (*Server, error) {
	if registry == nil {
		return nil, ErrNilRegistry
	}
	if opts == nil {
		return nil, ErrNilOptions
	}

	cfg := gatewaytypes.Options{
		Handler:        opts.Handler,
		PacketHandler:  opts.PacketHandler,
		Authenticator:  opts.Authenticator,
		Observer:       opts.Observer,
		DefaultSession: opts.DefaultSession,
		Runtime:        opts.Runtime,
		Transport:      opts.Transport,
		Listeners:      append([]gatewaytypes.ListenerOptions(nil), opts.Listeners...),
		Logger:         opts.Logger,
	}
	if cfg.Logger == nil {
		cfg.Logger = wklog.NewNop()
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	listeners := make([]*listenerRuntime, 0, len(cfg.Listeners))
	for _, listener := range cfg.Listeners {
		factory, err := registry.Transport(listener.Transport)
		if err != nil {
			return nil, err
		}
		packetAdapter := registry.packetProtocol(listener.Protocol)
		var adapter protocol.Adapter
		if packetAdapter == nil {
			adapter, err = registry.Protocol(listener.Protocol)
			if err != nil {
				return nil, err
			}
			if cfg.Handler == nil {
				return nil, gatewaytypes.ErrNilHandler
			}
		} else if cfg.PacketHandler == nil {
			return nil, gatewaytypes.ErrNilHandler
		}

		runtime := &listenerRuntime{
			options:       listener,
			factory:       factory,
			adapter:       adapter,
			packetAdapter: packetAdapter,
			eventNetwork:  connectionEventNetwork(listener.Network),
			eventProtocol: connectionEventProtocol(listener.Network),
		}
		if policy, ok := packetAdapter.(protocol.WebSocketPolicyProvider); ok {
			runtime.webSocket = policy.WebSocketPolicy()
		} else if policy, ok := adapter.(protocol.WebSocketPolicyProvider); ok {
			runtime.webSocket = policy.WebSocketPolicy()
		}
		if tracker, ok := adapter.(protocol.ReplyTokenTracker); ok {
			runtime.tracker = tracker
		}
		if policy, ok := adapter.(protocol.ConnectAuthenticationPolicy); ok {
			runtime.auth = policy
		}
		if owner, ok := adapter.(protocol.DecodedFrameOwner); ok && owner.OwnsDecodedFrames() {
			runtime.ownsDecodedFrames = true
		}
		listeners = append(listeners, runtime)
	}

	var idleTracker *idleTracker
	if cfg.DefaultSession.IdleTimeout > 0 {
		idleTracker = newIdleTracker(cfg.DefaultSession.IdleTimeout)
	}
	if idleTracker == nil {
		for _, listener := range listeners {
			if listener.packetAdapter != nil {
				idleTracker = newIdleTracker(0)
				break
			}
		}
	}

	srv := &Server{
		registry:    registry,
		options:     cfg,
		dispatcher:  newDispatcher(cfg.Handler),
		sessions:    session.NewManager(),
		listeners:   listeners,
		states:      make(map[connKey]*sessionState),
		idleTracker: idleTracker,
	}
	srv.accepting.Store(true)
	return srv, nil
}

func (s *Server) Start() error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return gatewaytypes.ErrGatewayClosed
	}
	if s.started {
		s.mu.Unlock()
		return nil
	}
	s.started = true
	runtimes := append([]*listenerRuntime(nil), s.listeners...)
	s.mu.Unlock()

	if err := s.buildListeners(runtimes); err != nil {
		s.mu.Lock()
		s.started = false
		s.mu.Unlock()
		return err
	}

	async, err := newAsyncRuntime(s)
	if err != nil {
		s.rollbackRuntimeListeners(runtimes)
		s.mu.Lock()
		s.started = false
		s.mu.Unlock()
		return err
	}
	s.async.Store(async)
	for _, runtime := range runtimes {
		if err := runtime.listener.Start(); err != nil {
			s.listenerError(runtime, err)
			s.rollbackRuntimeListeners(runtimes)
			if stopped := s.async.Swap(nil); stopped != nil {
				stopped.stop()
			}
			s.mu.Lock()
			s.started = false
			s.mu.Unlock()
			return err
		}
	}

	s.startIdleMonitor()
	return nil
}

func (s *Server) buildListeners(runtimes []*listenerRuntime) error {
	type listenerGroup struct {
		factory  transport.Factory
		runtimes []*listenerRuntime
	}

	groups := make([]listenerGroup, 0, len(runtimes))
	groupIndex := make(map[string]int, len(runtimes))
	for _, runtime := range runtimes {
		name := runtime.factory.Name()
		idx, ok := groupIndex[name]
		if !ok {
			idx = len(groups)
			groupIndex[name] = idx
			groups = append(groups, listenerGroup{factory: runtime.factory})
		}
		groups[idx].runtimes = append(groups[idx].runtimes, runtime)
	}

	built := make([]transport.Listener, 0, len(runtimes))
	for _, group := range groups {
		specs := make([]transport.ListenerSpec, 0, len(group.runtimes))
		for _, runtime := range group.runtimes {
			runtime := runtime
			specs = append(specs, transport.ListenerSpec{
				Options: transport.ListenerOptions{
					Name:                      runtime.options.Name,
					Network:                   runtime.options.Network,
					Address:                   runtime.options.Address,
					Path:                      runtime.options.Path,
					WebSocketSubprotocol:      runtime.webSocket.Subprotocol,
					WebSocketBinaryOnly:       runtime.webSocket.BinaryOnly,
					ProxyProtocolTrustedCIDRs: runtime.options.ProxyProtocolTrustedCIDRs,
					MaxPendingBytes:           s.options.DefaultSession.MaxInboundBytes,
					MaxOutboundBytes:          int64(s.options.DefaultSession.MaxOutboundBytes),
					Observer:                  s.transportPressureObserver(),
					OnError: func(err error) {
						s.listenerError(runtime, err)
					},
					Logger: s.options.Logger.Named("transport").Named(runtime.options.Name),
				},
				Handler: &connHandler{server: s, listener: runtime},
			})
		}

		listeners, err := group.factory.Build(specs)
		if err != nil {
			s.rollbackStart(built)
			return err
		}
		if len(listeners) != len(group.runtimes) {
			s.rollbackStart(built)
			return fmt.Errorf("gateway/core: transport %q built %d listeners for %d specs", group.factory.Name(), len(listeners), len(group.runtimes))
		}
		for i, runtime := range group.runtimes {
			runtime.listener = listeners[i]
		}
		built = append(built, listeners...)
	}

	return nil
}

func (s *Server) Stop() error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.stopped = true

	listeners := make([]transport.Listener, 0, len(s.listeners))
	for _, runtime := range s.listeners {
		if runtime.listener != nil {
			listeners = append(listeners, runtime.listener)
		}
	}

	states := make([]*sessionState, 0, len(s.states))
	for _, state := range s.states {
		states = append(states, state)
	}
	idleMonitorStop := s.idleMonitorStop
	s.idleMonitorStop = nil
	async := s.async.Swap(nil)
	s.mu.Unlock()

	if idleMonitorStop != nil {
		close(idleMonitorStop)
	}

	var firstErr error
	for _, listener := range listeners {
		if err := listener.Stop(); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	for _, state := range states {
		state.close(gatewaytypes.CloseReasonServerStop, nil)
	}
	if async != nil {
		async.stop()
	}
	s.workerWG.Wait()

	return firstErr
}

// DrainSends closes new SEND admission and waits for already accepted SEND
// mailbox work to finish. Caller cancellation stops only this wait; accepted
// work continues in the background and a later call resumes the same drain.
func (s *Server) DrainSends(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return s.asyncRuntime().drainSends(ctx)
}

func (s *Server) asyncRuntime() *asyncRuntime {
	if s == nil {
		return nil
	}
	return s.async.Load()
}

type connHandler struct {
	server   *Server
	listener *listenerRuntime
}

func (h *connHandler) OnOpen(conn transport.Conn) error {
	if h == nil || h.server == nil {
		return nil
	}
	return h.server.onOpen(h.listener, conn)
}

func (h *connHandler) OnData(conn transport.Conn, data []byte) error {
	if h == nil || h.server == nil {
		return nil
	}
	return h.server.onData(h.listener, conn, data)
}

func (h *connHandler) OnClose(conn transport.Conn, err error) {
	if h == nil || h.server == nil {
		return
	}
	h.server.onClose(h.listener, conn, err)
}

func (s *Server) onOpen(listener *listenerRuntime, conn transport.Conn) error {
	if listener == nil || conn == nil {
		return nil
	}
	if !s.AcceptingNewSessions() {
		_ = conn.Close()
		return nil
	}

	state := &sessionState{
		server:   s,
		listener: listener,
		conn:     conn,
		key: connKey{
			listener: listener.options.Name,
			connID:   conn.ID(),
		},
		closedCh: make(chan struct{}),
	}
	state.requestContext, state.cancelRequestContext = context.WithCancel(context.Background())
	state.closeSessionFn = state.close
	state.touchReadActivity()

	sess := session.New(session.Config{
		ID:         s.nextSessionID.Add(1),
		Listener:   listener.options.Name,
		RemoteAddr: conn.RemoteAddr(),
		LocalAddr:  conn.LocalAddr(),
		WriteFrameFn: func(f frame.Frame, meta session.OutboundMeta) error {
			return s.encodeAndWrite(state, f, meta)
		},
		WritePacketFn:          func(p any, meta session.OutboundMeta) error { return s.encodeAndWritePacket(state, p, meta) },
		SynchronousFrameEncode: true,
	})

	if peer, ok := conn.(transport.PeerAddress); ok {
		sess.SetValue(gatewaytypes.SessionValuePeerAddr, peer.PeerAddr())
	}
	state.session = sess
	if listener.options.Protocol != "wsmux" {
		state.session.SetValue(gatewaytypes.SessionValueProtocolName, listener.options.Protocol)
	}
	s.registerState(state)
	s.observeConnectionOpen(state)

	if err := listener.onOpen(sess); err != nil {
		state.close(gatewaytypes.CloseReasonProtocolError, err)
		return nil
	}

	if err := s.syncSessionProtocol(state); err != nil {
		s.handleHandlerError(state, err)
	}
	if state.isClosed() {
		return nil
	}

	return nil
}

func (s *Server) onData(listener *listenerRuntime, conn transport.Conn, data []byte) error {
	if listener == nil || conn == nil {
		return nil
	}
	if listener.packetAdapter != nil {
		return s.onPacketData(listener, conn, data)
	}

	state := s.state(listener.options.Name, conn.ID())
	if state == nil || state.isClosed() {
		return nil
	}

	state.inboundMu.Lock()
	defer state.inboundMu.Unlock()

	if state.isClosed() {
		return nil
	}

	state.touchReadActivity()
	if len(state.inbound) == 0 {
		if limit := s.options.DefaultSession.MaxInboundBytes; limit > 0 && len(data) > limit {
			state.close(gatewaytypes.CloseReasonInboundOverflow, gatewaytypes.ErrInboundOverflow)
			return nil
		}

		frames, releasers, consumed, ok := s.decodeInboundFramesInto(listener, state, data, state.decodeBuf[:0], state.decodeRelBuf[:0])
		if state.isClosed() {
			releaseFrameReleasers(releasers)
			clear(frames)
			clear(releasers)
			return nil
		}
		if !ok {
			releaseFrameReleasers(releasers)
			clear(frames)
			clear(releasers)
			state.inbound = append(state.inbound, data...)
			return nil
		}
		if err := s.syncSessionProtocol(state); err != nil {
			s.handleHandlerError(state, err)
			if state.isClosed() {
				releaseFrameReleasers(releasers)
				clear(frames)
				clear(releasers)
				return nil
			}
		}
		s.dispatchInboundFrames(listener, state, frames, releasers)
		clear(frames)
		clear(releasers)
		if state.isClosed() || consumed == len(data) {
			return nil
		}
		state.inbound = append(state.inbound, data[consumed:]...)
	} else {
		state.inbound = append(state.inbound, data...)
	}

	if limit := s.options.DefaultSession.MaxInboundBytes; limit > 0 && len(state.inbound) > limit {
		state.close(gatewaytypes.CloseReasonInboundOverflow, gatewaytypes.ErrInboundOverflow)
		return nil
	}

	for !state.isClosed() {
		frames, releasers, consumed, ok := s.decodeInboundFramesInto(listener, state, state.inbound, state.decodeBuf[:0], state.decodeRelBuf[:0])
		if state.isClosed() || !ok {
			releaseFrameReleasers(releasers)
			clear(frames)
			clear(releasers)
			return nil
		}
		if err := s.syncSessionProtocol(state); err != nil {
			s.handleHandlerError(state, err)
			if state.isClosed() {
				releaseFrameReleasers(releasers)
				clear(frames)
				clear(releasers)
				return nil
			}
		}

		if consumed == len(state.inbound) {
			state.inbound = nil
		} else {
			state.inbound = state.inbound[consumed:]
		}
		s.dispatchInboundFrames(listener, state, frames, releasers)
		clear(frames)
		clear(releasers)
	}

	return nil
}

type frameIntoDecoder interface {
	DecodeInto(session.Session, []byte, []frame.Frame) ([]frame.Frame, int, error)
}

type frameIntoWithReleasersDecoder interface {
	DecodeIntoWithReleasers(session.Session, []byte, []frame.Frame, []gatewaytypes.FrameReleaser) ([]frame.Frame, []gatewaytypes.FrameReleaser, int, error)
}

func releaseFrameReleasers(releasers []gatewaytypes.FrameReleaser) {
	for _, r := range releasers {
		if r != nil {
			r.ReleaseFrame()
		}
	}
}

func (s *Server) decodeInboundFramesInto(listener *listenerRuntime, state *sessionState, data []byte, dst []frame.Frame, relDst []gatewaytypes.FrameReleaser) ([]frame.Frame, []gatewaytypes.FrameReleaser, int, bool) {
	var (
		frames    []frame.Frame
		releasers []gatewaytypes.FrameReleaser
		consumed  int
		err       error
	)
	if withRel, ok := listener.adapter.(frameIntoWithReleasersDecoder); ok && (s.dispatcher.deferredHandler != nil || s.dispatcher.releaseRecvack) {
		frames, releasers, consumed, err = withRel.DecodeIntoWithReleasers(state.session, data, dst, relDst)
	} else if into, ok := listener.adapter.(frameIntoDecoder); ok {
		frames, consumed, err = into.DecodeInto(state.session, data, dst)
	} else {
		frames, consumed, err = listener.adapter.Decode(state.session, data)
	}
	if err != nil {
		releaseFrameReleasers(releasers)
		state.close(gatewaytypes.CloseReasonProtocolError, err)
		return nil, nil, 0, false
	}
	if consumed < 0 || consumed > len(data) {
		releaseFrameReleasers(releasers)
		state.close(gatewaytypes.CloseReasonProtocolError, ErrInvalidDecodeStep)
		return nil, nil, 0, false
	}
	if consumed == 0 && len(frames) == 0 {
		releaseFrameReleasers(releasers)
		return nil, nil, 0, false
	}
	if consumed == 0 {
		releaseFrameReleasers(releasers)
		state.close(gatewaytypes.CloseReasonProtocolError, ErrDecodeNoProgress)
		return nil, nil, 0, false
	}
	return frames, releasers, consumed, true
}

func (s *Server) dispatchInboundFrames(listener *listenerRuntime, state *sessionState, frames []frame.Frame, releasers []gatewaytypes.FrameReleaser) {
	tokens := s.replyTokens(listener, state.session, len(frames))
	releaseRemaining := func(from int) {
		if from < len(releasers) {
			releaseFrameReleasers(releasers[from:])
		}
	}
	for i, f := range frames {
		var rel gatewaytypes.FrameReleaser
		if i < len(releasers) {
			rel = releasers[i]
		}
		replyToken := ""
		if i < len(tokens) {
			replyToken = tokens[i]
		}
		handled, err := s.handleAuthFrame(state, replyToken, f, i+1 < len(frames))
		if err != nil {
			if rel != nil {
				rel.ReleaseFrame()
			}
			s.handleHandlerError(state, err)
			if state.isClosed() {
				releaseRemaining(i + 1)
				return
			}
			continue
		}
		if handled {
			if rel != nil {
				rel.ReleaseFrame()
			}
			if state.isClosed() {
				releaseRemaining(i + 1)
				return
			}
			continue
		}
		state.waitOpenComplete()
		if state.isClosed() {
			releaseRemaining(i)
			return
		}
		s.observeFrameIn(state, f)
		if send, ok := isSendPacket(f); ok {
			s.dispatchSendFrameAsyncWithReleaser(state, replyToken, send, rel)
			continue
		}
		err = s.dispatchFrame(state, replyToken, f)
		if rel != nil && s.dispatcher.releaseRecvack {
			if _, ok := f.(*frame.RecvackPacket); ok {
				rel.ReleaseFrame()
			}
		}
		if err != nil {
			s.handleHandlerError(state, err)
			if state.isClosed() {
				releaseRemaining(i + 1)
				return
			}
		}
	}
}

func isSendPacket(f frame.Frame) (*frame.SendPacket, bool) {
	send, ok := f.(*frame.SendPacket)
	if !ok {
		return nil, false
	}
	return send, true
}

func cloneAsyncSendFrame(send *frame.SendPacket, ownsDecodedFrames bool) frame.Frame {
	if send == nil {
		return nil
	}
	cloned := *send
	if ownsDecodedFrames {
		cloned.Payload = send.Payload[:len(send.Payload):len(send.Payload)]
	} else {
		cloned.Payload = append([]byte(nil), send.Payload...)
	}
	return &cloned
}

func (s *Server) dispatchSendFrameAsync(state *sessionState, replyToken string, send *frame.SendPacket) {
	s.dispatchSendFrameAsyncWithReleaser(state, replyToken, send, nil)
}

func (s *Server) dispatchSendFrameAsyncWithReleaser(state *sessionState, replyToken string, send *frame.SendPacket, rel gatewaytypes.FrameReleaser) {
	if s == nil {
		if rel != nil {
			rel.ReleaseFrame()
		}
		return
	}

	runtime := s.asyncRuntime()
	var queue *sendExecutor
	if runtime != nil {
		queue = runtime.send
	}
	accepted := runtime != nil && runtime.submitOwnedSendWithReleaser(state, replyToken, send, rel)
	s.observeAsyncSendAdmission(queue, accepted)
	if accepted {
		s.observeAsyncSendQueue(queue)
		return
	}
	s.observeAsyncSendQueue(queue)
	// A full but running executor is per-SEND backpressure: reject only this
	// frame with a retryable system-busy SENDACK and keep the session open.
	// A missing or stopping executor still closes the session.
	if send != nil && runtime != nil && runtime.send != nil && !runtime.send.closed.Load() {
		ack := &frame.SendackPacket{ClientSeq: send.ClientSeq, ClientMsgNo: send.ClientMsgNo, ReasonCode: frame.ReasonSystemBusy}
		err := s.writeImmediateFrame(state, replyToken, ack)
		if rel != nil {
			rel.ReleaseFrame()
		}
		if err == nil {
			return
		}
	} else if rel != nil {
		rel.ReleaseFrame()
	}
	state.close(gatewaytypes.CloseReasonAsyncDispatchQueueFull, gatewaytypes.ErrAsyncDispatchQueueFull)
}

func (s *Server) dispatchFrame(state *sessionState, replyToken string, f frame.Frame, tokens ...sendtrace.AttemptToken) error {
	start := time.Now()
	var err error
	if len(tokens) > 0 && tokens[0].Valid() && s.dispatcher.handler != nil {
		ctx := s.dispatcher.context(state, replyToken, state.closeReason(), sendtrace.WithGatewayAttempt(s.dispatcher.requestContext(state), tokens[0]))
		err = s.dispatcher.handler.OnFrame(ctx, f)
	} else {
		err = s.dispatcher.frame(state, replyToken, f)
	}
	s.observeFrameHandled(state, f, time.Since(start), err)
	return err
}

func (s *Server) handleAuthFrame(state *sessionState, replyToken string, f frame.Frame, hasBatchTail bool) (bool, error) {
	if state == nil || !state.requiresAuth() {
		return false, nil
	}
	if state.isAuthenticated() {
		return false, nil
	}
	if state.isAuthPending() {
		s.observeAuth(state, authStatusFail, authFailureProtocolViolation, 0)
		state.close(gatewaytypes.CloseReasonPolicyViolation, nil)
		return true, nil
	}

	start := time.Now()
	connect, ok := f.(*frame.ConnectPacket)
	if !ok {
		s.observeAuth(state, authStatusFail, authFailureProtocolViolation, time.Since(start))
		state.close(gatewaytypes.CloseReasonPolicyViolation, nil)
		return true, nil
	}
	if hasBatchTail {
		s.observeAuth(state, authStatusFail, authFailureProtocolViolation, time.Since(start))
		state.close(gatewaytypes.CloseReasonPolicyViolation, nil)
		return true, nil
	}
	if !state.beginAuth() {
		s.observeAuth(state, authStatusFail, authFailureProtocolViolation, time.Since(start))
		state.close(gatewaytypes.CloseReasonPolicyViolation, nil)
		return true, nil
	}

	runtime := s.asyncRuntime()
	var queue asyncAuthStats
	if runtime != nil {
		queue = runtime.auth
	}
	accepted := runtime != nil && runtime.submitAuth(asyncAuthTask{state: state, replyToken: replyToken, connect: connect})
	s.observeAsyncAuthAdmission(queue, accepted)
	s.observeAsyncAuthQueue(queue)
	if accepted {
		return true, nil
	}

	state.setAuthPending(false)
	s.handleAuthQueueFull(state, replyToken, start)
	return true, nil
}

func (s *Server) runAuthTask(task asyncAuthTask) {
	if task.packet != nil {
		s.runPacketAuthTask(task)
		return
	}
	state := task.state
	connect := task.connect
	start := task.enqueuedAt
	if start.IsZero() {
		start = time.Now()
	}
	if state == nil || connect == nil {
		return
	}
	if state.isClosed() {
		state.setAuthPending(false)
		return
	}

	status := authStatusFail
	failure := authFailureUnknown
	suppressObservation := false
	defer func() {
		state.setAuthPending(false)
		if suppressObservation {
			return
		}
		s.observeAuth(state, status, failure, time.Since(start))
	}()

	ctx := s.dispatcher.context(state, task.replyToken, state.closeReason(), nil)
	result, err := s.options.Authenticator.Authenticate(&ctx, connect)
	if state.isClosed() {
		suppressObservation = true
		return
	}
	if err != nil {
		failure = authFailureAuthenticatorError
		s.logAuthFailure(state, connect, failure, err)
		if state.isClosed() {
			suppressObservation = true
			return
		}
		if writeErr := s.writeImmediateFrame(state, task.replyToken, &frame.ConnackPacket{ReasonCode: frame.ReasonSystemError}); writeErr != nil {
			state.close(closeReasonForError(writeErr, gatewaytypes.CloseReasonPolicyViolation), writeErr)
			return
		}
		state.close(gatewaytypes.CloseReasonPolicyViolation, err)
		return
	}
	if result == nil {
		result = &gatewaytypes.AuthResult{}
	}

	connack := result.Connack
	if connack == nil {
		connack = &frame.ConnackPacket{ReasonCode: frame.ReasonSuccess}
	}
	connack.FrameType = frame.CONNACK
	if connack.ReasonCode == 0 {
		connack.ReasonCode = frame.ReasonSuccess
	}

	if connack.ReasonCode != frame.ReasonSuccess {
		failure = authFailureForConnack(connack.ReasonCode)
		if state.isClosed() {
			suppressObservation = true
			return
		}
		if writeErr := s.writeImmediateFrame(state, task.replyToken, connack); writeErr != nil {
			state.close(closeReasonForError(writeErr, gatewaytypes.CloseReasonPeerClosed), writeErr)
			return
		}
		state.close(gatewaytypes.CloseReasonPolicyViolation, nil)
		return
	}

	if result.SessionValues == nil {
		state.session.SetValue(gatewaytypes.SessionValueDeviceID, connect.DeviceID)
	} else {
		result.SessionValues[gatewaytypes.SessionValueDeviceID] = connect.DeviceID
		applySessionValues(state.session, result.SessionValues)
	}

	ctx = s.dispatcher.context(state, task.replyToken, state.closeReason(), nil)
	activated := false
	if activator, ok := s.options.Handler.(gatewaytypes.SessionActivator); ok {
		override, err := activator.OnSessionActivate(&ctx)
		if err != nil {
			if state.isClosed() {
				suppressObservation = true
				return
			}
			failure = authFailureForActivationError(err)
			s.logAuthFailure(state, connect, failure, err, activationFailureLogFields(err)...)
			if state.isClosed() {
				suppressObservation = true
				return
			}
			if writeErr := s.writeImmediateFrame(state, task.replyToken, &frame.ConnackPacket{ReasonCode: frame.ReasonSystemError}); writeErr != nil {
				state.close(closeReasonForError(writeErr, gatewaytypes.CloseReasonPolicyViolation), writeErr)
				return
			}
			state.close(gatewaytypes.CloseReasonPolicyViolation, err)
			return
		}
		activated = true
		if override != nil {
			connack = override
		}
		if connack.ReasonCode == 0 {
			connack.ReasonCode = frame.ReasonSuccess
		}
		if state.isClosed() {
			s.rollbackActivatedSession(ctx, activated, connack, session.ErrSessionClosed)
			suppressObservation = true
			return
		}
	}
	if connack.ReasonCode == 0 {
		connack.ReasonCode = frame.ReasonSuccess
	}
	if connack.ReasonCode != frame.ReasonSuccess {
		failure = authFailureForConnack(connack.ReasonCode)
	}

	if state.isClosed() {
		s.rollbackActivatedSession(ctx, activated, connack, session.ErrSessionClosed)
		suppressObservation = true
		return
	}
	if connack.ReasonCode == frame.ReasonSuccess && sendtrace.GatewayAttemptEnabled() {
		state.session.SetValue(gatewaytypes.SessionValueConnectFingerprint, frame.HandshakeFingerprint(connect.ClientKey, connect.ClientTimestamp))
	}
	openAlreadyDispatched := state.openWasDispatched()
	if connack.ReasonCode == frame.ReasonSuccess {
		if openAlreadyDispatched {
			state.setAuthenticated(true)
			state.setAuthPending(false)
		} else if !state.beginAuthenticatedOpen() {
			s.rollbackActivatedSession(ctx, activated, connack, session.ErrSessionClosed)
			suppressObservation = true
			return
		}
	}
	if writeErr := s.writeImmediateFrame(state, task.replyToken, connack); writeErr != nil {
		if connack.ReasonCode == frame.ReasonSuccess {
			failure = authFailureConnackWriteError
		}
		s.rollbackActivatedSession(ctx, activated, connack, writeErr)
		state.close(closeReasonForError(writeErr, gatewaytypes.CloseReasonPeerClosed), writeErr)
		return
	}
	if connack.ReasonCode != frame.ReasonSuccess {
		state.close(gatewaytypes.CloseReasonPolicyViolation, nil)
		return
	}
	status = authStatusOK
	failure = authFailureNone
	if state.isClosed() {
		s.rollbackActivatedSession(ctx, activated, connack, session.ErrSessionClosed)
		suppressObservation = true
		return
	}
	if !openAlreadyDispatched {
		if err := s.dispatchSessionOpen(state); err != nil {
			s.handleHandlerError(state, err)
			return
		}
	}
}

func (s *Server) rollbackActivatedSession(ctx gatewaytypes.Context, activated bool, connack *frame.ConnackPacket, err error) {
	if !activated || connack == nil || connack.ReasonCode != frame.ReasonSuccess {
		return
	}
	if rollbacker, ok := s.options.Handler.(gatewaytypes.SessionActivationRollbacker); ok {
		rollbacker.OnSessionActivateRollback(ctx, err)
	}
}

func (s *Server) handleAuthQueueFull(state *sessionState, replyToken string, start time.Time) {
	if start.IsZero() {
		start = time.Now()
	}
	if state == nil || state.isClosed() {
		return
	}
	if writeErr := s.writeImmediateFrame(state, replyToken, &frame.ConnackPacket{ReasonCode: frame.ReasonSystemError}); writeErr != nil {
		s.observeAuth(state, authStatusFail, authFailureQueueFull, time.Since(start))
		state.close(gatewaytypes.CloseReasonAsyncAuthQueueFull, writeErr)
		return
	}
	s.observeAuth(state, authStatusFail, authFailureQueueFull, time.Since(start))
	state.close(gatewaytypes.CloseReasonAsyncAuthQueueFull, gatewaytypes.ErrAsyncAuthQueueFull)
}

func authFailureForConnack(reason frame.ReasonCode) string {
	switch reason {
	case frame.ReasonSuccess:
		return authFailureNone
	case frame.ReasonAuthFail:
		return authFailureConnackAuthFail
	case frame.ReasonBan:
		return authFailureConnackBan
	case frame.ReasonClientKeyIsEmpty:
		return authFailureConnackClientKeyEmpty
	case frame.ReasonRateLimit:
		return authFailureConnackRateLimit
	case frame.ReasonSystemError:
		return authFailureConnackSystemError
	case frame.ReasonProtocolUpgradeRequired:
		return authFailureConnackProtocolUpgrade
	default:
		return authFailureConnackNonSuccessReason
	}
}

func authFailureForActivationError(err error) string {
	var classified gatewaytypes.AuthFailureClassifier
	if errors.As(err, &classified) {
		switch failure := strings.TrimSpace(classified.GatewayAuthFailure()); failure {
		case authFailureActivationRouteNotReady,
			authFailureActivationNotLeader,
			authFailureActivationStaleRoute,
			authFailureActivationCtxCanceled,
			authFailureActivationCtxDeadline:
			return failure
		}
	}
	return authFailureActivationError
}

// activationFailureLogFields bounds optional data from the failed activation
// error only. An oversized group provides no partial evidence.
func activationFailureLogFields(err error) []wklog.Field {
	var metadata gatewaytypes.AuthFailureLogFields
	if !errors.As(err, &metadata) {
		return nil
	}
	fields := metadata.GatewayAuthFailureLogFields()
	if len(fields) > 32 {
		return nil
	}
	return fields
}

func (s *Server) logAuthFailure(state *sessionState, connect *frame.ConnectPacket, failure string, err error, extraFields ...wklog.Field) {
	if s == nil || s.options.Logger == nil || err == nil {
		return
	}
	fields := []wklog.Field{
		wklog.String("failure", failure),
		wklog.Error(err),
	}
	if state != nil && state.listener != nil {
		fields = append(fields,
			wklog.String("listener", state.listener.options.Name),
			wklog.String("protocol", state.listener.eventProtocol),
		)
	}
	if connect != nil {
		if digest := frame.HandshakeFingerprint(connect.ClientKey, connect.ClientTimestamp); digest != [16]byte{} {
			fields = append(fields, wklog.String("connect_fingerprint", hex.EncodeToString(digest[:])))
		}
		fields = append(fields,
			wklog.String("uid", connect.UID),
			wklog.String("device_id", connect.DeviceID),
		)
	}
	s.options.Logger.Warn("gateway auth failed", append(fields, extraFields...)...)
}

func (s *Server) onClose(listener *listenerRuntime, conn transport.Conn, err error) {
	if listener == nil || conn == nil {
		return
	}

	state := s.state(listener.options.Name, conn.ID())
	if state == nil {
		return
	}

	if err != nil && !isBenignPeerCloseError(err) {
		state.close(gatewaytypes.CloseReasonPeerClosed, err)
		return
	}
	state.close(gatewaytypes.CloseReasonPeerClosed, nil)
}

type ownedFrameEncoder interface {
	EncodeOwned(session.Session, frame.Frame, session.OutboundMeta) ([]byte, transport.OwnedPayloadReleaser, error)
}

func (s *Server) encodeAndWrite(state *sessionState, f frame.Frame, meta session.OutboundMeta) error {
	if state == nil || state.listener == nil {
		return session.ErrSessionClosed
	}

	if state.listener.adapter == nil {
		return session.ErrPacketWriteUnsupported
	}
	if state.conn != nil {
		if messageType := webSocketMessageTypeForState(state); messageType != transport.WebSocketMessageUnknown {
			if ownedWS, ok := state.conn.(transport.OwnedWebSocketMessageWriter); ok {
				if ownedEncoder, ok := state.listener.adapter.(ownedFrameEncoder); ok {
					encoded, releaser, err := ownedEncoder.EncodeOwned(state.session, f, meta)
					if err != nil {
						return err
					}
					s.observeFrameOut(state, f, len(encoded))
					return ownedWS.WriteWebSocketMessageOwned(encoded, messageType, releaser)
				}
			}
		} else {
			observer := s.transportWriteObserver()
			needObserved := observer != nil && f != nil && f.GetFrameType() == frame.SENDACK
			if needObserved {
				if ownedObserved, ok := state.conn.(transport.OwnedObservedWriter); ok {
					if ownedEncoder, ok := state.listener.adapter.(ownedFrameEncoder); ok {
						encoded, releaser, err := ownedEncoder.EncodeOwned(state.session, f, meta)
						if err != nil {
							return err
						}
						s.observeFrameOut(state, f, len(encoded))
						pw := acquireObservedWrite(observer, state, f.GetFrameType().String())
						return ownedObserved.WriteOwnedObserved(encoded, pw.frameType, releaser, pw.cb)
					}
				}
			} else {
				if f != nil && f.GetFrameType() == frame.RECV {
					if deferrableWriter, ok := state.conn.(transport.DeferrableOwnedWriter); ok {
						if ownedEncoder, ok := state.listener.adapter.(ownedFrameEncoder); ok {
							encoded, releaser, err := ownedEncoder.EncodeOwned(state.session, f, meta)
							if err != nil {
								return err
							}
							s.observeFrameOut(state, f, len(encoded))
							return deferrableWriter.WriteOwnedDeferrable(encoded, releaser)
						}
					}
				}
				if ownedWriter, ok := state.conn.(transport.OwnedWriter); ok {
					if ownedEncoder, ok := state.listener.adapter.(ownedFrameEncoder); ok {
						encoded, releaser, err := ownedEncoder.EncodeOwned(state.session, f, meta)
						if err != nil {
							return err
						}
						s.observeFrameOut(state, f, len(encoded))
						return ownedWriter.WriteOwned(encoded, releaser)
					}
				}
			}
		}
	}
	encoded, err := state.listener.adapter.Encode(state.session, f, meta)
	if err != nil {
		return err
	}
	s.observeFrameOut(state, f, len(encoded))
	return s.writePayloadDirectObserved(state, encoded, f)
}

func (s *Server) writeImmediateFrame(state *sessionState, replyToken string, f frame.Frame) error {
	return s.encodeAndWrite(state, f, session.OutboundMeta{ReplyToken: replyToken})
}

func (s *Server) dispatchSessionOpen(state *sessionState) error {
	if state == nil {
		return nil
	}

	state.markOpenDispatched()
	err := s.dispatcher.sessionOpen(state)
	state.markOpenComplete()
	state.dispatchCloseNotificationIfReady()
	return err
}

// startIdleMonitor starts one shared deadline monitor for all sessions on this server.
func (s *Server) startIdleMonitor() {
	if s.idleTracker == nil {
		return
	}

	s.mu.Lock()
	if s.stopped || s.idleMonitorStop != nil {
		s.mu.Unlock()
		return
	}
	tracker := s.idleTracker
	stopCh := make(chan struct{})
	s.idleMonitorStop = stopCh
	s.workerWG.Add(1)
	s.mu.Unlock()

	goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskGatewayIdleMonitor, func() {
		defer s.workerWG.Done()

		timer := time.NewTimer(tracker.nextWait(time.Now()))
		defer timer.Stop()

		for {
			select {
			case <-stopCh:
				return
			case now := <-timer.C:
				s.closeIdleSessions(now)
				timer.Reset(tracker.nextWait(time.Now()))
			case <-tracker.wake:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(tracker.nextWait(time.Now()))
			}
		}
	})
}

func (s *Server) closeIdleSessions(now time.Time) {
	if s == nil || s.idleTracker == nil {
		return
	}

	for _, state := range s.idleTracker.popExpired(now) {
		if state == nil || state.isClosed() {
			continue
		}
		state.close(gatewaytypes.CloseReasonIdleTimeout, gatewaytypes.ErrIdleTimeout)
	}
}

func asyncSendBatchLimitsFromOptions(opt gatewaytypes.SessionOptions) asyncSendBatchLimits {
	opt = gatewaytypes.NormalizeSessionOptions(opt)
	return asyncSendBatchLimits{
		maxWait:    opt.AsyncSendBatchMaxWait,
		maxRecords: opt.AsyncSendBatchMaxRecords,
		maxBytes:   opt.AsyncSendBatchMaxBytes,
	}
}

func (s *Server) dispatchSendBatch(batch []asyncDispatchTask) bool {
	if len(batch) == 0 {
		return true
	}
	if !s.dispatcher.canSendBatch() {
		return false
	}
	items := s.sendBatchItems(batch)
	if len(items) != len(batch) {
		return false
	}

	for _, task := range batch {
		s.recordAsyncDispatchWait(task)
	}
	start := time.Now()
	handled, err := s.dispatcher.sendBatch(items)
	if !handled {
		return false
	}
	elapsed := time.Since(start)
	for _, task := range batch {
		s.observeFrameHandled(task.state, task.frame, elapsed, err)
	}
	if err != nil {
		seen := make(map[*sessionState]struct{}, len(batch))
		for _, task := range batch {
			if task.state == nil {
				continue
			}
			if _, ok := seen[task.state]; ok {
				continue
			}
			seen[task.state] = struct{}{}
			s.handleHandlerError(task.state, err)
		}
	}
	return true
}

func (s *Server) sendBatchItem(task asyncDispatchTask, index int) (gatewaytypes.SendBatchItem, bool) {
	send, ok := task.frame.(*frame.SendPacket)
	if !ok || send == nil {
		return gatewaytypes.SendBatchItem{}, false
	}
	var reason gatewaytypes.CloseReason
	requestContext := context.Background()
	if task.state != nil {
		reason = task.state.closeReason()
		requestContext = s.dispatcher.requestContext(task.state)
	}
	requestContext = sendtrace.WithGatewayAttempt(requestContext, task.attemptToken)
	return gatewaytypes.SendBatchItem{
		Context:    s.dispatcher.context(task.state, task.replyToken, reason, requestContext),
		ReplyToken: task.replyToken,
		Frame:      send,
		Index:      index,
		EnqueuedAt: task.enqueuedAt,
		ByteCount:  asyncDispatchTaskByteCount(task),
		OrderKey:   task.orderKey,
	}, true
}

func (s *Server) sendBatchItems(batch []asyncDispatchTask) []gatewaytypes.SendBatchItem {
	items := make([]gatewaytypes.SendBatchItem, 0, len(batch))
	for i, task := range batch {
		item, ok := s.sendBatchItem(task, i)
		if !ok {
			return nil
		}
		items = append(items, item)
	}
	return items
}

type asyncDispatchTask struct {
	state      *sessionState
	replyToken string
	frame      frame.Frame
	// frameReleaser optionally recycles a pooled SendPacket slab once deferred
	// handling, publication, and observation all finish with AllowRelease() set.
	frameReleaser gatewaytypes.FrameReleaser
	packet        *protocol.InboundPacket
	enqueuedAt    time.Time
	orderKey      gatewaytypes.SendOrderKey
	// attemptToken belongs to this actual admitted frame only.
	attemptToken sendtrace.AttemptToken
}

type asyncSendStats interface {
	queueSnapshot() gatewaytypes.AsyncSendQueueEvent
}

type asyncSendBatchLimits struct {
	maxWait    time.Duration
	maxRecords int
	maxBytes   int
}

func asyncDispatchTaskByteCount(task asyncDispatchTask) int {
	if task.packet != nil {
		return task.packet.Bytes
	}
	send, ok := task.frame.(*frame.SendPacket)
	if !ok || send == nil {
		return 0
	}
	return len(send.Payload)
}

func recordAsyncDispatchWait(task asyncDispatchTask) time.Duration {
	if task.packet != nil && !task.enqueuedAt.IsZero() {
		return time.Since(task.enqueuedAt)
	}
	send, ok := task.frame.(*frame.SendPacket)
	if !ok || task.enqueuedAt.IsZero() {
		return 0
	}
	now := time.Now()
	elapsed := sendtrace.Elapsed(task.enqueuedAt, now)
	if sendtrace.Enabled() {
		sendtrace.Record(sendtrace.Event{
			Stage:       sendtrace.StageGatewayAsyncDispatchWait,
			At:          task.enqueuedAt,
			Duration:    elapsed,
			ClientMsgNo: send.ClientMsgNo,
		})
	}
	sendtrace.RecordGatewayAttemptPhase(task.attemptToken, sendtrace.AttemptPhase{Stage: sendtrace.StageGatewayAsyncDispatchWait, StartedAt: task.enqueuedAt, Duration: elapsed, Result: sendtrace.ResultOK, Boundary: "enqueue_to_dispatch", EndDerived: true})
	return elapsed
}

type asyncAuthTask struct {
	state             *sessionState
	replyToken        string
	connect           *frame.ConnectPacket
	packet            *protocol.InboundPacket
	packetReservation *authPacketReservation
	enqueuedAt        time.Time
}

type asyncAuthStats interface {
	depth() int
	totalCapacity() int
	workerCount() int
}

func cloneAuthConnectPacket(connect *frame.ConnectPacket) *frame.ConnectPacket {
	if connect == nil {
		return nil
	}
	cloned := *connect
	return &cloned
}

func stateOwnsDecodedFrames(state *sessionState) bool {
	return state != nil && state.listener != nil && state.listener.ownsDecodedFrames
}

func asyncSendShardIndex(state *sessionState, _ frame.Frame, shards int) int {
	if shards <= 1 {
		return 0
	}

	var id uint64
	if state != nil && state.session != nil {
		id = state.session.ID()
	} else if state != nil {
		id = state.key.connID
	}
	if id == 0 {
		return 0
	}
	return int(id % uint64(shards))
}

func (s *Server) replyTokens(listener *listenerRuntime, sess session.Session, count int) []string {
	if listener == nil || listener.tracker == nil || count <= 0 {
		return nil
	}
	return listener.tracker.TakeReplyTokens(sess, count)
}

func (s *Server) syncSessionProtocol(state *sessionState) error {
	if state == nil || state.openWasDispatched() {
		return nil
	}

	if state.listener == nil {
		return nil
	}
	if state.listener.packetAdapter != nil {
		state.setAuthRequired(true)
		return nil
	}
	required, resolved := false, true
	if state.listener.auth != nil {
		required, resolved = state.listener.auth.ConnectAuthenticationRequired(state.session)
	}
	if !resolved {
		return nil
	}
	if required && s.options.Authenticator != nil {
		state.setAuthRequired(true)
		return nil
	}

	state.setAuthRequired(false)
	state.setAuthenticated(true)
	return s.dispatchSessionOpen(state)
}

func (s *Server) handleHandlerError(state *sessionState, err error) {
	if state == nil || err == nil {
		return
	}

	reason := closeReasonForError(err, gatewaytypes.CloseReasonHandlerError)
	if s.options.DefaultSession.CloseOnHandlerError == nil || *s.options.DefaultSession.CloseOnHandlerError {
		state.close(reason, err)
		return
	}
	s.dispatchSessionError(state, reason, err)
}

func (s *Server) writePayloadDirect(state *sessionState, payload []byte) error {
	if state == nil || state.conn == nil {
		return session.ErrSessionClosed
	}
	if writer, ok := state.conn.(transport.WebSocketMessageWriter); ok {
		if messageType := webSocketMessageTypeForState(state); messageType != transport.WebSocketMessageUnknown {
			return writer.WriteWebSocketMessage(payload, messageType)
		}
	}
	return state.conn.Write(payload)
}

// pooledObservedWrite reuses one bound completion callback across observed
// TCP writes (such as SENDACK) to avoid allocating a closure per write.
type pooledObservedWrite struct {
	observer  gatewaytypes.TransportWriteObserver
	connEvent gatewaytypes.ConnectionEvent
	frameType string
	startedAt time.Time
	cb        func(error)
}

var observedWritePool = sync.Pool{
	New: func() any {
		return &pooledObservedWrite{}
	},
}

func acquireObservedWrite(observer gatewaytypes.TransportWriteObserver, state *sessionState, frameType string) *pooledObservedWrite {
	p := observedWritePool.Get().(*pooledObservedWrite)
	if p.cb == nil {
		p.cb = p.complete
	}
	p.observer = observer
	p.connEvent = connectionEventForState(state)
	p.frameType = frameType
	p.startedAt = time.Now()
	return p
}

func (p *pooledObservedWrite) complete(err error) {
	observer := p.observer
	event := gatewaytypes.TransportWriteEvent{
		ConnectionEvent: p.connEvent,
		FrameType:       p.frameType,
		Duration:        time.Since(p.startedAt),
		Err:             err,
	}
	p.observer = nil
	p.connEvent = gatewaytypes.ConnectionEvent{}
	p.frameType = ""
	p.startedAt = time.Time{}
	observedWritePool.Put(p)
	if observer != nil {
		observer.OnTransportWrite(event)
	}
}

func (s *Server) writePayloadDirectObserved(state *sessionState, payload []byte, f frame.Frame) error {
	if state == nil || state.conn == nil {
		return session.ErrSessionClosed
	}
	observer := s.transportWriteObserver()
	writer, observed := state.conn.(transport.ObservedWriter)
	if observer == nil || !observed || f == nil || f.GetFrameType() != frame.SENDACK || webSocketMessageTypeForState(state) != transport.WebSocketMessageUnknown {
		return s.writePayloadDirect(state, payload)
	}
	pw := acquireObservedWrite(observer, state, f.GetFrameType().String())
	return writer.WriteObserved(payload, pw.frameType, pw.cb)
}

func webSocketMessageTypeForState(state *sessionState) transport.WebSocketMessageType {
	if state == nil || state.listener == nil || state.listener.options.Network != "websocket" {
		return transport.WebSocketMessageUnknown
	}
	if state.listener.webSocket.BinaryOnly {
		return transport.WebSocketMessageBinary
	}

	protocolName := state.listener.options.Protocol
	if protocolName == "wsmux" && state.session != nil {
		if selected, _ := state.session.Value(gatewaytypes.SessionValueProtocolName).(string); selected != "" {
			protocolName = selected
		}
	}
	switch protocolName {
	case "jsonrpc":
		return transport.WebSocketMessageText
	case "wkproto":
		return transport.WebSocketMessageBinary
	default:
		return transport.WebSocketMessageUnknown
	}
}

func closeReasonForError(err error, fallback gatewaytypes.CloseReason) gatewaytypes.CloseReason {
	switch {
	case errors.Is(err, gatewaytypes.ErrAsyncDispatchQueueFull):
		return gatewaytypes.CloseReasonAsyncDispatchQueueFull
	case errors.Is(err, gatewaytypes.ErrAsyncAuthQueueFull):
		return gatewaytypes.CloseReasonAsyncAuthQueueFull
	case errors.Is(err, transport.ErrOutboundBytesExceeded):
		return gatewaytypes.CloseReasonOutboundOverflow
	default:
		return fallback
	}
}

func isBenignPeerCloseError(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func sessionErrorClass(reason gatewaytypes.CloseReason) string {
	if reason == "" {
		return "unknown"
	}
	return string(reason)
}

func (s *Server) registerState(state *sessionState) {
	if state == nil || state.session == nil {
		return
	}

	s.mu.Lock()
	s.states[state.key] = state
	s.mu.Unlock()
	s.sessions.Add(state.session)
}

func (s *Server) unregisterState(state *sessionState) {
	if state == nil {
		return
	}
	if s.idleTracker != nil {
		s.idleTracker.remove(state)
	}
	if state.session == nil {
		return
	}

	s.mu.Lock()
	delete(s.states, state.key)
	s.mu.Unlock()
	s.sessions.Remove(state.session.ID())
}

func (s *Server) state(listener string, connID uint64) *sessionState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.states[connKey{listener: listener, connID: connID}]
}

// SetAcceptingNewSessions toggles gateway admission for newly opened connections.
func (s *Server) SetAcceptingNewSessions(accepting bool) {
	if s == nil {
		return
	}
	s.accepting.Store(accepting)
}

// DisconnectAll closes every currently tracked client session without
// stopping listeners, allowing maintenance to keep the process manageable.
func (s *Server) DisconnectAll(reason gatewaytypes.CloseReason) {
	if s == nil {
		return
	}
	s.mu.RLock()
	states := make([]*sessionState, 0, len(s.states))
	for _, state := range s.states {
		states = append(states, state)
	}
	s.mu.RUnlock()
	for _, state := range states {
		state.close(reason, nil)
	}
}

// AcceptingNewSessions reports whether gateway admission accepts newly opened connections.
func (s *Server) AcceptingNewSessions() bool {
	if s == nil {
		return false
	}
	return s.accepting.Load()
}

// SessionSummary returns aggregate gateway session counts grouped by listener.
func (s *Server) SessionSummary() SessionSummary {
	if s == nil {
		return SessionSummary{SessionsByListener: map[string]int{}}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	summary := SessionSummary{
		SessionsByListener:   make(map[string]int),
		AcceptingNewSessions: s.AcceptingNewSessions(),
	}
	for key := range s.states {
		summary.GatewaySessions++
		summary.SessionsByListener[key.listener]++
	}
	return summary
}

func (s *Server) rollbackStart(listeners []transport.Listener) {
	for i := len(listeners) - 1; i >= 0; i-- {
		_ = listeners[i].Stop()
	}
}

func (s *Server) rollbackRuntimeListeners(runtimes []*listenerRuntime) {
	for i := len(runtimes) - 1; i >= 0; i-- {
		if runtimes[i] != nil && runtimes[i].listener != nil {
			_ = runtimes[i].listener.Stop()
		}
	}
}

func (s *Server) ListenerAddr(name string) string {
	if s == nil || name == "" {
		return ""
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, runtime := range s.listeners {
		if runtime != nil && runtime.options.Name == name && runtime.listener != nil {
			return runtime.listener.Addr()
		}
	}
	return ""
}

func (st *sessionState) close(reason gatewaytypes.CloseReason, err error) {
	if st == nil || st.server == nil {
		return
	}

	st.closeOnce.Do(func() {
		st.metaMu.Lock()
		if !st.closing {
			st.closeReasonValue = reason
		}
		st.closing = true
		if err != nil {
			st.closeErrs = append(st.closeErrs, err)
		}
		st.metaMu.Unlock()
		if st.cancelRequestContext != nil {
			st.cancelRequestContext()
		}
		st.server.observeConnectionClose(st)
		st.server.unregisterState(st)
		if st.session != nil {
			_ = st.session.Close()
		}
		if st.listener != nil {
			if closeErr := st.listener.onClose(st.session); closeErr != nil {
				st.appendCloseError(closeErr)
			}
		}
		if st.conn != nil {
			if closeErr := st.conn.Close(); closeErr != nil {
				st.appendCloseError(closeErr)
			}
		}
		st.dispatchCloseNotificationIfReady()
		close(st.closedCh)
	})
}

func (s *Server) observeConnectionOpen(state *sessionState) {
	if s == nil || s.options.Observer == nil {
		return
	}
	s.options.Observer.OnConnectionOpen(connectionEventForState(state))
}

func (s *Server) observeConnectionClose(state *sessionState) {
	if s == nil || s.options.Observer == nil {
		return
	}
	s.options.Observer.OnConnectionClose(connectionEventForState(state))
}

func (s *Server) observeAuth(state *sessionState, status, failure string, dur time.Duration) {
	if s == nil || s.options.Observer == nil {
		return
	}
	s.options.Observer.OnAuth(gatewaytypes.AuthEvent{
		ConnectionEvent: connectionEventForState(state),
		Status:          status,
		Failure:         failure,
		Duration:        dur,
	})
}

func (s *Server) observeFrameIn(state *sessionState, f frame.Frame) {
	if s == nil || s.options.Observer == nil || f == nil {
		return
	}
	s.options.Observer.OnFrameIn(gatewaytypes.FrameEvent{
		ConnectionEvent: connectionEventForState(state),
		FrameType:       f.GetFrameType().String(),
		Bytes:           framePayloadBytes(f),
	})
}

func (s *Server) observeFrameOut(state *sessionState, f frame.Frame, encodedBytes int) {
	if s == nil || s.options.Observer == nil || f == nil {
		return
	}
	bytes := framePayloadBytes(f)
	if bytes == 0 {
		bytes = encodedBytes
	}
	s.options.Observer.OnFrameOut(gatewaytypes.FrameEvent{
		ConnectionEvent: connectionEventForState(state),
		FrameType:       f.GetFrameType().String(),
		Bytes:           bytes,
	})
}

func (s *Server) observeFrameHandled(state *sessionState, f frame.Frame, dur time.Duration, err error) {
	if s == nil || s.options.Observer == nil || f == nil {
		return
	}
	s.options.Observer.OnFrameHandled(gatewaytypes.FrameHandleEvent{
		ConnectionEvent: connectionEventForState(state),
		FrameType:       f.GetFrameType().String(),
		Duration:        dur,
		Err:             err,
	})
}

func (s *Server) observeSessionError(state *sessionState, reason gatewaytypes.CloseReason, err error) {
	if s == nil || s.options.Observer == nil || err == nil || isBenignPeerCloseError(err) {
		return
	}
	observer, ok := s.options.Observer.(gatewaytypes.SessionErrorObserver)
	if !ok {
		return
	}
	event := connectionEventForState(state)
	event.CloseReason = reason
	observer.OnSessionError(gatewaytypes.SessionErrorEvent{
		ConnectionEvent: event,
		Class:           sessionErrorClass(reason),
	})
}

func (s *Server) dispatchSessionError(state *sessionState, reason gatewaytypes.CloseReason, err error) {
	if s == nil || err == nil || isBenignPeerCloseError(err) {
		return
	}
	s.observeSessionError(state, reason, err)
	s.dispatcher.sessionError(state, reason, err)
}

func (s *Server) recordAsyncDispatchWait(task asyncDispatchTask) {
	dur := recordAsyncDispatchWait(task)
	if dur <= 0 {
		return
	}
	observer := s.asyncSendObserver()
	if observer == nil {
		return
	}
	observer.OnAsyncSendDispatchWait(gatewaytypes.AsyncSendDispatchWaitEvent{
		ConnectionEvent: connectionEventForState(task.state),
		Duration:        dur,
	})
}

func (s *Server) observeAsyncSendQueue(queue *sendExecutor) {
	observer := s.asyncSendObserver()
	if observer == nil || queue == nil {
		return
	}
	// Optional instrumentation must not interrupt admission or its release.
	defer func() {
		if v := recover(); v != nil {
			queue.recordPanic(v, asyncDispatchTask{})
		}
	}()
	observer.OnAsyncSendQueue(queue.queueSnapshot())
}

func (s *Server) observeAsyncAuthQueue(queue asyncAuthStats) {
	observer := s.asyncAuthObserver()
	if observer == nil || queue == nil {
		return
	}
	observer.OnAsyncAuthQueue(gatewaytypes.AsyncAuthQueueEvent{
		Depth:    queue.depth(),
		Capacity: queue.totalCapacity(),
		Workers:  queue.workerCount(),
	})
}

func (s *Server) observeAsyncAuthAdmission(_ asyncAuthStats, accepted bool) {
	observer := s.asyncAuthObserver()
	if observer == nil {
		return
	}
	result := "full"
	if accepted {
		result = "ok"
	}
	observer.OnAsyncAuthAdmission(gatewaytypes.AsyncAuthAdmissionEvent{Result: result})
}

func (s *Server) observeAsyncAuthWait(task asyncAuthTask) {
	observer := s.asyncAuthObserver()
	if observer == nil || task.enqueuedAt.IsZero() {
		return
	}
	duration := time.Since(task.enqueuedAt)
	if duration < 0 {
		duration = 0
	}
	observer.OnAsyncAuthWait(gatewaytypes.AsyncAuthWaitEvent{
		ConnectionEvent: connectionEventForState(task.state),
		Duration:        duration,
	})
}

func (s *Server) observeAsyncSendAdmission(_ asyncSendStats, accepted bool) {
	observer := s.asyncSendAdmissionObserver()
	if observer == nil {
		return
	}
	result := "full"
	if accepted {
		result = "ok"
	}
	observer.OnAsyncSendAdmission(gatewaytypes.AsyncSendAdmissionEvent{Result: result})
}

func (s *Server) observeAsyncSendBatch(batch []asyncDispatchTask) {
	observer := s.asyncSendObserver()
	if observer == nil || len(batch) == 0 {
		return
	}
	records := 0
	bytes := 0
	var first time.Time
	for _, task := range batch {
		if task.enqueuedAt.IsZero() {
			continue
		}
		if first.IsZero() || task.enqueuedAt.Before(first) {
			first = task.enqueuedAt
		}
		records++
		bytes += asyncDispatchTaskByteCount(task)
	}
	if records == 0 || first.IsZero() {
		return
	}
	observer.OnAsyncSendBatch(gatewaytypes.AsyncSendBatchEvent{
		Records: records,
		Bytes:   bytes,
		Wait:    time.Since(first),
	})
}

func (s *Server) asyncSendObserver() gatewaytypes.AsyncSendObserver {
	if s == nil || s.options.Observer == nil {
		return nil
	}
	observer, ok := s.options.Observer.(gatewaytypes.AsyncSendObserver)
	if !ok {
		return nil
	}
	return observer
}

func (s *Server) asyncAuthObserver() gatewaytypes.AsyncAuthObserver {
	if s == nil || s.options.Observer == nil {
		return nil
	}
	observer, ok := s.options.Observer.(gatewaytypes.AsyncAuthObserver)
	if !ok {
		return nil
	}
	return observer
}

func (s *Server) asyncSendAdmissionObserver() gatewaytypes.AsyncSendAdmissionObserver {
	if s == nil || s.options.Observer == nil {
		return nil
	}
	observer, ok := s.options.Observer.(gatewaytypes.AsyncSendAdmissionObserver)
	if !ok {
		return nil
	}
	return observer
}

func (s *Server) transportPressureObserver() gatewaytypes.TransportPressureObserver {
	if s == nil || s.options.Observer == nil {
		return nil
	}
	observer, ok := s.options.Observer.(gatewaytypes.TransportPressureObserver)
	if !ok {
		return nil
	}
	return observer
}

func (s *Server) transportWriteObserver() gatewaytypes.TransportWriteObserver {
	if s == nil || s.options.Observer == nil {
		return nil
	}
	observer, ok := s.options.Observer.(gatewaytypes.TransportWriteObserver)
	if !ok {
		return nil
	}
	return observer
}

func connectionEventForState(state *sessionState) gatewaytypes.ConnectionEvent {
	if state == nil || state.listener == nil {
		return gatewaytypes.ConnectionEvent{}
	}
	network := state.listener.eventNetwork
	if network == "" {
		network = connectionEventNetwork(state.listener.options.Network)
	}
	protocol := state.listener.eventProtocol
	if protocol == "" {
		protocol = connectionEventProtocol(state.listener.options.Network)
	}
	return gatewaytypes.ConnectionEvent{
		Listener:    state.listener.options.Name,
		Network:     network,
		Protocol:    protocol,
		CloseReason: state.closeReason(),
	}
}

func connectionEventNetwork(network string) string {
	return strings.ToLower(strings.TrimSpace(network))
}

func connectionEventProtocol(network string) string {
	protocol := connectionEventNetwork(network)
	if protocol == "websocket" {
		return "ws"
	}
	return protocol
}

func framePayloadBytes(f frame.Frame) int {
	switch pkt := f.(type) {
	case *frame.SendPacket:
		return len(pkt.Payload)
	case *frame.RecvPacket:
		return len(pkt.Payload)
	default:
		return 0
	}
}

func (st *sessionState) isClosed() bool {
	if st == nil {
		return true
	}

	st.metaMu.RLock()
	closing := st.closing
	st.metaMu.RUnlock()
	if closing {
		return true
	}
	select {
	case <-st.closedCh:
		return true
	default:
		return false
	}
}

func (st *sessionState) setCloseReason(reason gatewaytypes.CloseReason) {
	if st == nil {
		return
	}

	st.metaMu.Lock()
	st.closeReasonValue = reason
	st.metaMu.Unlock()
}

func (st *sessionState) closeReason() gatewaytypes.CloseReason {
	if st == nil {
		return ""
	}

	st.metaMu.RLock()
	defer st.metaMu.RUnlock()
	return st.closeReasonValue
}

func (st *sessionState) touchReadActivity() {
	if st == nil {
		return
	}
	now := time.Now()
	st.lastReadActivity.Store(now.UnixNano())
	if st.server != nil && st.server.idleTracker != nil {
		if timeout := st.readIdleOverride.Load(); timeout != nil {
			st.server.idleTracker.touchWithTimeout(st, now, *timeout)
		} else {
			st.server.idleTracker.touch(st, now)
		}
	}
}

func (st *sessionState) setAuthenticated(authenticated bool) {
	if st == nil {
		return
	}

	st.metaMu.Lock()
	st.authenticated = authenticated
	st.metaMu.Unlock()
}

func (st *sessionState) isAuthenticated() bool {
	if st == nil {
		return false
	}

	st.metaMu.RLock()
	defer st.metaMu.RUnlock()
	return st.authenticated
}

func (st *sessionState) beginAuthenticatedOpen() bool {
	if st == nil {
		return false
	}

	st.metaMu.Lock()
	defer st.metaMu.Unlock()
	if st.closing || st.authenticated || st.openPending || st.openDispatched {
		return false
	}
	st.authenticated = true
	st.authPending = false
	st.openPending = true
	st.openCompleted = false
	if st.openDone == nil {
		st.openDone = make(chan struct{})
	}
	return true
}

func (st *sessionState) beginAuth() bool {
	if st == nil {
		return false
	}

	st.metaMu.Lock()
	defer st.metaMu.Unlock()
	if st.authenticated || st.authPending {
		return false
	}
	st.authPending = true
	return true
}

func (st *sessionState) setAuthPending(pending bool) {
	if st == nil {
		return
	}

	st.metaMu.Lock()
	st.authPending = pending
	st.metaMu.Unlock()
}

func (st *sessionState) isAuthPending() bool {
	if st == nil {
		return false
	}

	st.metaMu.RLock()
	defer st.metaMu.RUnlock()
	return st.authPending
}

func (st *sessionState) setAuthRequired(required bool) {
	if st == nil {
		return
	}

	st.metaMu.Lock()
	st.authRequired = required
	st.metaMu.Unlock()
}

func (st *sessionState) requiresAuth() bool {
	if st == nil {
		return false
	}

	st.metaMu.RLock()
	defer st.metaMu.RUnlock()
	return st.authRequired
}

func (st *sessionState) protocolName() string {
	if st == nil {
		return ""
	}
	if st.session != nil {
		if value, _ := st.session.Value(gatewaytypes.SessionValueProtocolName).(string); value != "" {
			if protocol := strings.TrimSpace(value); protocol != "" {
				return protocol
			}
		}
	}
	if st.listener == nil {
		return ""
	}
	return strings.TrimSpace(st.listener.options.Protocol)
}

func (st *sessionState) markOpenDispatched() {
	if st == nil {
		return
	}

	st.metaMu.Lock()
	st.openPending = false
	st.openDispatched = true
	if st.openDone == nil {
		st.openDone = make(chan struct{})
	}
	st.metaMu.Unlock()
}

func (st *sessionState) markOpenComplete() {
	if st == nil {
		return
	}

	st.metaMu.Lock()
	if !st.openCompleted {
		st.openPending = false
		st.openCompleted = true
		if st.openDone != nil {
			close(st.openDone)
		}
	}
	st.metaMu.Unlock()
}

func (st *sessionState) waitOpenComplete() {
	if st == nil {
		return
	}

	st.metaMu.RLock()
	openPending := st.openPending
	openDispatched := st.openDispatched
	openCompleted := st.openCompleted
	openDone := st.openDone
	st.metaMu.RUnlock()
	if (!openPending && !openDispatched) || openCompleted || openDone == nil {
		return
	}

	select {
	case <-openDone:
	case <-st.closedCh:
	}
}

func (st *sessionState) openWasDispatched() bool {
	if st == nil {
		return false
	}

	st.metaMu.RLock()
	defer st.metaMu.RUnlock()
	return st.openDispatched
}

func (st *sessionState) appendCloseError(err error) {
	if st == nil || err == nil {
		return
	}

	st.metaMu.Lock()
	st.closeErrs = append(st.closeErrs, err)
	st.metaMu.Unlock()
}

// dispatchCloseNotificationIfReady emits close callbacks only after OnSessionOpen has returned.
func (st *sessionState) dispatchCloseNotificationIfReady() {
	if st == nil || st.server == nil {
		return
	}

	st.metaMu.Lock()
	if st.closeNotified || !st.closing || !st.openDispatched || !st.openCompleted {
		st.metaMu.Unlock()
		return
	}
	reason := st.closeReasonValue
	closeErrs := append([]error(nil), st.closeErrs...)
	st.closeNotified = true
	st.metaMu.Unlock()

	for _, closeErr := range closeErrs {
		st.server.dispatchSessionError(st, reason, closeErr)
	}
	if err := st.server.dispatcher.sessionClose(st); err != nil {
		st.server.dispatchSessionError(st, reason, err)
	}
}
