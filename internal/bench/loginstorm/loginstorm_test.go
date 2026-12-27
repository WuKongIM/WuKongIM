package loginstorm

import (
	"context"
	"encoding/json"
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

func TestConfigValidateRejectsInvalidInputs(t *testing.T) {
	base := func() Config {
		cfg := DefaultConfig()
		cfg.APIAddrs = []string{"http://127.0.0.1:5001"}
		cfg.GatewayTCPAddrs = []string{"127.0.0.1:5100"}
		return cfg
	}

	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr string
	}{
		{name: "missing api", mutate: func(c *Config) { c.APIAddrs = nil }, wantErr: "--api is required"},
		{name: "empty api entry", mutate: func(c *Config) { c.APIAddrs = []string{"  "} }, wantErr: "must not be empty"},
		{name: "zero users", mutate: func(c *Config) { c.Users = 0 }, wantErr: "users must be greater than zero"},
		{name: "zero conversations", mutate: func(c *Config) { c.ConversationsPerUser = 0 }, wantErr: "conversations must be greater than zero"},
		{name: "negative hidden", mutate: func(c *Config) { c.HiddenConversations = -1 }, wantErr: "hidden-conversations"},
		{name: "hidden equals total", mutate: func(c *Config) { c.HiddenConversations = c.ConversationsPerUser }, wantErr: "hidden-conversations"},
		{name: "bad page size", mutate: func(c *Config) { c.PageSize = 0 }, wantErr: "page-size"},
		{name: "zero concurrency", mutate: func(c *Config) { c.Concurrency = 0 }, wantErr: "concurrency"},
		{name: "zero duration", mutate: func(c *Config) { c.Duration = 0 }, wantErr: "duration"},
		{name: "bad request timeout", mutate: func(c *Config) { c.RequestTimeout = 0 }, wantErr: "request-timeout"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base()
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate() error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func startMockWKProtoGateway(t *testing.T, reason frame.ReasonCode) (string, *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var connects atomic.Int64
	proto := codec.New()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				var acc []byte
				tmp := make([]byte, 4096)
				var f frame.Frame
				for {
					n, err := c.Read(tmp)
					if err != nil || n == 0 {
						return
					}
					acc = append(acc, tmp[:n]...)
					decoded, size, decErr := proto.DecodeFrame(acc, frame.LatestVersion)
					if decErr == nil && size > 0 {
						f = decoded
						break
					}
				}
				if _, ok := f.(*frame.ConnectPacket); !ok {
					return
				}
				connects.Add(1)
				ack, err := proto.EncodeFrame(&frame.ConnackPacket{
					Framer:        frame.Framer{FrameType: frame.CONNACK, HasServerVersion: true},
					ServerVersion: frame.LatestVersion,
					ReasonCode:    reason,
					NodeId:        1,
				}, frame.LatestVersion)
				if err != nil {
					return
				}
				_, _ = c.Write(ack)
				// Wait briefly until client closes cleanly.
				_, _ = c.Read(tmp)
			}(conn)
		}
	}()

	return ln.Addr().String(), &connects
}

func TestRunnerExecutesRealConnectAndZeroCoveragePaginatedSync(t *testing.T) {
	gwAddr, connects := startMockWKProtoGateway(t, frame.ReasonSuccess)

	var (
		mu             sync.Mutex
		tokensCreated  int
		messagesSeeded int
		hiddenDeleted  int
		listPage1Calls int
		listPage2Calls int
		nonzeroCovSeen bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/token":
			mu.Lock()
			tokensCreated++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":200}`))
		case "/message/send":
			mu.Lock()
			messagesSeeded++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"message_id":1,"message_seq":1}`))
		case "/conversations/delete":
			mu.Lock()
			hiddenDeleted++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":200}`))
		case "/conversation/list":
			var req struct {
				UID               string `json:"uid"`
				Cursor            string `json:"cursor"`
				Limit             int    `json:"limit"`
				CompletedCoverage int64  `json:"completed_coverage"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			mu.Lock()
			if req.CompletedCoverage != 0 {
				nonzeroCovSeen = true
			}
			if req.Cursor == "" {
				listPage1Calls++
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{
					"conversations": []map[string]any{{"channel_id": "c1", "channel_type": 1}},
					"next_cursor":   "page-2-token",
					"done":          false,
					"coverage":      100,
				})
				return
			}
			listPage2Calls++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"conversations": []map[string]any{{"channel_id": "c2", "channel_type": 1}},
				"next_cursor":   "",
				"done":          true,
				"coverage":      100,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	reportDir := t.TempDir()
	cfg := DefaultConfig()
	cfg.APIAddrs = []string{srv.URL}
	cfg.GatewayTCPAddrs = []string{gwAddr}
	cfg.RunID = "ls-test"
	cfg.Users = 4
	cfg.ConversationsPerUser = 6
	cfg.HiddenConversations = 2
	cfg.PageSize = 3
	cfg.Concurrency = 2
	cfg.Duration = 250 * time.Millisecond
	cfg.RequestTimeout = 3 * time.Second
	cfg.ReportDir = reportDir

	res, err := NewRunner(cfg).Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if res.Status != StatusPassed {
		t.Fatalf("Status = %q, want %q (completed=%d errors=%d list=%v)", res.Status, StatusPassed, res.CompletedLogins, res.Errors, res.ErrorsList)
	}
	if res.CompletedLogins == 0 || res.LoginsPerSecond <= 0 {
		t.Fatalf("expected positive logins/s, got completed=%d rate=%v", res.CompletedLogins, res.LoginsPerSecond)
	}
	if res.Errors != 0 || res.ErrorRate != 0 {
		t.Fatalf("expected zero errors, got errors=%d rate=%v", res.Errors, res.ErrorRate)
	}
	if connects.Load() < int64(res.CompletedLogins) {
		t.Fatalf("gateway connects = %d < completed logins %d", connects.Load(), res.CompletedLogins)
	}

	mu.Lock()
	defer mu.Unlock()
	if tokensCreated != 4 {
		t.Fatalf("tokensCreated = %d, want 4", tokensCreated)
	}
	if messagesSeeded != 24 {
		t.Fatalf("messagesSeeded = %d, want 24 (4*6)", messagesSeeded)
	}
	if hiddenDeleted != 8 {
		t.Fatalf("hiddenDeleted = %d, want 8 (4*2)", hiddenDeleted)
	}
	if nonzeroCovSeen {
		t.Fatalf("saw non-zero completed_coverage; zero-coverage contract violated")
	}
	if listPage1Calls == 0 || listPage2Calls < listPage1Calls {
		t.Fatalf("pagination mismatch: page1=%d page2=%d", listPage1Calls, listPage2Calls)
	}
	if res.ConnectP99 <= 0 || res.SyncP50 <= 0 || res.SyncP95 < res.SyncP50 || res.SyncP99 < res.SyncP95 {
		t.Fatalf("invalid latency percentiles: connP99=%v syncP50=%v syncP95=%v syncP99=%v", res.ConnectP99, res.SyncP50, res.SyncP95, res.SyncP99)
	}

	if err := WriteResult(reportDir, res); err != nil {
		t.Fatalf("WriteResult() error = %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(reportDir, "login_storm_report.json"))
	if err != nil {
		t.Fatalf("read login_storm_report.json: %v", err)
	}
	if strings.Contains(string(raw), "ls-test-u-") {
		t.Fatalf("login_storm_report.json leaked raw generated UIDs")
	}
}

func TestRunnerFailsClosedOnBadConversationListOrAuthFailure(t *testing.T) {
	t.Run("non-200 conversation list fails closed", func(t *testing.T) {
		gwAddr, _ := startMockWKProtoGateway(t, frame.ReasonSuccess)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/conversation/list" {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":200}`))
		}))
		defer srv.Close()

		cfg := DefaultConfig()
		cfg.APIAddrs = []string{srv.URL}
		cfg.GatewayTCPAddrs = []string{gwAddr}
		cfg.Users = 2
		cfg.ConversationsPerUser = 2
		cfg.Concurrency = 1
		cfg.Duration = 120 * time.Millisecond
		cfg.ReportDir = t.TempDir()

		res, _ := NewRunner(cfg).Run(context.Background())
		if res.Status != StatusFailed || res.Errors == 0 {
			t.Fatalf("expected failed status with errors, got status=%q errors=%d", res.Status, res.Errors)
		}
	})

	t.Run("truncated non-done pagination with empty cursor fails closed", func(t *testing.T) {
		gwAddr, _ := startMockWKProtoGateway(t, frame.ReasonSuccess)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/conversation/list" {
				_, _ = w.Write([]byte(`{"conversations":[],"next_cursor":"","done":false}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":200}`))
		}))
		defer srv.Close()

		cfg := DefaultConfig()
		cfg.APIAddrs = []string{srv.URL}
		cfg.GatewayTCPAddrs = []string{gwAddr}
		cfg.Users = 2
		cfg.ConversationsPerUser = 2
		cfg.Concurrency = 1
		cfg.Duration = 120 * time.Millisecond
		cfg.ReportDir = t.TempDir()

		res, _ := NewRunner(cfg).Run(context.Background())
		if res.Status != StatusFailed || res.Errors == 0 {
			t.Fatalf("expected failed status on truncated pagination, got status=%q errors=%d", res.Status, res.Errors)
		}
	})

	t.Run("gateway connect auth reject fails closed", func(t *testing.T) {
		gwAddr, _ := startMockWKProtoGateway(t, frame.ReasonAuthFail)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":200}`))
		}))
		defer srv.Close()

		cfg := DefaultConfig()
		cfg.APIAddrs = []string{srv.URL}
		cfg.GatewayTCPAddrs = []string{gwAddr}
		cfg.Users = 2
		cfg.ConversationsPerUser = 2
		cfg.Concurrency = 1
		cfg.Duration = 120 * time.Millisecond
		cfg.ReportDir = t.TempDir()

		res, _ := NewRunner(cfg).Run(context.Background())
		if res.Status != StatusFailed || res.Errors == 0 {
			t.Fatalf("expected failed status on connect auth rejection, got status=%q errors=%d", res.Status, res.Errors)
		}
	})
}
