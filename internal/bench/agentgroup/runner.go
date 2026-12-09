package agentgroup

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	benchmetrics "github.com/WuKongIM/WuKongIM/internal/bench/metrics"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

const (
	// StatusPassed indicates all executed phases and hard gates succeeded.
	StatusPassed = "passed"
	// StatusFailed indicates at least one request, metrics read, or hard gate failed.
	StatusFailed = "failed"

	channelMemberBatchSize = 256
	maxErrorSamples        = 16
)

// Result is the complete machine-readable output of an AgentGroup benchmark run.
type Result struct {
	// Status is passed when every executed phase and hard gate succeeded.
	Status string `json:"status"`
	// RunID is the stable identifier embedded in generated channels and users.
	RunID string `json:"run_id"`
	// Mode is compare, selective, or broadcast.
	Mode string `json:"mode"`
	// Shape records the configured member and delivery geometry.
	Shape Shape `json:"shape"`
	// StartedAt is the wall-clock start timestamp.
	StartedAt time.Time `json:"started_at"`
	// FinishedAt is the wall-clock finish timestamp.
	FinishedAt time.Time `json:"finished_at"`
	// Duration is the total wall-clock run duration including provisioning.
	Duration time.Duration `json:"duration"`
	// ProvisionDuration is the time spent registering tokens, dialing WebSockets, and creating channels.
	ProvisionDuration time.Duration `json:"provision_duration"`
	// Selective holds the Selective Wakeup phase result when executed.
	Selective *PhaseResult `json:"selective,omitempty"`
	// Broadcast holds the Broadcast phase result when executed.
	Broadcast *PhaseResult `json:"broadcast,omitempty"`
	// Comparison holds the Selective vs Broadcast delta when Mode == compare.
	Comparison *ComparisonSummary `json:"comparison,omitempty"`
	// Gates aggregates all hard correctness gates across executed phases.
	Gates []GateResult `json:"gates"`
	// Errors holds bounded redacted diagnostic errors encountered during execution.
	Errors []string `json:"errors,omitempty"`
	// ReportDir is the directory where JSON and Markdown reports are written.
	ReportDir string `json:"report_dir"`
}

// PhaseResult captures measured throughput, latency, delivery exactness, and server deltas for one phase.
type PhaseResult struct {
	// Mode is selective or broadcast.
	Mode string `json:"mode"`
	// StartedAt is the measured phase start timestamp (after warmup and before-metrics cut).
	StartedAt time.Time `json:"started_at"`
	// FinishedAt is the measured phase finish timestamp (after drain).
	FinishedAt time.Time `json:"finished_at"`
	// Duration is total measured phase duration (SendDuration + DrainDuration).
	Duration time.Duration `json:"duration"`
	// SendDuration is elapsed time from first send to final SENDACK.
	SendDuration time.Duration `json:"send_duration"`
	// DrainDuration is elapsed time after final SENDACK until expected deliveries settle.
	DrainDuration time.Duration `json:"drain_duration"`
	// MessagesSent is the total number of measured messages attempted.
	MessagesSent int `json:"messages_sent"`
	// SendOK is the number of messages acknowledged with ReasonSuccess.
	SendOK int `json:"send_ok"`
	// SendErrors is the number of failed or rejected send RPCs.
	SendErrors int `json:"send_errors"`
	// AchievedQPS is SendOK divided by SendDuration in seconds.
	AchievedQPS float64 `json:"achieved_qps"`
	// ExpectedRecv is total expected client recv notifications across all subscribers.
	ExpectedRecv int `json:"expected_recv"`
	// DeliveredRecv is total unique expected client recv notifications observed.
	DeliveredRecv int `json:"delivered_recv"`
	// DuplicateRecv is duplicate expected recv notifications observed.
	DuplicateRecv int `json:"duplicate_recv"`
	// UntargetedLeaks is recv notifications received by untargeted agents in selective mode.
	UntargetedLeaks int `json:"untargeted_leaks"`
	// RecvPerMessage is DeliveredRecv divided by SendOK.
	RecvPerMessage float64 `json:"recv_per_message"`
	// SendP50 is send->SENDACK p50 latency.
	SendP50 time.Duration `json:"send_p50"`
	// SendP95 is send->SENDACK p95 latency.
	SendP95 time.Duration `json:"send_p95"`
	// SendP99 is send->SENDACK p99 latency.
	SendP99 time.Duration `json:"send_p99"`
	// SendMax is maximum send->SENDACK latency.
	SendMax time.Duration `json:"send_max"`
	// RecvP50 is end-to-end send->recv p50 delivery latency.
	RecvP50 time.Duration `json:"recv_p50"`
	// RecvP95 is end-to-end send->recv p95 delivery latency.
	RecvP95 time.Duration `json:"recv_p95"`
	// RecvP99 is end-to-end send->recv p99 delivery latency.
	RecvP99 time.Duration `json:"recv_p99"`
	// RecvMax is maximum end-to-end send->recv delivery latency.
	RecvMax time.Duration `json:"recv_max"`
	// MetricsAvailable reports whether Prometheus /metrics deltas were captured for this phase.
	MetricsAvailable bool `json:"metrics_available"`
	// ServerMetrics records server-side AgentGroup and Go allocator deltas.
	ServerMetrics AgentGroupMetricsDelta `json:"server_metrics"`
	// Gates holds per-phase hard gates.
	Gates []GateResult `json:"gates"`
}

// Runner executes black-box AgentGroup Selective Wakeup and Broadcast benchmarks via public APIs.
type Runner struct {
	cfg    Config
	client *http.Client
}

// NewRunner constructs a black-box AgentGroup benchmark runner.
func NewRunner(cfg Config) *Runner {
	timeout := cfg.RequestTimeout
	if timeout <= 0 {
		timeout = DefaultConfig().RequestTimeout
	}
	return &Runner{
		cfg: cfg,
		client: &http.Client{
			Timeout: timeout,
		},
	}
}

// Run executes the configured AgentGroup benchmark and returns a complete Result.
func (r *Runner) Run(ctx context.Context) (Result, error) {
	if r == nil {
		return Result{Status: StatusFailed}, fmt.Errorf("agentgroup runner is nil")
	}
	cfg := r.cfg
	if strings.TrimSpace(cfg.RunID) == "" {
		cfg.RunID = DefaultConfig().RunID
	}
	started := time.Now()
	result := Result{
		Status:    StatusFailed,
		RunID:     cfg.RunID,
		Mode:      cfg.Mode,
		Shape:     cfg.Shape(),
		StartedAt: started,
		ReportDir: cfg.ReportDir,
	}
	if err := cfg.Validate(); err != nil {
		result.FinishedAt = time.Now()
		result.Duration = result.FinishedAt.Sub(started)
		result.Errors = append(result.Errors, err.Error())
		return result, err
	}

	var errList []string
	recordErr := func(err error) {
		if err == nil {
			return
		}
		if len(errList) < maxErrorSamples {
			errList = append(errList, err.Error())
		}
	}

	provStart := time.Now()
	wsAddrs, err := r.resolveWSAddrs(ctx, cfg)
	if err != nil {
		recordErr(err)
		return finalizeFailed(result, started, errList, err)
	}

	runPrefix := fmt.Sprintf("wkbench-ag-%s-%d", sanitizeID(cfg.RunID), started.UnixNano()%1_000_000)
	humanUIDs := make([]string, cfg.Humans)
	agentUIDs := make([]string, cfg.Agents)
	allSpecs := make([]memberSpec, 0, cfg.Humans+cfg.Agents)
	for i := 0; i < cfg.Humans; i++ {
		uid := fmt.Sprintf("%s-h-%04d", runPrefix, i)
		humanUIDs[i] = uid
		allSpecs = append(allSpecs, memberSpec{UID: uid, Role: "human"})
	}
	for i := 0; i < cfg.Agents; i++ {
		uid := fmt.Sprintf("%s-a-%04d", runPrefix, i)
		agentUIDs[i] = uid
		allSpecs = append(allSpecs, memberSpec{UID: uid, Role: "agent"})
	}

	// Provision user tokens with bounded concurrency.
	if err := r.registerAllTokens(ctx, cfg, allSpecs, runPrefix); err != nil {
		recordErr(err)
		return finalizeFailed(result, started, errList, err)
	}

	// Establish JSON-RPC 2.0 WebSocket sessions for all members once and reuse across phases.
	humanConns, agentConns, err := r.connectAllMembers(ctx, cfg, wsAddrs, humanUIDs, agentUIDs, runPrefix)
	if err != nil {
		recordErr(err)
		return finalizeFailed(result, started, errList, err)
	}
	defer func() {
		for _, c := range humanConns {
			if c != nil {
				c.Close()
			}
		}
		for _, c := range agentConns {
			if c != nil {
				c.Close()
			}
		}
	}()

	// Keep WebSocket sessions alive during long runs via a single shared ticker.
	pingStop := make(chan struct{})
	defer close(pingStop)
	go runPoolKeepalive(ctx, pingStop, humanConns, agentConns)

	phasesToRun := []string{cfg.Mode}
	if cfg.Mode == ModeCompare {
		phasesToRun = []string{ModeSelective, ModeBroadcast}
	}

	channelIDs := make(map[string]string, len(phasesToRun))
	for _, phaseMode := range phasesToRun {
		chID := fmt.Sprintf("%s-ch-%s", runPrefix, phaseMode)
		if err := r.createAgentGroupChannel(ctx, cfg, chID, allSpecs); err != nil {
			recordErr(err)
			return finalizeFailed(result, started, errList, err)
		}
		channelIDs[phaseMode] = chID
	}

	// Warm each room with one broadcast message and drain deliveries to prove
	// presence convergence and hot metadata cache before cutting metrics.
	if cfg.WarmChannels {
		for _, phaseMode := range phasesToRun {
			if err := r.warmChannel(ctx, cfg, channelIDs[phaseMode], phaseMode, humanConns, agentConns); err != nil {
				recordErr(err)
				return finalizeFailed(result, started, errList, err)
			}
		}
	}
	result.ProvisionDuration = time.Since(provStart)

	payloadBytes := buildBenchPayload(cfg.PayloadBytes)
	var firstPhaseErr error
	for _, phaseMode := range phasesToRun {
		phase, phaseErr := r.runPhase(
			ctx,
			cfg,
			phaseMode,
			channelIDs[phaseMode],
			humanConns,
			agentConns,
			agentUIDs,
			payloadBytes,
		)
		if phaseErr != nil {
			recordErr(phaseErr)
			if firstPhaseErr == nil {
				firstPhaseErr = phaseErr
			}
		}
		result.Gates = append(result.Gates, prefixGates(phaseMode, phase.Gates)...)
		phaseCopy := phase
		if phaseMode == ModeSelective {
			result.Selective = &phaseCopy
		} else {
			result.Broadcast = &phaseCopy
		}
	}

	if result.Selective != nil && result.Broadcast != nil {
		cmp := ComputeComparison(*result.Selective, *result.Broadcast)
		result.Comparison = &cmp
	}

	result.Errors = errList
	result.FinishedAt = time.Now()
	result.Duration = result.FinishedAt.Sub(started)
	if firstPhaseErr == nil && len(errList) == 0 && gatesPassed(result.Gates) {
		result.Status = StatusPassed
		return result, nil
	}
	if firstPhaseErr != nil {
		return result, firstPhaseErr
	}
	return result, fmt.Errorf("agent-group hard gates failed")
}

func finalizeFailed(result Result, started time.Time, errs []string, err error) (Result, error) {
	result.Errors = errs
	result.FinishedAt = time.Now()
	result.Duration = result.FinishedAt.Sub(started)
	return result, err
}

func (r *Runner) runPhase(
	ctx context.Context,
	cfg Config,
	phaseMode string,
	channelID string,
	humanConns []*wsMemberConn,
	agentConns []*wsMemberConn,
	agentUIDs []string,
	payloadJSON []byte,
) (PhaseResult, error) {
	phase := PhaseResult{
		Mode:         phaseMode,
		MessagesSent: cfg.Messages,
	}

	msgPrefix := fmt.Sprintf("m-%s-", phaseMode)
	tracker := newPhaseTracker(phaseMode, msgPrefix, cfg.Humans, cfg.Agents, cfg.WakeTargets, cfg.Messages)
	setPoolObserver(humanConns, agentConns, tracker.observeRecv)
	defer setPoolObserver(humanConns, agentConns, nil)

	var beforeSnap benchmetrics.PrometheusSnapshot
	var metricsErr error
	if !cfg.SkipMetrics {
		beforeSnap, metricsErr = r.readMetrics(ctx, cfg)
		if metricsErr != nil {
			return phase, fmt.Errorf("read before metrics (%s): %w", phaseMode, metricsErr)
		}
	}

	phase.StartedAt = time.Now()
	sendStart := phase.StartedAt

	var (
		sendOK    atomic.Int64
		sendErrs  atomic.Int64
		latMu     sync.Mutex
		sendLats  = make([]time.Duration, 0, cfg.Messages)
		sendMax   time.Duration
		firstErr  error
		firstOnce sync.Once
	)

	workers := cfg.Concurrency
	if workers > cfg.Messages {
		workers = cfg.Messages
	}
	jobs := make(chan int, workers*2)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for msgIdx := range jobs {
				sender := humanConns[senderHumanIndex(msgIdx, cfg.Humans)]
				clientMsgNo := fmt.Sprintf("%s%d", msgPrefix, msgIdx)
				traceID := fmt.Sprintf("tr-%s-%d", phaseMode, msgIdx)
				var wakeUIDs []string
				wakeAll := false
				if phaseMode == ModeSelective {
					indices := targetAgentIndices(msgIdx, cfg.Agents, cfg.WakeTargets)
					wakeUIDs = make([]string, len(indices))
					for i, idx := range indices {
						wakeUIDs[i] = agentUIDs[idx]
					}
				} else {
					wakeAll = true
				}
				tracker.recordSent(msgIdx, time.Now())
				dur, err := sender.Send(ctx, channelID, clientMsgNo, payloadJSON, wakeUIDs, wakeAll, traceID)
				if err != nil {
					sendErrs.Add(1)
					firstOnce.Do(func() { firstErr = fmt.Errorf("%s send #%d failed: %w", phaseMode, msgIdx, err) })
					continue
				}
				sendOK.Add(1)
				latMu.Lock()
				sendLats = append(sendLats, dur)
				if dur > sendMax {
					sendMax = dur
				}
				latMu.Unlock()
			}
		}()
	}

	var ticker *time.Ticker
	if cfg.Rate > 0 {
		interval := time.Duration(float64(time.Second) / cfg.Rate)
		if interval < time.Microsecond {
			interval = time.Microsecond
		}
		ticker = time.NewTicker(interval)
		defer ticker.Stop()
	}

	for msgIdx := 0; msgIdx < cfg.Messages; msgIdx++ {
		if ticker != nil && msgIdx > 0 {
			select {
			case <-ctx.Done():
				close(jobs)
				wg.Wait()
				return phase, ctx.Err()
			case <-ticker.C:
			}
		}
		select {
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			return phase, ctx.Err()
		case jobs <- msgIdx:
		}
	}
	close(jobs)
	wg.Wait()

	phase.SendDuration = time.Since(sendStart)
	drainStart := time.Now()
	tracker.waitDone(ctx.Done(), cfg.DrainTimeout)
	phase.DrainDuration = time.Since(drainStart)
	phase.FinishedAt = time.Now()
	phase.Duration = phase.FinishedAt.Sub(phase.StartedAt)

	if !cfg.SkipMetrics {
		afterSnap, afterErr := r.readMetrics(ctx, cfg)
		if afterErr != nil {
			firstOnce.Do(func() { firstErr = fmt.Errorf("read after metrics (%s): %w", phaseMode, afterErr) })
		} else {
			phase.MetricsAvailable = true
			phase.ServerMetrics = AnalyzePrometheusDelta(beforeSnap, afterSnap, cfg.Messages)
		}
	}

	snap := tracker.snapshot()
	phase.SendOK = int(sendOK.Load())
	phase.SendErrors = int(sendErrs.Load())
	if phase.SendDuration > 0 && phase.SendOK > 0 {
		phase.AchievedQPS = float64(phase.SendOK) / phase.SendDuration.Seconds()
	}
	phase.ExpectedRecv = snap.ExpectedRecv
	phase.DeliveredRecv = snap.DeliveredRecv
	phase.DuplicateRecv = snap.DuplicateRecv
	phase.UntargetedLeaks = snap.UntargetedLeaks
	if phase.SendOK > 0 {
		phase.RecvPerMessage = float64(phase.DeliveredRecv) / float64(phase.SendOK)
	}
	phase.SendP50 = percentileDuration(sendLats, 0.50)
	phase.SendP95 = percentileDuration(sendLats, 0.95)
	phase.SendP99 = percentileDuration(sendLats, 0.99)
	phase.SendMax = sendMax
	phase.RecvP50 = snap.RecvP50
	phase.RecvP95 = snap.RecvP95
	phase.RecvP99 = snap.RecvP99
	phase.RecvMax = snap.RecvMax
	phase.Gates = evaluatePhaseGates(phase, cfg.Shape())
	return phase, firstErr
}

func (r *Runner) warmChannel(
	ctx context.Context,
	cfg Config,
	channelID string,
	phaseMode string,
	humanConns []*wsMemberConn,
	agentConns []*wsMemberConn,
) error {
	warmPrefix := fmt.Sprintf("warm-%s-", phaseMode)
	tracker := newPhaseTracker(ModeBroadcast, warmPrefix, cfg.Humans, cfg.Agents, cfg.WakeTargets, 1)
	setPoolObserver(humanConns, agentConns, tracker.observeRecv)
	defer setPoolObserver(humanConns, agentConns, nil)

	tracker.recordSent(0, time.Now())
	_, err := humanConns[0].Send(
		ctx,
		channelID,
		warmPrefix+"0",
		[]byte(`{"type":1,"content":"warmup"}`),
		nil,
		true,
		"tr-warm-"+phaseMode,
	)
	if err != nil {
		return fmt.Errorf("warmup send (%s): %w", phaseMode, err)
	}
	if !tracker.waitDone(ctx.Done(), cfg.DrainTimeout) {
		snap := tracker.snapshot()
		return fmt.Errorf("warmup drain (%s) incomplete: delivered %d/%d", phaseMode, snap.DeliveredRecv, snap.ExpectedRecv)
	}
	return nil
}

type memberSpec struct {
	UID  string `json:"uid"`
	Role string `json:"role"`
}

func (r *Runner) registerAllTokens(ctx context.Context, cfg Config, specs []memberSpec, runPrefix string) error {
	sem := make(chan struct{}, cfg.ConnectConcurrency)
	var (
		wg       sync.WaitGroup
		firstErr error
		errOnce  sync.Once
	)
	for i, spec := range specs {
		idx := i
		ms := spec
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			api := cfg.APIAddrs[idx%len(cfg.APIAddrs)]
			err := r.postJSON(ctx, api, "/user/token", map[string]any{
				"uid":          ms.UID,
				"token":        tokenForMember(runPrefix, idx),
				"device_flag":  1,
				"device_level": 1,
				"device_id":    deviceIDForMember(runPrefix, idx),
			}, nil)
			if err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("register token for member #%d: %w", idx, err) })
			}
		}()
	}
	wg.Wait()
	return firstErr
}

func (r *Runner) connectAllMembers(
	ctx context.Context,
	cfg Config,
	wsAddrs []string,
	humanUIDs []string,
	agentUIDs []string,
	runPrefix string,
) ([]*wsMemberConn, []*wsMemberConn, error) {
	humanConns := make([]*wsMemberConn, len(humanUIDs))
	agentConns := make([]*wsMemberConn, len(agentUIDs))

	sem := make(chan struct{}, cfg.ConnectConcurrency)
	var (
		wg       sync.WaitGroup
		firstErr error
		errOnce  sync.Once
	)

	dialOne := func(globalIdx int, role memberRole, memberIdx int, uid string) {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			wsURL := wsAddrs[globalIdx%len(wsAddrs)]
			mc, err := dialWSMemberConn(
				ctx,
				wsURL,
				uid,
				tokenForMember(runPrefix, globalIdx),
				deviceIDForMember(runPrefix, globalIdx),
				role,
				memberIdx,
				cfg.RequestTimeout,
			)
			if err != nil {
				errOnce.Do(func() { firstErr = err })
				return
			}
			if role == memberRoleHuman {
				humanConns[memberIdx] = mc
			} else {
				agentConns[memberIdx] = mc
			}
		}()
	}

	for i, uid := range humanUIDs {
		dialOne(i, memberRoleHuman, i, uid)
	}
	for i, uid := range agentUIDs {
		dialOne(len(humanUIDs)+i, memberRoleAgent, i, uid)
	}
	wg.Wait()

	if firstErr != nil {
		for _, c := range humanConns {
			if c != nil {
				c.Close()
			}
		}
		for _, c := range agentConns {
			if c != nil {
				c.Close()
			}
		}
		return nil, nil, firstErr
	}
	return humanConns, agentConns, nil
}

func (r *Runner) createAgentGroupChannel(ctx context.Context, cfg Config, channelID string, specs []memberSpec) error {
	api := cfg.APIAddrs[0]
	firstBatchEnd := min(len(specs), channelMemberBatchSize)
	err := r.postJSON(ctx, api, "/channel", map[string]any{
		"channel_id":   channelID,
		"channel_type": frame.ChannelTypeAgentGroup,
		"reset":        1,
		"agent_group_policy": map[string]any{
			"max_consecutive_agent_turns": 64,
			"max_hop_depth":               64,
		},
		"member_specs": specs[:firstBatchEnd],
	}, nil)
	if err != nil {
		return fmt.Errorf("create agent-group channel: %w", err)
	}
	for start := firstBatchEnd; start < len(specs); start += channelMemberBatchSize {
		end := min(start+channelMemberBatchSize, len(specs))
		err = r.postJSON(ctx, api, "/channel/subscriber_add", map[string]any{
			"channel_id":   channelID,
			"channel_type": frame.ChannelTypeAgentGroup,
			"member_specs": specs[start:end],
		}, nil)
		if err != nil {
			return fmt.Errorf("add agent-group members [%d:%d]: %w", start, end, err)
		}
	}
	return nil
}

func (r *Runner) resolveWSAddrs(ctx context.Context, cfg Config) ([]string, error) {
	if len(cfg.WSAddrs) > 0 {
		out := make([]string, 0, len(cfg.WSAddrs))
		for _, addr := range cfg.WSAddrs {
			out = append(out, normalizeWSAddr(addr, false))
		}
		return out, nil
	}
	seen := make(map[string]struct{}, len(cfg.APIAddrs))
	out := make([]string, 0, len(cfg.APIAddrs))
	for _, api := range cfg.APIAddrs {
		var route struct {
			WSAddr  string `json:"ws_addr"`
			WSSAddr string `json:"wss_addr"`
		}
		if err := r.getJSON(ctx, api, "/route", &route); err != nil {
			return nil, fmt.Errorf("discover ws route from %s: %w", api, err)
		}
		wsURL := ""
		if strings.TrimSpace(route.WSAddr) != "" {
			wsURL = normalizeWSAddr(route.WSAddr, false)
		} else if strings.TrimSpace(route.WSSAddr) != "" {
			wsURL = normalizeWSAddr(route.WSSAddr, true)
		}
		if wsURL == "" {
			return nil, fmt.Errorf("%s/route returned neither ws_addr nor wss_addr; pass --ws explicitly", api)
		}
		if _, ok := seen[wsURL]; !ok {
			seen[wsURL] = struct{}{}
			out = append(out, wsURL)
		}
	}
	return out, nil
}

func (r *Runner) readMetrics(ctx context.Context, cfg Config) (benchmetrics.PrometheusSnapshot, error) {
	urls := make([]string, 0, len(cfg.APIAddrs))
	if len(cfg.MetricsAddrs) > 0 {
		for _, u := range cfg.MetricsAddrs {
			trimmed := strings.TrimSpace(u)
			if !strings.HasSuffix(trimmed, "/metrics") && !strings.Contains(trimmed, "/metrics?") {
				trimmed = joinURL(trimmed, "/metrics")
			}
			urls = append(urls, trimmed)
		}
	} else {
		for _, api := range cfg.APIAddrs {
			urls = append(urls, joinURL(api, "/metrics"))
		}
	}

	var out benchmetrics.PrometheusSnapshot
	for _, targetURL := range urls {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return benchmetrics.PrometheusSnapshot{}, err
		}
		if cfg.APIToken != "" {
			req.Header.Set("Authorization", "Bearer "+cfg.APIToken)
		}
		resp, err := r.client.Do(req)
		if err != nil {
			return benchmetrics.PrometheusSnapshot{}, err
		}
		body, readErr := io.ReadAll(resp.Body)
		closeErr := resp.Body.Close()
		if readErr != nil {
			return benchmetrics.PrometheusSnapshot{}, readErr
		}
		if closeErr != nil {
			return benchmetrics.PrometheusSnapshot{}, closeErr
		}
		if resp.StatusCode/100 != 2 {
			return benchmetrics.PrometheusSnapshot{}, fmt.Errorf("GET %s returned %d: %s", targetURL, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		snap, err := benchmetrics.ParsePrometheusText(bytes.NewReader(body))
		if err != nil {
			return benchmetrics.PrometheusSnapshot{}, fmt.Errorf("parse metrics from %s: %w", targetURL, err)
		}
		out.Samples = append(out.Samples, snap.Samples...)
	}
	return out, nil
}

func (r *Runner) getJSON(ctx context.Context, api, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, joinURL(api, path), nil)
	if err != nil {
		return err
	}
	if r.cfg.APIToken != "" {
		req.Header.Set("Authorization", "Bearer "+r.cfg.APIToken)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("GET %s returned %d: %s", joinURL(api, path), resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out != nil && len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decode GET %s: %w", joinURL(api, path), err)
		}
	}
	return nil
}

func (r *Runner) postJSON(ctx context.Context, api, path string, reqBody any, out any) error {
	data, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinURL(api, path), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.cfg.APIToken != "" {
		req.Header.Set("Authorization", "Bearer "+r.cfg.APIToken)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("POST %s returned %d: %s", joinURL(api, path), resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var status struct {
		Status *int   `json:"status"`
		Msg    string `json:"msg"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(body, &status); err == nil && status.Status != nil && *status.Status != http.StatusOK {
		msg := strings.TrimSpace(status.Msg)
		if msg == "" {
			msg = strings.TrimSpace(status.Error)
		}
		if msg == "" {
			msg = http.StatusText(*status.Status)
		}
		return fmt.Errorf("POST %s returned status %d: %s", joinURL(api, path), *status.Status, msg)
	}
	if out != nil && len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decode POST %s: %w", joinURL(api, path), err)
		}
	}
	return nil
}

func setPoolObserver(humans, agents []*wsMemberConn, obs recvObserver) {
	for _, c := range humans {
		if c != nil {
			c.SetObserver(obs)
		}
	}
	for _, c := range agents {
		if c != nil {
			c.SetObserver(obs)
		}
	}
}

func runPoolKeepalive(ctx context.Context, stopCh <-chan struct{}, humans, agents []*wsMemberConn) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stopCh:
			return
		case <-ticker.C:
			for _, c := range humans {
				if c != nil {
					_ = c.Ping(ctx)
				}
			}
			for _, c := range agents {
				if c != nil {
					_ = c.Ping(ctx)
				}
			}
		}
	}
}

func buildBenchPayload(size int) []byte {
	content := strings.Repeat("a", max(size, 0))
	raw, _ := json.Marshal(map[string]any{
		"type":    1,
		"content": content,
	})
	return raw
}

func tokenForMember(runPrefix string, idx int) string {
	return fmt.Sprintf("tok-%s-%04d", runPrefix, idx)
}

func deviceIDForMember(runPrefix string, idx int) string {
	return fmt.Sprintf("dev-%s-%04d", runPrefix, idx)
}

func normalizeWSAddr(raw string, secure bool) string {
	addr := strings.TrimSpace(raw)
	if strings.HasPrefix(addr, "ws://") || strings.HasPrefix(addr, "wss://") {
		return addr
	}
	if secure {
		return "wss://" + addr
	}
	return "ws://" + addr
}

func joinURL(base, path string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "http://" + base
	}
	return base + path
}

func sanitizeID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "agent-group"
	}
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}
