package connladder

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
)

const (
	tokenBatchSize         = 1000
	tokenPrepConcurrency   = 16
	heartbeatWorkerShards  = 64
	pacingTicksPerSecond   = 20
	wsMaxReadFrameBytes    = 1 << 20
	wsJSONRPCPingFrameText = `{"jsonrpc":"2.0","id":"p1","method":"ping"}`
)

// Runner executes one lightweight connection-ladder benchmark step.
type Runner struct {
	cfg Config
}

// NewRunner creates a connection-ladder Runner.
func NewRunner(cfg Config) *Runner {
	return &Runner{cfg: cfg}
}

type batchTokensRequest struct {
	RunID   string          `json:"run_id"`
	BatchID string          `json:"batch_id"`
	Upsert  bool            `json:"upsert"`
	Users   []userTokenItem `json:"users"`
}

type userTokenItem struct {
	UID        string `json:"uid"`
	Token      string `json:"token"`
	DeviceFlag uint8  `json:"device_flag"`
}

// Run prepares tokens, ramps connections at the configured rate, holds with
// periodic heartbeats, performs paced graceful teardown, and evaluates the error gate.
func (r *Runner) Run(ctx context.Context) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()
	cfg := r.cfg
	protoName := strings.ToLower(strings.TrimSpace(cfg.Protocol))
	if protoName == "" {
		protoName = ProtocolTCP
	}
	res := Result{
		Status:      StatusFailed,
		RunID:       cfg.RunID,
		Protocol:    protoName,
		TargetCount: cfg.Count,
		ReportDir:   cfg.ReportDir,
	}
	if err := cfg.Validate(); err != nil {
		res.TotalDuration = time.Since(started)
		return res, err
	}

	prefix := strings.TrimSpace(cfg.Prefix)
	if prefix == "" {
		prefix = "pb-" + protoName
	}
	deviceFlag := uint8(frame.APP)
	if protoName == ProtocolWS {
		deviceFlag = uint8(frame.WEB)
	}
	tokPrefix := protoName + "-tok-"

	// Prepare WKProto encryption public key and reusable encoded PING frame for TCP mode.
	var (
		clientKey string
		pingBytes []byte
	)
	if protoName == ProtocolTCP {
		_, pub, err := wkprotoenc.GenerateKeyPair()
		if err != nil {
			res.TotalDuration = time.Since(started)
			return res, fmt.Errorf("generate wkproto keypair: %w", err)
		}
		clientKey = wkprotoenc.EncodePublicKey(pub)
		pingBytes, err = codec.New().EncodeFrame(&frame.PingPacket{}, frame.LatestVersion)
		if err != nil {
			res.TotalDuration = time.Since(started)
			return res, fmt.Errorf("encode ping frame: %w", err)
		}
	}

	// Phase 1: Register user tokens via /bench/v1/users/tokens in parallel 1,000-user batches.
	prepStart := time.Now()
	if err := r.registerTokens(ctx, prefix, tokPrefix, deviceFlag); err != nil {
		res.PrepDuration = time.Since(prepStart)
		res.TotalDuration = time.Since(started)
		res.ErrorClasses = map[string]int64{"token_register_failed": 1}
		return res, err
	}
	res.TokensRegistered = int64(cfg.Count)
	res.PrepDuration = time.Since(prepStart)

	// Phase 2: Rate-paced connection ramp using lightweight net.Conn sockets.
	rampStart := time.Now()
	conns := make([]net.Conn, cfg.Count)
	var (
		okCount      atomic.Int64
		errCount     atomic.Int64
		errClassMu   sync.Mutex
		errorClasses = make(map[string]int64)
	)
	recordErrClass := func(class string) {
		errClassMu.Lock()
		errorClasses[class]++
		errClassMu.Unlock()
	}

	workers := min(cfg.Concurrency, cfg.Count)
	jobs := make(chan int, min(4096, max(64, workers*4)))
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if ctx.Err() != nil {
					errCount.Add(1)
					recordErrClass("canceled")
					continue
				}
				uid := fmt.Sprintf("%s-%d", prefix, i)
				addr := cfg.GatewayAddrs[i%len(cfg.GatewayAddrs)]
				var (
					c        net.Conn
					errClass string
					err      error
				)
				if protoName == ProtocolTCP {
					c, errClass, err = dialWKProto(ctx, addr, uid, tokPrefix+uid, clientKey, cfg.RequestTimeout)
				} else {
					c, errClass, err = dialWSConnect(ctx, addr, uid, tokPrefix+uid, deviceFlag, cfg.RequestTimeout)
				}
				if err != nil {
					errCount.Add(1)
					recordErrClass(errClass)
					continue
				}
				conns[i] = c
				okCount.Add(1)
			}
		}()
	}

	batchPerTick := max(1, cfg.Rate/pacingTicksPerSecond)
	tickInterval := time.Second / pacingTicksPerSecond
	ticker := time.NewTicker(tickInterval)
	idx := 0
	for idx < cfg.Count {
		if ctx.Err() != nil {
			break
		}
		for k := 0; k < batchPerTick && idx < cfg.Count; k++ {
			select {
			case jobs <- idx:
				idx++
			case <-ctx.Done():
				idx = cfg.Count
			}
		}
		if idx < cfg.Count {
			select {
			case <-ticker.C:
			case <-ctx.Done():
				idx = cfg.Count
			}
		}
	}
	ticker.Stop()
	close(jobs)
	wg.Wait()
	res.RampDuration = time.Since(rampStart)
	res.Connected = okCount.Load()
	res.Errors = errCount.Load()
	if cfg.Count > 0 {
		res.ErrorRate = float64(res.Errors) / float64(cfg.Count)
	}
	if len(errorClasses) > 0 {
		res.ErrorClasses = errorClasses
	}

	// Phase 3: Steady-state hold with periodic keepalive pings.
	holdStart := time.Now()
	if cfg.Hold > 0 && res.Connected > 0 && ctx.Err() == nil {
		res.HeartbeatsSent = r.holdConnections(ctx, conns, protoName, pingBytes)
	}
	res.HoldDuration = time.Since(holdStart)

	// Phase 4: Paced graceful teardown so 300k closes do not flood kernel orphan sockets.
	closeStart := time.Now()
	res.Closed = pacedCloseConnections(conns, cfg.CloseRate)
	res.CloseDuration = time.Since(closeStart)
	res.TotalDuration = time.Since(started)

	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if res.Connected == 0 {
		return res, fmt.Errorf("conn-ladder established zero connections (errors=%d)", res.Errors)
	}
	if res.ErrorRate > cfg.MaxErrorRate {
		return res, fmt.Errorf("conn-ladder error rate %.4f exceeded max %.4f (%d/%d)",
			res.ErrorRate, cfg.MaxErrorRate, res.Errors, cfg.Count)
	}
	res.Status = StatusPassed
	return res, nil
}

func (r *Runner) registerTokens(ctx context.Context, prefix, tokPrefix string, deviceFlag uint8) error {
	cfg := r.cfg
	client := &http.Client{Timeout: max(30*time.Second, cfg.RequestTimeout)}
	sem := make(chan struct{}, tokenPrepConcurrency)
	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	setErr := func(err error) {
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}
	hasErr := func() bool {
		errMu.Lock()
		defer errMu.Unlock()
		return firstErr != nil
	}

	for start := 0; start < cfg.Count; start += tokenBatchSize {
		if ctx.Err() != nil || hasErr() {
			break
		}
		end := min(cfg.Count, start+tokenBatchSize)
		sem <- struct{}{}
		wg.Add(1)
		go func(s, e int) {
			defer wg.Done()
			defer func() { <-sem }()
			if ctx.Err() != nil || hasErr() {
				return
			}
			users := make([]userTokenItem, 0, e-s)
			for i := s; i < e; i++ {
				uid := fmt.Sprintf("%s-%d", prefix, i)
				users = append(users, userTokenItem{
					UID:        uid,
					Token:      tokPrefix + uid,
					DeviceFlag: deviceFlag,
				})
			}
			body, err := json.Marshal(batchTokensRequest{
				RunID:   cfg.RunID,
				BatchID: fmt.Sprintf("%s-b-%d", cfg.RunID, s),
				Upsert:  true,
				Users:   users,
			})
			if err != nil {
				setErr(err)
				return
			}
			addr := strings.TrimRight(cfg.APIAddrs[(s/tokenBatchSize)%len(cfg.APIAddrs)], "/")
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, addr+"/bench/v1/users/tokens", bytes.NewReader(body))
			if err != nil {
				setErr(err)
				return
			}
			req.Header.Set("Content-Type", "application/json")
			if cfg.BenchToken != "" {
				req.Header.Set("Authorization", "Bearer "+cfg.BenchToken)
			}
			resp, err := client.Do(req)
			if err != nil {
				setErr(fmt.Errorf("register token batch %d: %w", s, err))
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode >= http.StatusMultipleChoices {
				setErr(fmt.Errorf("register token batch %d returned HTTP %d", s, resp.StatusCode))
			}
		}(start, end)
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

func (r *Runner) holdConnections(ctx context.Context, conns []net.Conn, protoName string, pingBytes []byte) int64 {
	holdEnd := time.Now().Add(r.cfg.Hold)
	if r.cfg.Heartbeat <= 0 {
		timer := time.NewTimer(time.Until(holdEnd))
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
		return 0
	}

	var sent atomic.Int64
	hbTick := time.NewTicker(r.cfg.Heartbeat)
	defer hbTick.Stop()
	for time.Now().Before(holdEnd) {
		remaining := time.Until(holdEnd)
		if remaining <= 0 {
			break
		}
		waitTimer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			waitTimer.Stop()
			return sent.Load()
		case <-waitTimer.C:
			return sent.Load()
		case <-hbTick.C:
			waitTimer.Stop()
			sent.Add(sendHeartbeatSweep(conns, protoName, pingBytes))
		}
	}
	return sent.Load()
}

func sendHeartbeatSweep(conns []net.Conn, protoName string, pingBytes []byte) int64 {
	var sent atomic.Int64
	var wg sync.WaitGroup
	shards := min(heartbeatWorkerShards, max(1, len(conns)))
	chunk := max(1, (len(conns)+shards-1)/shards)
	wsPingPayload := []byte(wsJSONRPCPingFrameText)
	for s := 0; s < len(conns); s += chunk {
		e := min(len(conns), s+chunk)
		wg.Add(1)
		go func(a, b int) {
			defer wg.Done()
			buf := make([]byte, 128)
			for j := a; j < b; j++ {
				c := conns[j]
				if c == nil {
					continue
				}
				_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
				var err error
				if protoName == ProtocolTCP {
					_, err = c.Write(pingBytes)
				} else {
					err = wsWriteText(c, wsPingPayload)
				}
				if err == nil {
					sent.Add(1)
					_ = c.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
					_, _ = c.Read(buf)
				}
			}
		}(s, e)
	}
	wg.Wait()
	return sent.Load()
}

func pacedCloseConnections(conns []net.Conn, closeRate int) int64 {
	if len(conns) == 0 {
		return 0
	}
	batch := max(1, closeRate/pacingTicksPerSecond)
	tick := time.NewTicker(time.Second / pacingTicksPerSecond)
	defer tick.Stop()
	var closed int64
	for i := 0; i < len(conns); i += batch {
		end := min(len(conns), i+batch)
		for j := i; j < end; j++ {
			if c := conns[j]; c != nil {
				_ = c.Close()
				conns[j] = nil
				closed++
			}
		}
		if end < len(conns) {
			<-tick.C
		}
	}
	return closed
}

func dialWKProto(ctx context.Context, addr, uid, token, clientKey string, timeout time.Duration) (net.Conn, string, error) {
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, classifyDialError(err), err
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	proto := codec.New()
	pkt := &frame.ConnectPacket{
		Version:         frame.LatestVersion,
		ClientKey:       clientKey,
		DeviceID:        "tcp-d-1",
		DeviceFlag:      frame.APP,
		ClientTimestamp: time.Now().UnixMilli(),
		UID:             uid,
		Token:           token,
	}
	data, err := proto.EncodeFrame(pkt, frame.LatestVersion)
	if err != nil {
		_ = conn.Close()
		return nil, "encode_error", err
	}
	for len(data) > 0 {
		n, writeErr := conn.Write(data)
		if writeErr != nil {
			_ = conn.Close()
			return nil, classifyIOError("write", writeErr), writeErr
		}
		data = data[n:]
	}
	f, err := proto.DecodePacketWithConn(conn, frame.LatestVersion)
	if err != nil {
		_ = conn.Close()
		return nil, classifyIOError("connack_read", err), err
	}
	ack, ok := f.(*frame.ConnackPacket)
	if !ok {
		_ = conn.Close()
		return nil, "unexpected_frame", fmt.Errorf("expected CONNACK, got %T", f)
	}
	if ack.ReasonCode != frame.ReasonSuccess {
		_ = conn.Close()
		return nil, "connack_rejected", fmt.Errorf("connack rejected: %s", ack.ReasonCode)
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, "", nil
}

func dialWSConnect(ctx context.Context, rawURL, uid, token string, deviceFlag uint8, timeout time.Duration) (net.Conn, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return nil, "invalid_url", fmt.Errorf("invalid ws url: %w", err)
	}
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, classifyDialError(err), err
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	key := base64.StdEncoding.EncodeToString(keyBytes[:])
	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", path, u.Host, key)
	if _, err := io.WriteString(conn, req); err != nil {
		_ = conn.Close()
		return nil, classifyIOError("ws_upgrade_write", err), err
	}
	br := bufio.NewReaderSize(conn, 512)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		_ = conn.Close()
		if err != nil {
			return nil, classifyIOError("ws_upgrade_read", err), err
		}
		return nil, "ws_upgrade_rejected", fmt.Errorf("ws upgrade failed: %s", strings.TrimSpace(statusLine))
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			_ = conn.Close()
			return nil, classifyIOError("ws_upgrade_read", err), err
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	connectMsg := fmt.Sprintf(`{"jsonrpc":"2.0","id":"c1","method":"connect","params":{"uid":%q,"token":%q,"deviceId":"ws-d-1","deviceFlag":%d,"clientTimestamp":%d}}`,
		uid, token, deviceFlag, time.Now().UnixMilli())
	if err := wsWriteText(conn, []byte(connectMsg)); err != nil {
		_ = conn.Close()
		return nil, classifyIOError("ws_connect_write", err), err
	}
	_, payload, err := wsReadFrame(br)
	if err != nil {
		_ = conn.Close()
		return nil, classifyIOError("ws_connect_read", err), err
	}
	if bytes.Contains(payload, []byte(`"error"`)) {
		_ = conn.Close()
		return nil, "ws_connect_rejected", fmt.Errorf("ws connect rejected")
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, "", nil
}

func wsWriteText(w io.Writer, payload []byte) error {
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	n := len(payload)
	var hdr [14]byte
	hdr[0] = 0x81 // FIN + Text
	hLen := 2
	switch {
	case n < 126:
		hdr[1] = 0x80 | byte(n)
	case n <= 65535:
		hdr[1] = 0x80 | 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		hLen = 4
	default:
		hdr[1] = 0x80 | 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		hLen = 10
	}
	copy(hdr[hLen:hLen+4], mask[:])
	hLen += 4
	buf := make([]byte, hLen+n)
	copy(buf[:hLen], hdr[:hLen])
	for i := 0; i < n; i++ {
		buf[hLen+i] = payload[i] ^ mask[i&3]
	}
	_, err := w.Write(buf)
	return err
}

func wsReadFrame(r *bufio.Reader) (byte, []byte, error) {
	var b [2]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, nil, err
	}
	opcode := b[0] & 0x0f
	masked := (b[1] & 0x80) != 0
	length := int64(b[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = int64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = int64(binary.BigEndian.Uint64(ext[:]))
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	if length < 0 || length > wsMaxReadFrameBytes {
		return 0, nil, fmt.Errorf("ws frame too large: %d", length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
	}
	return opcode, payload, nil
}

func classifyDialError(err error) string {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "dial_timeout"
	}
	return "dial_error"
}

func classifyIOError(stage string, err error) string {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return stage + "_timeout"
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return stage + "_eof"
	}
	return stage + "_error"
}
