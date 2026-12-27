package loginstorm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	wkclient "github.com/WuKongIM/WuKongIM/pkg/client"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

const (
	maxLatencySamples = 100_000
	maxPagesPerSync   = 256
	maxErrorSamples   = 16
	maxResponseBytes  = 4 << 20
)

// Result is the machine-readable, identity-free output of a login-storm benchmark run.
type Result struct {
	// Status is passed when provisioning succeeded, at least one login completed, and zero errors occurred.
	Status string `json:"status"`
	// RunID is the stable identifier passed via configuration.
	RunID string `json:"run_id"`
	// Users is the seeded user count.
	Users int `json:"users"`
	// ConversationsPerUser is the seeded conversation count per user.
	ConversationsPerUser int `json:"conversations_per_user"`
	// HiddenConversations is the seeded hidden conversation count per user.
	HiddenConversations int `json:"hidden_conversations"`
	// PageSize is the /conversation/list page limit.
	PageSize int `json:"page_size"`
	// Concurrency is the worker count during the measured storm.
	Concurrency int `json:"concurrency"`
	// StartedAt is the measured storm start timestamp.
	StartedAt time.Time `json:"started_at"`
	// FinishedAt is the measured storm end timestamp.
	FinishedAt time.Time `json:"finished_at"`
	// ProvisionDuration is wall-clock time spent seeding tokens, conversations, and hidden markers.
	ProvisionDuration time.Duration `json:"provision_duration"`
	// MeasuredDuration is wall-clock time of the measured login storm.
	MeasuredDuration time.Duration `json:"measured_duration"`
	// CompletedLogins is the number of successful CONNECT + full zero-coverage /conversation/list passes.
	CompletedLogins int64 `json:"completed_logins"`
	// PagesFetched is the total number of /conversation/list pages fetched across completed logins.
	PagesFetched int64 `json:"pages_fetched"`
	// Errors is the total number of failed CONNECT or /conversation/list passes.
	Errors int64 `json:"errors"`
	// ErrorRate is Errors divided by (CompletedLogins + Errors).
	ErrorRate float64 `json:"error_rate"`
	// LoginsPerSecond is CompletedLogins divided by MeasuredDuration in seconds.
	LoginsPerSecond float64 `json:"logins_per_second"`
	// ConnectP50 is CONNECT -> CONNACK p50 latency.
	ConnectP50 time.Duration `json:"connect_p50"`
	// ConnectP95 is CONNECT -> CONNACK p95 latency.
	ConnectP95 time.Duration `json:"connect_p95"`
	// ConnectP99 is CONNECT -> CONNACK p99 latency.
	ConnectP99 time.Duration `json:"connect_p99"`
	// SyncP50 is full zero-coverage /conversation/list p50 latency.
	SyncP50 time.Duration `json:"sync_p50"`
	// SyncP95 is full zero-coverage /conversation/list p95 latency.
	SyncP95 time.Duration `json:"sync_p95"`
	// SyncP99 is full zero-coverage /conversation/list p99 latency.
	SyncP99 time.Duration `json:"sync_p99"`
	// ErrorsList holds bounded, redacted failure category summaries.
	ErrorsList []string `json:"errors_list,omitempty"`
	// ReportDir is the target directory for JSON and Markdown reports.
	ReportDir string `json:"report_dir"`
}

// Runner executes black-box WKProto CONNECT + zero-coverage /conversation/list storm tests.
type Runner struct {
	cfg    Config
	client *http.Client
}

// NewRunner constructs a black-box login-storm Runner.
func NewRunner(cfg Config) *Runner {
	if cfg.ProvisionConcurrency <= 0 {
		cfg.ProvisionConcurrency = 32
	}
	transport := &http.Transport{
		MaxIdleConns:        max(64, cfg.Concurrency*4),
		MaxIdleConnsPerHost: max(64, cfg.Concurrency*4),
		IdleConnTimeout:     60 * time.Second,
	}
	return &Runner{
		cfg: cfg,
		client: &http.Client{
			Transport: transport,
		},
	}
}

type seededUser struct {
	uid   string
	token string
}

// Run seeds users and conversations, then drives the measured login + zero-coverage sync storm.
func (r *Runner) Run(ctx context.Context) (Result, error) {
	res := Result{
		Status:               StatusFailed,
		RunID:                r.cfg.RunID,
		Users:                r.cfg.Users,
		ConversationsPerUser: r.cfg.ConversationsPerUser,
		HiddenConversations:  r.cfg.HiddenConversations,
		PageSize:             r.cfg.PageSize,
		Concurrency:          r.cfg.Concurrency,
		ReportDir:            r.cfg.ReportDir,
	}
	if err := r.cfg.Validate(); err != nil {
		res.ErrorsList = append(res.ErrorsList, "config_invalid")
		return res, err
	}

	gwAddrs, err := r.resolveGatewayAddrs(ctx)
	if err != nil {
		res.ErrorsList = append(res.ErrorsList, "route_discovery_failed")
		return res, err
	}

	provStart := time.Now()
	users, err := r.seedUsersAndConversations(ctx)
	res.ProvisionDuration = time.Since(provStart)
	if err != nil {
		res.ErrorsList = append(res.ErrorsList, "provision_failed")
		return res, err
	}

	stormCtx, cancel := context.WithTimeout(ctx, r.cfg.Duration)
	defer cancel()

	var (
		completed   atomic.Int64
		pagesTotal  atomic.Int64
		errCount    atomic.Int64
		rrSeq       atomic.Uint64
		sampleMu    sync.Mutex
		connSamples = make([]int64, 0, min(maxLatencySamples, r.cfg.Concurrency*64))
		syncSamples = make([]int64, 0, min(maxLatencySamples, r.cfg.Concurrency*64))
		errSamples  = make([]string, 0, maxErrorSamples)
	)

	recordSample := func(connNs, syncNs int64) {
		sampleMu.Lock()
		if len(connSamples) < maxLatencySamples {
			connSamples = append(connSamples, connNs)
		}
		if len(syncSamples) < maxLatencySamples {
			syncSamples = append(syncSamples, syncNs)
		}
		sampleMu.Unlock()
	}
	recordErr := func(category string) {
		errCount.Add(1)
		sampleMu.Lock()
		if len(errSamples) < maxErrorSamples {
			errSamples = append(errSamples, category)
		}
		sampleMu.Unlock()
	}

	res.StartedAt = time.Now()
	var wg sync.WaitGroup
	for w := 0; w < r.cfg.Concurrency; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for {
				if stormCtx.Err() != nil {
					return
				}
				idx := rrSeq.Add(1) - 1
				user := users[idx%uint64(len(users))]
				apiAddr := r.cfg.APIAddrs[idx%uint64(len(r.cfg.APIAddrs))]
				gwAddr := gwAddrs[idx%uint64(len(gwAddrs))]
				deviceID := fmt.Sprintf("ls-dev-%d-%d", workerID, idx%1024)

				connDur, syncDur, pages, cat := r.executeOneLogin(ctx, apiAddr, gwAddr, user, deviceID)
				if cat != "" {
					if ctx.Err() != nil && cat == "context_done" {
						return
					}
					recordErr(cat)
					continue
				}
				completed.Add(1)
				pagesTotal.Add(int64(pages))
				recordSample(connDur.Nanoseconds(), syncDur.Nanoseconds())
			}
		}(w)
	}
	wg.Wait()
	res.FinishedAt = time.Now()
	res.MeasuredDuration = max(res.FinishedAt.Sub(res.StartedAt), time.Millisecond)

	res.CompletedLogins = completed.Load()
	res.PagesFetched = pagesTotal.Load()
	res.Errors = errCount.Load()
	res.ErrorsList = errSamples
	if total := res.CompletedLogins + res.Errors; total > 0 {
		res.ErrorRate = float64(res.Errors) / float64(total)
	}
	res.LoginsPerSecond = float64(res.CompletedLogins) / res.MeasuredDuration.Seconds()

	res.ConnectP50, res.ConnectP95, res.ConnectP99 = percentiles(connSamples)
	res.SyncP50, res.SyncP95, res.SyncP99 = percentiles(syncSamples)

	if res.CompletedLogins > 0 && res.Errors == 0 {
		res.Status = StatusPassed
		return res, nil
	}
	return res, nil
}

func (r *Runner) resolveGatewayAddrs(ctx context.Context) ([]string, error) {
	if len(r.cfg.GatewayTCPAddrs) > 0 {
		return append([]string(nil), r.cfg.GatewayTCPAddrs...), nil
	}
	out := make([]string, 0, len(r.cfg.APIAddrs))
	seen := make(map[string]struct{}, len(r.cfg.APIAddrs))
	for _, api := range r.cfg.APIAddrs {
		var route struct {
			TCPAddr string `json:"tcp_addr"`
		}
		if err := r.getJSON(ctx, api, "/route", &route); err != nil {
			return nil, fmt.Errorf("discover tcp route from %s: %w", api, err)
		}
		addr := strings.TrimSpace(route.TCPAddr)
		if addr == "" {
			return nil, fmt.Errorf("%s/route returned empty tcp_addr; pass --gateway explicitly", api)
		}
		if _, ok := seen[addr]; !ok {
			seen[addr] = struct{}{}
			out = append(out, addr)
		}
	}
	return out, nil
}

func (r *Runner) seedUsersAndConversations(ctx context.Context) ([]seededUser, error) {
	users := make([]seededUser, r.cfg.Users)
	runPrefix := strings.TrimSpace(r.cfg.RunID)
	if runPrefix == "" {
		runPrefix = "login-storm"
	}
	for i := range users {
		users[i] = seededUser{
			uid:   fmt.Sprintf("%s-u-%06d", runPrefix, i),
			token: fmt.Sprintf("tok-%s-%06d", runPrefix, i),
		}
	}

	sem := make(chan struct{}, r.cfg.ProvisionConcurrency)
	errCh := make(chan error, 1)
	seedCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	seedPayload := base64.StdEncoding.EncodeToString([]byte("ls-seed"))

	for i, u := range users {
		if seedCtx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, user seededUser) {
			defer wg.Done()
			defer func() { <-sem }()

			apiAddr := r.cfg.APIAddrs[idx%len(r.cfg.APIAddrs)]
			tokenBody := map[string]any{
				"uid":          user.uid,
				"token":        user.token,
				"device_flag":  0,
				"device_level": 1,
			}
			if err := r.postJSON(seedCtx, apiAddr, "/user/token", tokenBody, nil); err != nil {
				select {
				case errCh <- fmt.Errorf("register user token: %w", err):
					cancel()
				default:
				}
				return
			}

			for cIdx := 0; cIdx < r.cfg.ConversationsPerUser; cIdx++ {
				if seedCtx.Err() != nil {
					return
				}
				peerUID := fmt.Sprintf("%s-p-%06d", runPrefix, cIdx)
				msgBody := map[string]any{
					"from_uid":     peerUID,
					"channel_id":   user.uid,
					"channel_type": 1,
					"payload":      seedPayload,
				}
				if err := r.postJSON(seedCtx, apiAddr, "/message/send", msgBody, nil); err != nil {
					select {
					case errCh <- fmt.Errorf("seed conversation message: %w", err):
						cancel()
					default:
					}
					return
				}
				if cIdx < r.cfg.HiddenConversations {
					delBody := map[string]any{
						"uid":          user.uid,
						"channel_id":   peerUID,
						"channel_type": 1,
					}
					if err := r.postJSON(seedCtx, apiAddr, "/conversations/delete", delBody, nil); err != nil {
						select {
						case errCh <- fmt.Errorf("hide seeded conversation: %w", err):
							cancel()
						default:
						}
						return
					}
				}
			}
		}(i, u)
	}
	wg.Wait()
	select {
	case err := <-errCh:
		return nil, err
	default:
		return users, nil
	}
}

func (r *Runner) executeOneLogin(ctx context.Context, apiAddr, gwAddr string, user seededUser, deviceID string) (time.Duration, time.Duration, int, string) {
	reqCtx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
	defer cancel()

	// 1. Fresh WKProto TCP CONNECT -> CONNACK handshake.
	c, err := wkclient.New(wkclient.Config{
		Addr:             gwAddr,
		Token:            user.token,
		OperationTimeout: r.cfg.RequestTimeout,
	})
	if err != nil {
		return 0, 0, 0, "client_init_error"
	}
	defer func() { _ = c.Close() }()

	connStart := time.Now()
	if _, err := c.Connect(reqCtx, wkclient.ConnectOptions{
		UID:        user.uid,
		DeviceID:   deviceID,
		DeviceFlag: frame.APP,
		Token:      user.token,
	}); err != nil {
		if ctx.Err() != nil {
			return 0, 0, 0, "context_done"
		}
		return 0, 0, 0, "connect_failed"
	}
	connDur := time.Since(connStart)

	// 2. Zero-coverage full paginated POST /conversation/list through done == true.
	syncStart := time.Now()
	cursor := ""
	pages := 0
	for page := 0; page < maxPagesPerSync; page++ {
		var resp struct {
			NextCursor string `json:"next_cursor"`
			Done       bool   `json:"done"`
		}
		body := map[string]any{
			"uid":                user.uid,
			"cursor":             cursor,
			"limit":              r.cfg.PageSize,
			"completed_coverage": 0,
		}
		if err := r.postJSON(reqCtx, apiAddr, "/conversation/list", body, &resp); err != nil {
			if ctx.Err() != nil {
				return 0, 0, 0, "context_done"
			}
			return 0, 0, 0, "conversation_list_http_error"
		}
		pages++
		if resp.Done {
			return connDur, time.Since(syncStart), pages, ""
		}
		if strings.TrimSpace(resp.NextCursor) == "" {
			return 0, 0, 0, "conversation_list_empty_cursor"
		}
		cursor = resp.NextCursor
	}
	return 0, 0, 0, "conversation_list_max_pages_exceeded"
}

func (r *Runner) getJSON(ctx context.Context, baseURL, path string, out any) error {
	reqCtx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
	defer cancel()
	url := strings.TrimRight(baseURL, "/") + path
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if tok := strings.TrimSpace(r.cfg.APIToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s returned status %d", path, resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode %s: %w", path, err)
		}
	}
	return nil
}

func (r *Runner) postJSON(ctx context.Context, baseURL, path string, body any, out any) error {
	reqCtx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
	defer cancel()
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	url := strings.TrimRight(baseURL, "/") + path
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := strings.TrimSpace(r.cfg.APIToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("POST %s returned status %d", path, resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode %s: %w", path, err)
		}
	}
	return nil
}

func percentiles(samples []int64) (time.Duration, time.Duration, time.Duration) {
	if len(samples) == 0 {
		return 0, 0, 0
	}
	cp := append([]int64(nil), samples...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	pick := func(q float64) time.Duration {
		idx := int(float64(len(cp)-1) * q)
		if idx < 0 {
			idx = 0
		}
		if idx >= len(cp) {
			idx = len(cp) - 1
		}
		return time.Duration(cp[idx])
	}
	return pick(0.50), pick(0.95), pick(0.99)
}
