package benchmark

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/bench/agentgroup"
)

type fakeAgentGroupRunner struct {
	result agentgroup.Result
	err    error
}

func (f fakeAgentGroupRunner) Run(context.Context) (agentgroup.Result, error) {
	return f.result, f.err
}

func TestCapacityAgentGroupCLIFlagValidationFailures(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "missing api",
			args:    []string{"capacity", "agent-group"},
			wantErr: "--api is required",
		},
		{
			name:    "invalid mode",
			args:    []string{"capacity", "agent-group", "--api", "http://127.0.0.1:5001", "--mode", "nope"},
			wantErr: "mode must be",
		},
		{
			name:    "members exceed 1024",
			args:    []string{"capacity", "agent-group", "--api", "http://127.0.0.1:5001", "--humans", "100", "--agents", "925"},
			wantErr: "exceeds AgentGroup limit 1024",
		},
		{
			name:    "wake targets exceed agents",
			args:    []string{"capacity", "agent-group", "--api", "http://127.0.0.1:5001", "--agents", "4", "--wake-targets", "5"},
			wantErr: "wake-targets must be between 1 and agents",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			if code := runWithStderr(tc.args, &stderr); code != exitConfig {
				t.Fatalf("exit code = %d, want %d, stderr=%q", code, exitConfig, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantErr) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.wantErr)
			}
		})
	}
}

func TestCapacityAgentGroupCommandPersistsResultAndMapsTerminalStatus(t *testing.T) {
	orig := newAgentGroupRunner
	t.Cleanup(func() { newAgentGroupRunner = orig })

	for _, tc := range []struct {
		name     string
		status   string
		runErr   error
		wantCode int
		wantText string
	}{
		{name: "passed", status: agentgroup.StatusPassed, wantCode: 0},
		{name: "failed_gate", status: agentgroup.StatusFailed, wantCode: exitWorker},
		{name: "runner_error", status: agentgroup.StatusFailed, runErr: errors.New("ws connect failed"), wantCode: exitWorker, wantText: "agent-group run failed: ws connect failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reportDir := t.TempDir()
			newAgentGroupRunner = func(cfg agentgroup.Config) agentGroupRunner {
				return fakeAgentGroupRunner{
					result: agentgroup.Result{
						Status:    tc.status,
						RunID:     cfg.RunID,
						Mode:      cfg.Mode,
						Shape:     cfg.Shape(),
						ReportDir: reportDir,
					},
					err: tc.runErr,
				}
			}
			cfg := agentgroup.DefaultConfig()
			cfg.APIAddrs = []string{"http://127.0.0.1:5001"}
			cfg.RunID = "ag-contract"
			cfg.ReportDir = reportDir
			var stderr bytes.Buffer

			if code := runCapacityAgentGroupConfig(cfg, &stderr); code != tc.wantCode {
				t.Fatalf("agent-group exit = %d, want %d, stderr=%q", code, tc.wantCode, stderr.String())
			}
			assertFileContains(t, filepath.Join(reportDir, "agent_group_report.json"), `"run_id": "ag-contract"`)
			assertFileContains(t, filepath.Join(reportDir, "summary.md"), "# wkcli bench capacity agent-group")
			if tc.wantText != "" && !strings.Contains(stderr.String(), tc.wantText) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.wantText)
			}
		})
	}
}

func TestCapacityAgentGroupCommandReturnsInternalWhenReportDirUnwritable(t *testing.T) {
	orig := newAgentGroupRunner
	t.Cleanup(func() { newAgentGroupRunner = orig })

	occupied := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(occupied, []byte("file"), 0o600); err != nil {
		t.Fatalf("write occupied file: %v", err)
	}
	newAgentGroupRunner = func(cfg agentgroup.Config) agentGroupRunner {
		return fakeAgentGroupRunner{
			result: agentgroup.Result{
				Status:    agentgroup.StatusPassed,
				RunID:     cfg.RunID,
				Mode:      cfg.Mode,
				ReportDir: occupied,
			},
		}
	}
	cfg := agentgroup.DefaultConfig()
	cfg.APIAddrs = []string{"http://127.0.0.1:5001"}
	cfg.ReportDir = occupied

	var stderr bytes.Buffer
	if code := runCapacityAgentGroupConfig(cfg, &stderr); code != exitInternal {
		t.Fatalf("exit = %d, want %d, stderr=%q", code, exitInternal, stderr.String())
	}
	if !strings.Contains(stderr.String(), "agent-group report write failed") {
		t.Fatalf("stderr = %q, want report write failure", stderr.String())
	}
}
