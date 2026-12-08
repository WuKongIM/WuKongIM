package scripts_test

import (
	"path/filepath"
	"strings"
	"testing"
)

// Failure inventory:
//  1. Any benchmark or smoke wrapper that installs `trap cleanup EXIT` without
//     guarding both BASH_SUBSHELL and BASHPID lets a forked subshell tear down
//     live cluster, worker, or sampler resources mid-run.
//  2. Guarding BASHPID unconditionally without checking `-n "${BASHPID:-}"`
//     disables top-level cleanup on macOS Bash 3.2 where BASHPID is unset.
//  3. Any forked background subshell (`( ... ) &` / `( ... ) >... &`) or
//     background loop function that omits `trap - EXIT` leaves the inherited
//     EXIT trap armed inside the child shell.
func TestBenchAndSmokeScriptsGuardExitCleanupAndSubshells(t *testing.T) {
	root := repoRoot(t)

	scripts := []struct {
		path                string
		backgroundSubshells int
		backgroundLoopFuncs []string
	}{
		{
			path:                "scripts/bench-wukongim-single-node-1000ch.sh",
			backgroundSubshells: 1,
			backgroundLoopFuncs: []string{
				"lifecycle_sampler_process",
				"threshold_profile_watcher_loop",
				"runtime_pool_sampler_loop",
				"terminal_cut_observer_loop",
			},
		},
		{
			path:                "scripts/bench-wukongim-three-nodes-1000ch.sh",
			backgroundSubshells: 2,
			backgroundLoopFuncs: []string{
				"runtime_pool_sampler_loop",
				"run_pprof_sampler_loop",
			},
		},
		{
			path:                "scripts/bench-wukongim-three-nodes-10kch.sh",
			backgroundSubshells: 1,
		},
		{
			path:                "scripts/bench-wukongim-three-nodes-message-event.sh",
			backgroundSubshells: 2,
		},
		{
			path:                "scripts/bench-wukongim-three-nodes-presence.sh",
			backgroundSubshells: 1,
		},
		{
			path:                "scripts/bench-wukongim-delivery.sh",
			backgroundSubshells: 0,
		},
		{
			path:                "scripts/smoke-wkcli-sim-wukongim-three-nodes.sh",
			backgroundSubshells: 6,
		},
		{
			path:                "scripts/smoke-wkcli-sim-wukongim.sh",
			backgroundSubshells: 1,
		},
	}

	for _, tc := range scripts {
		t.Run(filepath.Base(tc.path), func(t *testing.T) {
			content := readFile(t, filepath.Join(root, filepath.FromSlash(tc.path)))
			if !strings.Contains(content, "trap cleanup EXIT") {
				t.Fatalf("%s missing trap cleanup EXIT", tc.path)
			}
			cleanupFn := extractTopLevelBashFunction(t, content, "cleanup")
			for _, want := range []string{
				`BASH_SUBSHELL:-0`,
				`-n "${BASHPID:-}"`,
				`"$BASHPID" != "$$"`,
			} {
				if !strings.Contains(cleanupFn, want) {
					t.Errorf("%s cleanup() missing subshell guard %q:\n%s", tc.path, want, cleanupFn)
				}
			}

			lines := strings.Split(content, "\n")
			foundBackgroundSubshells := 0
			for i := 0; i < len(lines); i++ {
				if strings.TrimSpace(lines[i]) != "(" {
					continue
				}
				closeIdx := -1
				depth := 1
				for j := i + 1; j < len(lines); j++ {
					trimmed := strings.TrimSpace(lines[j])
					if trimmed == "(" {
						depth++
					} else if strings.HasPrefix(trimmed, ")") {
						depth--
						if depth == 0 {
							closeIdx = j
							break
						}
					}
				}
				if closeIdx < 0 {
					continue
				}
				closeLine := strings.TrimSpace(lines[closeIdx])
				if !strings.HasSuffix(closeLine, "&") {
					continue
				}
				foundBackgroundSubshells++
				if i+1 >= closeIdx || strings.TrimSpace(lines[i+1]) != "trap - EXIT" {
					t.Errorf("%s:%d background subshell must clear inherited EXIT trap on first line (got %q)", tc.path, i+1, strings.TrimSpace(lines[i+1]))
				}
			}
			if foundBackgroundSubshells != tc.backgroundSubshells {
				t.Errorf("%s background subshell count = %d, want %d", tc.path, foundBackgroundSubshells, tc.backgroundSubshells)
			}

			for _, fnName := range tc.backgroundLoopFuncs {
				fnBody := extractTopLevelBashFunction(t, content, fnName)
				fnLines := strings.Split(fnBody, "\n")
				if len(fnLines) < 2 || strings.TrimSpace(fnLines[1]) != "trap - EXIT" {
					t.Errorf("%s %s() must clear inherited EXIT trap on first line:\n%s", tc.path, fnName, fnBody)
				}
			}
		})
	}
}

func extractTopLevelBashFunction(t *testing.T, script, name string) string {
	t.Helper()
	header := name + "() {"
	start := strings.Index(script, "\n"+header)
	if start >= 0 {
		start++
	} else if strings.HasPrefix(script, header) {
		start = 0
	} else {
		t.Fatalf("bash function %s() not found", name)
	}
	end := strings.Index(script[start:], "\n}\n")
	if end < 0 {
		if strings.HasSuffix(script[start:], "\n}") {
			return script[start:]
		}
		t.Fatalf("closing brace for bash function %s() not found", name)
	}
	return script[start : start+end+2]
}
