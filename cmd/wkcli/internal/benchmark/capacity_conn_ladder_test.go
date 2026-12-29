package benchmark

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/bench/connladder"
)

type fakeConnLadderRunner struct {
	result connladder.Result
	err    error
}

func (f fakeConnLadderRunner) Run(context.Context) (connladder.Result, error) {
	return f.result, f.err
}

func TestCapacityConnLadderCLIFlagValidationFailures(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "missing api",
			args:    []string{"capacity", "conn-ladder", "--gateway", "127.0.0.1:5100"},
			wantErr: "--api is required",
		},
		{
			name:    "missing gateway",
			args:    []string{"capacity", "conn-ladder", "--api", "http://127.0.0.1:5001"},
			wantErr: "--gateway is required",
		},
		{
			name:    "invalid protocol",
			args:    []string{"capacity", "conn-ladder", "--api", "http://127.0.0.1:5001", "--gateway", "127.0.0.1:5100", "--protocol", "udp"},
			wantErr: "protocol",
		},
		{
			name:    "zero count",
			args:    []string{"capacity", "conn-ladder", "--api", "http://127.0.0.1:5001", "--gateway", "127.0.0.1:5100", "--count", "0"},
			wantErr: "count",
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

func TestCapacityConnLadderCommandPersistsResultAndMapsTerminalStatus(t *testing.T) {
	orig := newConnLadderRunner
	t.Cleanup(func() { newConnLadderRunner = orig })

	for _, tc := range []struct {
		name     string
		status   string
		runErr   error
		wantCode int
		wantText string
	}{
		{name: "passed", status: connladder.StatusPassed, wantCode: 0},
		{name: "failed_gate", status: connladder.StatusFailed, wantCode: exitWorker},
		{name: "runner_error", status: connladder.StatusFailed, runErr: errors.New("dial refused"), wantCode: exitWorker, wantText: "conn-ladder run failed: dial refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reportDir := t.TempDir()
			newConnLadderRunner = func(cfg connladder.Config) connLadderRunner {
				return fakeConnLadderRunner{
					result: connladder.Result{
						Status:    tc.status,
						RunID:     cfg.RunID,
						Protocol:  cfg.Protocol,
						ReportDir: reportDir,
					},
					err: tc.runErr,
				}
			}
			cfg := connladder.DefaultConfig()
			cfg.APIAddrs = []string{"http://127.0.0.1:5001"}
			cfg.GatewayAddrs = []string{"127.0.0.1:5100"}
			cfg.RunID = "cl-contract"
			cfg.ReportDir = reportDir
			var stderr bytes.Buffer

			if code := runCapacityConnLadderConfig(cfg, &stderr); code != tc.wantCode {
				t.Fatalf("conn-ladder exit = %d, want %d, stderr=%q", code, tc.wantCode, stderr.String())
			}
			assertFileContains(t, filepath.Join(reportDir, "conn_ladder_report.json"), `"run_id": "cl-contract"`)
			assertFileContains(t, filepath.Join(reportDir, "summary.md"), "# wkcli bench capacity conn-ladder")
			if tc.wantText != "" && !strings.Contains(stderr.String(), tc.wantText) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.wantText)
			}
		})
	}
}

func TestCapacityConnLadderCommandReturnsInternalWhenReportDirUnwritable(t *testing.T) {
	orig := newConnLadderRunner
	t.Cleanup(func() { newConnLadderRunner = orig })

	occupied := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(occupied, []byte("file"), 0o600); err != nil {
		t.Fatalf("write occupied file: %v", err)
	}
	newConnLadderRunner = func(cfg connladder.Config) connLadderRunner {
		return fakeConnLadderRunner{
			result: connladder.Result{
				Status:    connladder.StatusPassed,
				RunID:     cfg.RunID,
				Protocol:  cfg.Protocol,
				ReportDir: occupied,
			},
		}
	}
	cfg := connladder.DefaultConfig()
	cfg.APIAddrs = []string{"http://127.0.0.1:5001"}
	cfg.GatewayAddrs = []string{"127.0.0.1:5100"}
	cfg.ReportDir = occupied
	var stderr bytes.Buffer
	if code := runCapacityConnLadderConfig(cfg, &stderr); code != exitInternal {
		t.Fatalf("conn-ladder exit = %d, want %d, stderr=%q", code, exitInternal, stderr.String())
	}
}
