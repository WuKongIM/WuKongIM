package connladder

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func TestConfigValidationFailureModes(t *testing.T) {
	base := DefaultConfig()
	base.APIAddrs = []string{"http://127.0.0.1:5001"}
	base.GatewayAddrs = []string{"127.0.0.1:5100"}

	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr string
	}{
		{name: "missing api", mutate: func(c *Config) { c.APIAddrs = nil }, wantErr: "--api"},
		{name: "empty api entry", mutate: func(c *Config) { c.APIAddrs = []string{"  "} }, wantErr: "api addrs"},
		{name: "missing gateway", mutate: func(c *Config) { c.GatewayAddrs = nil }, wantErr: "--gateway"},
		{name: "bad protocol", mutate: func(c *Config) { c.Protocol = "quic" }, wantErr: "protocol"},
		{name: "zero count", mutate: func(c *Config) { c.Count = 0 }, wantErr: "count"},
		{name: "zero rate", mutate: func(c *Config) { c.Rate = 0 }, wantErr: "rate"},
		{name: "negative hold", mutate: func(c *Config) { c.Hold = -time.Second }, wantErr: "hold"},
		{name: "negative heartbeat", mutate: func(c *Config) { c.Heartbeat = -time.Second }, wantErr: "heartbeat"},
		{name: "zero close rate", mutate: func(c *Config) { c.CloseRate = 0 }, wantErr: "close-rate"},
		{name: "zero concurrency", mutate: func(c *Config) { c.Concurrency = 0 }, wantErr: "concurrency"},
		{name: "bad max error rate", mutate: func(c *Config) { c.MaxErrorRate = 1.5 }, wantErr: "max-error-rate"},
		{name: "zero timeout", mutate: func(c *Config) { c.RequestTimeout = 0 }, wantErr: "request-timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate() error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func startFakeBenchTokenAPI(t *testing.T, wantToken string, status int, registered *atomic.Int64) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bench/v1/users/tokens" || r.Method != http.MethodPost {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if wantToken != "" && r.Header.Get("Authorization") != "Bearer "+wantToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if status >= 300 {
			http.Error(w, "injected failure", status)
			return
		}
		var req struct {
			Users []struct {
				UID string `json:"uid"`
			} `json:"users"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		registered.Add(int64(len(req.Users)))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func startFakeWKProtoTCPGateway(t *testing.T, reason frame.ReasonCode, connects, pings, closes *atomic.Int64) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer func() {
					_ = conn.Close()
					closes.Add(1)
				}()
				proto := codec.New()
				f, err := proto.DecodePacketWithConn(conn, frame.LatestVersion)
				if err != nil {
					return
				}
				if _, ok := f.(*frame.ConnectPacket); !ok {
					return
				}
				connects.Add(1)
				ackBytes, err := proto.EncodeFrame(&frame.ConnackPacket{ReasonCode: reason}, frame.LatestVersion)
				if err != nil {
					return
				}
				if _, err := conn.Write(ackBytes); err != nil {
					return
				}
				if reason != frame.ReasonSuccess {
					return
				}
				pongBytes, _ := proto.EncodeFrame(&frame.PongPacket{}, frame.LatestVersion)
				for {
					next, err := proto.DecodePacketWithConn(conn, frame.LatestVersion)
					if err != nil {
						return
					}
					if _, ok := next.(*frame.PingPacket); ok {
						pings.Add(1)
						_, _ = conn.Write(pongBytes)
					}
				}
			}(c)
		}
	}()
	return ln.Addr().String()
}

func startFakeWSJSONRPCGateway(t *testing.T, reject bool, connects, pings, closes *atomic.Int64) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer func() {
					_ = conn.Close()
					closes.Add(1)
				}()
				br := bufio.NewReader(conn)
				var secKey string
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}
					if strings.HasPrefix(strings.ToLower(line), "sec-websocket-key:") {
						secKey = strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
					}
					if line == "\r\n" || line == "\n" {
						break
					}
				}
				h := sha1.Sum([]byte(secKey + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
				accept := base64.StdEncoding.EncodeToString(h[:])
				resp := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n"
				if _, err := io.WriteString(conn, resp); err != nil {
					return
				}
				writeServerText := func(msg string) error {
					b := []byte(msg)
					var hdr [4]byte
					hdr[0] = 0x81
					if len(b) < 126 {
						hdr[1] = byte(len(b))
						if _, err := conn.Write(hdr[:2]); err != nil {
							return err
						}
					} else {
						hdr[1] = 126
						binary.BigEndian.PutUint16(hdr[2:4], uint16(len(b)))
						if _, err := conn.Write(hdr[:4]); err != nil {
							return err
						}
					}
					_, err := conn.Write(b)
					return err
				}
				for {
					var b [2]byte
					if _, err := io.ReadFull(br, b[:]); err != nil {
						return
					}
					masked := (b[1] & 0x80) != 0
					length := int(b[1] & 0x7f)
					if length == 126 {
						var ext [2]byte
						if _, err := io.ReadFull(br, ext[:]); err != nil {
							return
						}
						length = int(binary.BigEndian.Uint16(ext[:]))
					}
					var mask [4]byte
					if masked {
						if _, err := io.ReadFull(br, mask[:]); err != nil {
							return
						}
					}
					payload := make([]byte, length)
					if _, err := io.ReadFull(br, payload); err != nil {
						return
					}
					if masked {
						for i := range payload {
							payload[i] ^= mask[i&3]
						}
					}
					text := string(payload)
					if strings.Contains(text, `"method":"connect"`) {
						connects.Add(1)
						if reject {
							_ = writeServerText(`{"jsonrpc":"2.0","id":"c1","error":{"code":401,"message":"auth fail"}}`)
							return
						}
						if err := writeServerText(`{"jsonrpc":"2.0","id":"c1","result":{"ok":true}}`); err != nil {
							return
						}
					} else if strings.Contains(text, `"method":"ping"`) {
						pings.Add(1)
						_ = writeServerText(`{"jsonrpc":"2.0","id":"p1","result":{"ok":true}}`)
					}
				}
			}(c)
		}
	}()
	return "ws://" + ln.Addr().String()
}

func TestRunnerTCPLadderEndToEndAndRedactedReport(t *testing.T) {
	var registered, connects, pings, closes atomic.Int64
	api := startFakeBenchTokenAPI(t, "secret-bench-tok", http.StatusOK, &registered)
	gwAddr := startFakeWKProtoTCPGateway(t, frame.ReasonSuccess, &connects, &pings, &closes)

	reportDir := t.TempDir()
	cfg := DefaultConfig()
	cfg.APIAddrs = []string{api.URL}
	cfg.GatewayAddrs = []string{gwAddr}
	cfg.BenchToken = "secret-bench-tok"
	cfg.Protocol = ProtocolTCP
	cfg.RunID = "tcp-test"
	cfg.Prefix = "secret-uid-prefix"
	cfg.Count = 32
	cfg.Rate = 2000
	cfg.Hold = 120 * time.Millisecond
	cfg.Heartbeat = 40 * time.Millisecond
	cfg.CloseRate = 2000
	cfg.Concurrency = 16
	cfg.ReportDir = reportDir

	res, err := NewRunner(cfg).Run(context.Background())
	if err != nil {
		t.Fatalf("Run(tcp) error = %v, result = %+v", err, res)
	}
	if res.Status != StatusPassed || res.Connected != 32 || res.Errors != 0 || res.Closed != 32 {
		t.Fatalf("unexpected tcp result: %+v", res)
	}
	if registered.Load() != 32 || connects.Load() != 32 || pings.Load() < 32 {
		t.Fatalf("server counters registered=%d connects=%d pings=%d, want 32/32/>=32",
			registered.Load(), connects.Load(), pings.Load())
	}
	if err := WriteResult(reportDir, res); err != nil {
		t.Fatalf("WriteResult() error = %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(reportDir, "conn_ladder_report.json"))
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	if strings.Contains(string(raw), "secret-bench-tok") || strings.Contains(string(raw), "secret-uid-prefix") {
		t.Fatalf("report leaked raw token or uid prefix:\n%s", string(raw))
	}
}

func TestRunnerWSLadderEndToEnd(t *testing.T) {
	var registered, connects, pings, closes atomic.Int64
	api := startFakeBenchTokenAPI(t, "", http.StatusOK, &registered)
	wsURL := startFakeWSJSONRPCGateway(t, false, &connects, &pings, &closes)

	cfg := DefaultConfig()
	cfg.APIAddrs = []string{api.URL}
	cfg.GatewayAddrs = []string{wsURL}
	cfg.Protocol = ProtocolWS
	cfg.RunID = "ws-test"
	cfg.Count = 24
	cfg.Rate = 2000
	cfg.Hold = 100 * time.Millisecond
	cfg.Heartbeat = 40 * time.Millisecond
	cfg.CloseRate = 2000
	cfg.Concurrency = 16
	cfg.ReportDir = t.TempDir()

	res, err := NewRunner(cfg).Run(context.Background())
	if err != nil {
		t.Fatalf("Run(ws) error = %v, result = %+v", err, res)
	}
	if res.Status != StatusPassed || res.Connected != 24 || res.Errors != 0 || res.Closed != 24 {
		t.Fatalf("unexpected ws result: %+v", res)
	}
	if registered.Load() != 24 || connects.Load() != 24 || pings.Load() < 24 {
		t.Fatalf("ws counters registered=%d connects=%d pings=%d, want 24/24/>=24",
			registered.Load(), connects.Load(), pings.Load())
	}
}

func TestRunnerFailsClosedOnConnackRejectAndTokenFailure(t *testing.T) {
	t.Run("connack rejected exceeds error gate", func(t *testing.T) {
		var registered, connects, pings, closes atomic.Int64
		api := startFakeBenchTokenAPI(t, "", http.StatusOK, &registered)
		gwAddr := startFakeWKProtoTCPGateway(t, frame.ReasonAuthFail, &connects, &pings, &closes)

		cfg := DefaultConfig()
		cfg.APIAddrs = []string{api.URL}
		cfg.GatewayAddrs = []string{gwAddr}
		cfg.Protocol = ProtocolTCP
		cfg.Count = 8
		cfg.Rate = 1000
		cfg.Hold = 10 * time.Millisecond
		cfg.Heartbeat = 0
		cfg.CloseRate = 1000
		cfg.Concurrency = 4
		cfg.ReportDir = t.TempDir()

		res, err := NewRunner(cfg).Run(context.Background())
		if err == nil || res.Status != StatusFailed || res.Errors != 8 {
			t.Fatalf("expected fail-closed result on connack reject, got res=%+v err=%v", res, err)
		}
		if res.ErrorClasses["connack_rejected"] != 8 {
			t.Fatalf("ErrorClasses = %+v, want connack_rejected=8", res.ErrorClasses)
		}
	})

	t.Run("token registration http 500 fails closed without dialing", func(t *testing.T) {
		var registered, connects, pings, closes atomic.Int64
		api := startFakeBenchTokenAPI(t, "", http.StatusInternalServerError, &registered)
		gwAddr := startFakeWKProtoTCPGateway(t, frame.ReasonSuccess, &connects, &pings, &closes)

		cfg := DefaultConfig()
		cfg.APIAddrs = []string{api.URL}
		cfg.GatewayAddrs = []string{gwAddr}
		cfg.Protocol = ProtocolTCP
		cfg.Count = 8
		cfg.Rate = 1000
		cfg.Hold = 10 * time.Millisecond
		cfg.Heartbeat = 0
		cfg.CloseRate = 1000
		cfg.ReportDir = t.TempDir()

		res, err := NewRunner(cfg).Run(context.Background())
		if err == nil || res.Status != StatusFailed || connects.Load() != 0 {
			t.Fatalf("expected fail-closed token error with 0 dials, got res=%+v err=%v connects=%d", res, err, connects.Load())
		}
	})
}
