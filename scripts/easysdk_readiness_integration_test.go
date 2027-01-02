//go:build integration

package scripts_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestEasySDKStableReadiness(t *testing.T) {
	for _, tc := range []struct {
		name, failures string
		polls          int
		success        bool
	}{
		{"ready", "", 3, true},
		{"flapping resets streak", "2 5", 8, true},
		{"unavailable is bounded", "all", 90, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			count := filepath.Join(dir, "count")
			log := filepath.Join(dir, "server.log")
			for name, body := range map[string]string{
				"curl": `#!/usr/bin/env bash
set -eu
[[ "$*" == "-fsS --max-time 1 http://127.0.0.1:5001/readyz" ]]
n=0
[[ ! -f "$POLL_COUNT" ]] || n=$(cat "$POLL_COUNT")
n=$((n + 1))
echo "$n" > "$POLL_COUNT"
[[ "$FAIL_POLLS" != all ]] || exit 22
for failure in $FAIL_POLLS; do
 [[ "$failure" != "$n" ]] || exit 22
done
`,
				"sleep":      "#!/bin/sh\nexit 0\n",
				"server.log": "fixture diagnostic retained\n",
			} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", filepath.Join(repoRoot(t), "test/easysdk-release/wait-ready.sh"), strconv.Itoa(os.Getpid()), log)
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "POLL_COUNT="+count, "FAIL_POLLS="+tc.failures)
			output, err := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			if (err == nil) != tc.success {
				t.Fatalf("success=%v: %v\n%s", tc.success, err, output)
			}
			actual, err := os.ReadFile(count)
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(string(actual)) != strconv.Itoa(tc.polls) {
				t.Fatalf("polls=%s, want %d", actual, tc.polls)
			}
			if !tc.success && (!strings.Contains(string(output), "within 90 polls") || !strings.Contains(string(output), "fixture diagnostic retained")) {
				t.Fatalf("missing failure evidence: %s", output)
			}
		})
	}
}

func TestEasySDKReadinessDetectsExitedServer(t *testing.T) {
	// repoRoot admits this integration test to the parallel scheduler. Start
	// process deadlines only after that potentially long scheduling wait.
	root := repoRoot(t)
	child := exec.Command("sh", "-c", "exit 0")
	if err := child.Run(); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "server.log")
	if err := os.WriteFile(log, []byte("early exit diagnostic\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "bash", filepath.Join(root, "test/easysdk-release/wait-ready.sh"), strconv.Itoa(child.Process.Pid), log).CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("readiness exit check: %v, process error=%v\n%s", ctx.Err(), err, output)
	}
	if err == nil || !strings.Contains(string(output), "exited before stable readiness") || !strings.Contains(string(output), "early exit diagnostic") {
		t.Fatalf("unexpected result: %v\n%s", err, output)
	}
}

func TestEasySDKAndroidDependencyResolutionRetriesTransient429(t *testing.T) {
	root := repoRoot(t)
	scriptPath := filepath.Join(root, "test/easysdk-release/android/resolve-release-dependencies.sh")

	for _, tc := range []struct {
		name         string
		gradleScript string
		wantAttempts int
		wantSuccess  bool
		wantStderr   string
	}{
		{
			name: "recovers after transient 429",
			gradleScript: `#!/usr/bin/env bash
set -eu
n=0
[[ ! -f "$ATTEMPT_FILE" ]] || n=$(cat "$ATTEMPT_FILE")
n=$((n + 1))
echo "$n" > "$ATTEMPT_FILE"
if [[ "$n" -lt 3 ]]; then
  echo "Could not GET 'https://repo.maven.apache.org/maven2/org/ow2/asm/asm/9.2/asm-9.2.pom'. Received status code 429 from server: Too Many Requests" >&2
  exit 1
fi
echo "+--- com.githubim:easysdk-android:1.0.5"
`,
			wantAttempts: 3,
			wantSuccess:  true,
		},
		{
			name: "fails fast on non-transient resolution error",
			gradleScript: `#!/usr/bin/env bash
set -eu
n=0
[[ ! -f "$ATTEMPT_FILE" ]] || n=$(cat "$ATTEMPT_FILE")
n=$((n + 1))
echo "$n" > "$ATTEMPT_FILE"
echo "Could not find com.githubim:easysdk-android:9.9.9." >&2
exit 1
`,
			wantAttempts: 1,
			wantSuccess:  false,
			wantStderr:   "Could not find com.githubim:easysdk-android:9.9.9",
		},
		{
			name: "rejects missing released coordinate",
			gradleScript: `#!/usr/bin/env bash
set -eu
echo "1" > "$ATTEMPT_FILE"
echo "+--- project :"
`,
			wantAttempts: 1,
			wantSuccess:  false,
		},
		{
			name: "surfaces exhausted 429 retries",
			gradleScript: `#!/usr/bin/env bash
set -eu
n=0
[[ ! -f "$ATTEMPT_FILE" ]] || n=$(cat "$ATTEMPT_FILE")
n=$((n + 1))
echo "$n" > "$ATTEMPT_FILE"
echo "Received status code 429 from server: Too Many Requests" >&2
exit 1
`,
			wantAttempts: 3,
			wantSuccess:  false,
			wantStderr:   "429",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			sdkDir := filepath.Join(dir, "release-sdk")
			if err := os.MkdirAll(sdkDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sdkDir, "gradlew"), []byte(tc.gradleScript), 0o700); err != nil {
				t.Fatal(err)
			}
			attemptFile := filepath.Join(dir, "attempts")
			outFile := filepath.Join(dir, "android-dependencies.txt")

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", scriptPath, sdkDir, outFile)
			cmd.Env = append(
				os.Environ(),
				"ATTEMPT_FILE="+attemptFile,
				"EASYSDK_GRADLE_RETRY_DELAY_SECONDS=0",
			)
			output, err := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			if (err == nil) != tc.wantSuccess {
				t.Fatalf("success=%v, want %v: %v\n%s", err == nil, tc.wantSuccess, err, output)
			}
			rawAttempts, err := os.ReadFile(attemptFile)
			if err != nil {
				t.Fatalf("read attempts: %v\n%s", err, output)
			}
			if strings.TrimSpace(string(rawAttempts)) != strconv.Itoa(tc.wantAttempts) {
				t.Fatalf("attempts=%s, want %d\n%s", strings.TrimSpace(string(rawAttempts)), tc.wantAttempts, output)
			}
			if tc.wantStderr != "" && !strings.Contains(string(output), tc.wantStderr) {
				t.Fatalf("output missing %q:\n%s", tc.wantStderr, output)
			}
		})
	}
}
