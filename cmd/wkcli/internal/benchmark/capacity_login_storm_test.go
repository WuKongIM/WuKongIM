package benchmark

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/bench/loginstorm"
)

type fakeLoginStormRunner struct {
	result loginstorm.Result
	err    error
}

func (f fakeLoginStormRunner) Run(context.Context) (loginstorm.Result, error) {
	return f.result, f.err
}

func TestCapacityLoginStormCLIFlagValidationFailures(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "missing api",
			args:    []string{"capacity", "login-storm"},
			wantErr: "--api is required",
		},
		{
			name:    "hidden exceeds conversations",
			args:    []string{"capacity", "login-storm", "--api", "http://127.0.0.1:5001", "--conversations", "10", "--hidden-conversations", "10"},
			wantErr: "hidden-conversations",
		},
		{
			name:    "zero duration",
			args:    []string{"capacity", "login-storm", "--api", "http://127.0.0.1:5001", "--duration", "0s"},
			wantErr: "duration",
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

func TestCapacityLoginStormCommandPersistsResultAndMapsTerminalStatus(t *testing.T) {
	orig := newLoginStormRunner
	t.Cleanup(func() { newLoginStormRunner = orig })

	for _, tc := range []struct {
		name     string
		status   string
		runErr   error
		wantCode int
		wantText string
	}{
		{name: "passed", status: loginstorm.StatusPassed, wantCode: 0},
		{name: "failed_gate", status: loginstorm.StatusFailed, wantCode: exitWorker},
		{name: "runner_error", status: loginstorm.StatusFailed, runErr: errors.New("connect refused"), wantCode: exitWorker, wantText: "login-storm run failed: connect refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reportDir := t.TempDir()
			newLoginStormRunner = func(cfg loginstorm.Config) loginStormRunner {
				return fakeLoginStormRunner{
					result: loginstorm.Result{
						Status:    tc.status,
						RunID:     cfg.RunID,
						ReportDir: reportDir,
					},
					err: tc.runErr,
				}
			}
			cfg := loginstorm.DefaultConfig()
			cfg.APIAddrs = []string{"http://127.0.0.1:5001"}
			cfg.RunID = "ls-contract"
			cfg.ReportDir = reportDir
			var stderr bytes.Buffer

			if code := runCapacityLoginStormConfig(cfg, &stderr); code != tc.wantCode {
				t.Fatalf("login-storm exit = %d, want %d, stderr=%q", code, tc.wantCode, stderr.String())
			}
			assertFileContains(t, filepath.Join(reportDir, "login_storm_report.json"), `"run_id": "ls-contract"`)
			assertFileContains(t, filepath.Join(reportDir, "summary.md"), "# wkcli bench capacity login-storm")
			if tc.wantText != "" && !strings.Contains(stderr.String(), tc.wantText) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.wantText)
			}
		})
	}
}

func TestCapacityLoginStormCommandReturnsInternalWhenReportDirUnwritable(t *testing.T) {
	orig := newLoginStormRunner
	t.Cleanup(func() { newLoginStormRunner = orig })

	occupied := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(occupied, []byte("file"), 0o600); err != nil {
		t.Fatalf("write occupied file: %v", err)
	}
	newLoginStormRunner = func(cfg loginstorm.Config) loginStormRunner {
		return fakeLoginStormRunner{
			result: loginstorm.Result{
				Status:    loginstorm.StatusPassed,
				RunID:     cfg.RunID,
				ReportDir: occupied,
			},
		}
	}
	cfg := loginstorm.DefaultConfig()
	cfg.APIAddrs = []string{"http://127.0.0.1:5001"}
	cfg.ReportDir = occupied
	var stderr bytes.Buffer
	if code := runCapacityLoginStormConfig(cfg, &stderr); code != exitInternal {
		t.Fatalf("login-storm exit = %d, want %d, stderr=%q", code, exitInternal, stderr.String())
	}
}
