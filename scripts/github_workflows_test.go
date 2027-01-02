package scripts_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

var workflowCatalog = map[string]string{
	"ci.yml":                                "CI",
	"perf.yml":                              "Performance",
	"compat.yml":                            "Compatibility",
	"conversation-qps-diagnose.yml":         "Agent Tool - Diagnose Conversation QPS",
	"easy-sdk-web-docs-sync.yml":            "Safety Automation - Propose Web EasySDK Documentation Upgrade",
	"binary-release-publish.yml":            "Release",
	"chat-lifecycle-rehearsal.yml":          "Agent Tool - Start Chat Lifecycle Rehearsal",
	"chat-lifecycle-rehearsal-finalize.yml": "Safety Automation - Finalize Chat Lifecycle Rehearsals",
	"chat-lifecycle-formal.yml":             "Safety Automation - Start Fresh Formal Chat Lifecycle",
	"chat-lifecycle-formal-finalize.yml":    "Safety Automation - Finalize Formal Chat Lifecycle Runs",
	"chat-lifecycle-stop.yml":               "Agent Tool - Stop Chat Lifecycle Request",
	"cloud-deployment-activate.yml":         "Agent Tool - Activate Cloud Deployment",
	"cloud-deployment-bundle.yml":           "Agent Tool - Build Cloud Deployment Bundle",
	"cloud-lease-analyze.yml":               "Agent Tool - Analyze Chat Lifecycle Cloud Lease",
	"cloud-lease-observe.yml":               "Agent Tool - Inspect Cloud Lease",
	"cloud-lease-oidc-setup.yml":            "Agent Tool - Configure Cloud Lease OIDC Roles",
	"cloud-lease-provision.yml":             "Agent Tool - Provision Cloud Lease",
	"cloud-lease-release.yml":               "Safety Automation - Release Cloud Leases",
	"docs-cdn-certificate.yml":              "Safety Automation - Renew Documentation CDN Certificate",
	"docs-pages.yml":                        "Safety Automation - Publish Documentation to GitHub Pages",
}

func TestConversationQPSDiagnosticWorkflowIsReadOnlyAndBindsProduct(t *testing.T) {
	raw := readWorkflow(t, "conversation-qps-diagnose.yml")
	var w struct {
		On          map[string]any    `yaml:"on"`
		Permissions map[string]string `yaml:"permissions"`
		Jobs        map[string]struct {
			RunsOn      string `yaml:"runs-on"`
			Timeout     int    `yaml:"timeout-minutes"`
			Environment any    `yaml:"environment"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &w))
	require.Len(t, w.On, 1)
	require.Contains(t, w.On, "workflow_dispatch")
	require.Equal(t, map[string]string{"contents": "read"}, w.Permissions)
	require.Len(t, w.Jobs, 1)
	require.Equal(t, "ubuntu-24.04", w.Jobs["diagnose"].RunsOn)
	require.Equal(t, 40, w.Jobs["diagnose"].Timeout)
	require.Nil(t, w.Jobs["diagnose"].Environment)
	s := string(raw)
	require.NotContains(t, s, "secrets.")
	require.NotContains(t, s, "continue-on-error:")
	for _, guard := range []string{
		`[[ "$(git rev-parse HEAD)" == "$PRODUCT_SHA" ]]`,
		`git merge-base --is-ancestor "$PRODUCT_SHA" origin/main`,
		`[[ "$(uname -m)" == x86_64 && "$(nproc)" == 4 ]]`,
		`== "$EXPECTED_BINARY_SHA256" ]]`,
		`go build -tags=e2e`,
		`TestConversationQPSMixedAttribution`,
		`if: always()`,
		`retention-days: 90`,
		`if: ${{ inputs.run_release_matrix }}`,
		`validate-conversation-qps-report.jq`,
	} {
		require.Contains(t, s, guard)
	}
	require.Less(t, strings.Index(s, "go build -tags=e2e"), strings.Index(s, "path: diagnostic-harness"))
	for _, guard := range []string{
		`if: ${{ inputs.comparison_sha != '' }}`,
		`[[ "$(git rev-parse HEAD)" == "$COMPARISON_SHA" ]]`,
		`git merge-base --is-ancestor "$COMPARISON_SHA" origin/main`,
		`WK_E2E_PRODUCT_SHA: ${{ inputs.comparison_sha }}`,
		`WK_E2E_BINARY: ${{ runner.temp }}/conversation-mixed/comparison/wukongim-e2e`,
		`WK_E2E_CONVERSATION_MIXED_REPORT: ${{ runner.temp }}/conversation-mixed/comparison/report.json`,
	} {
		require.Contains(t, s, guard)
	}
	require.Less(t, strings.Index(s, "Collect comparison windows"), strings.Index(s, "Collect three fixed windows"))
	require.Equal(t, 2, strings.Count(s, "-run '^TestConversationQPSMixedAttribution$' -count=1 -timeout=12m -p=1"))

}

func TestCloudLeaseProvisionRejectsGitHubOwnedRepairPlans(t *testing.T) {
	body, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "cloud-lease-provision.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, want := range []string{
		`plan_stage="$(jq -er '.tags.stage // ""' "$RUNNER_TEMP/plan.json")"`,
		`[[ "$plan_stage" != repair ]]`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("generic Provision workflow still permits GitHub-owned repair acquisition; missing %q", want)
		}
	}
}

var externalActionPattern = regexp.MustCompile(
	`(?m)^\s*uses:\s*([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)@([^\s#]+)`,
)
var fullCommitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

func TestGitHubWorkflowCatalogIsComplete(t *testing.T) {
	root := repoRoot(t)
	catalogBody := readFile(
		t,
		filepath.Join(root, ".github", "workflows", "README.md"),
	)
	paths, err := filepath.Glob(
		filepath.Join(root, ".github", "workflows", "*.yml"),
	)
	require.NoError(t, err)
	require.Len(t, paths, len(workflowCatalog))
	for _, path := range paths {
		name := filepath.Base(path)
		want, ok := workflowCatalog[name]
		require.True(t, ok, "uncataloged workflow %s", name)
		raw := readFile(t, path)
		require.True(t, strings.HasPrefix(raw, "name: "+want+"\n"), name)
		require.Contains(t, catalogBody, "`"+name+"`")
		require.Contains(t, catalogBody, "`"+want+"`")
	}
}

func TestGitHubWorkflowExternalActionsUseFullCommitPins(t *testing.T) {
	root := repoRoot(t)
	paths, err := filepath.Glob(
		filepath.Join(root, ".github", "workflows", "*.yml"),
	)
	require.NoError(t, err)
	for _, path := range paths {
		raw := readFile(t, path)
		for _, match := range externalActionPattern.FindAllStringSubmatch(
			raw,
			-1,
		) {
			require.Truef(
				t,
				fullCommitPattern.MatchString(match[2]),
				"%s action %s must use a full commit pin, got %q",
				filepath.Base(path),
				match[1],
				match[2],
			)
		}
	}
}

func TestDocsPagesWorkflowPublishesOnlyVerifiedStaticExport(t *testing.T) {
	raw := readFile(
		t,
		filepath.Join(repoRoot(t), ".github", "workflows", "docs-pages.yml"),
	)
	for _, want := range []string{
		"bun install --frozen-lockfile",
		"bun run verify",
		"DOCS_SITE_URL: https://docs.githubim.com",
		"test ! -e docs-site/out/CNAME",
		"test -f docs-site/out/.nojekyll",
		"path: docs-site/out",
		"include-hidden-files: true",
		"name: github-pages",
		"pages: write",
		"id-token: write",
	} {
		require.Contains(t, raw, want)
	}
	require.NotContains(t, raw, "pull_request_target:")
	require.NotContains(t, raw, "secrets.")
	require.NotContains(t, raw, "enablement:")
}

func TestEasySDKAndroidEmulatorScriptHasIndependentCommands(t *testing.T) {
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string `yaml:"uses"`
				With struct {
					Script string `yaml:"script"`
				} `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(
		t,
		yaml.Unmarshal(readWorkflow(t, "compat.yml"), &workflow),
	)

	found := false
	for _, step := range workflow.Jobs["android-release"].Steps {
		if !strings.HasPrefix(step.Uses, "reactivecircus/android-emulator-runner@") {
			continue
		}
		found = true
		for lineNumber, line := range strings.Split(step.With.Script, "\n") {
			require.Falsef(
				t,
				strings.HasSuffix(strings.TrimSpace(line), `\`),
				"android-emulator-runner executes script line %d independently; move multiline commands into a helper script",
				lineNumber+1,
			)
		}
	}
	require.True(t, found, "EasySDK Android emulator step not found")
}

func TestEasySDKFlutterReleaseSmokeIsBounded(t *testing.T) {
	root := repoRoot(t)
	workflow := string(readWorkflow(t, "compat.yml"))
	helperPath := filepath.Join(
		root,
		"test",
		"easysdk-release",
		"flutter",
		"run-release-smoke.sh",
	)

	require.Contains(
		t,
		workflow,
		`"${GITHUB_WORKSPACE}/test/easysdk-release/flutter/run-release-smoke.sh"`,
		"the Flutter release smoke must use its bounded runner",
	)
	require.NotContains(
		t,
		workflow,
		"flutter test integration_test/release_smoke_test.dart",
		"the workflow must not use the flaky iOS integration-test launcher",
	)
	require.Contains(
		t,
		workflow,
		"test/easysdk-release/flutter/release_smoke_app.dart",
		"the released example must build the receipt-writing smoke app",
	)

	helper := readFile(t, helperPath)
	require.Contains(
		t,
		helper,
		`FLUTTER_RELEASE_SMOKE_BUILD_TIMEOUT_SECONDS:-480`,
		"the Flutter example build must have an independent deadline",
	)
	require.Contains(t, helper, "FLUTTER_RELEASE_SMOKE_TIMEOUT")
	require.Contains(t, helper, "flutter build ios --simulator")
	require.Contains(t, helper, "xcrun simctl install")
	require.Contains(t, helper, "xcrun simctl launch")
	require.Contains(t, helper, "release-smoke-config.json")
	require.Contains(t, helper, "release-smoke.json")
	require.NotContains(
		t,
		helper,
		"SIMCTL_CHILD_",
		"Flutter does not reliably expose simctl child variables through Platform.environment",
	)
	require.NotContains(t, helper, "flutter test")
	require.NotContains(
		t,
		helper,
		"FLUTTER_RELEASE_SMOKE_RETRY",
		"a retry must use a fresh runner instead of reusing degraded runtime state",
	)

	appBody := readFile(
		t,
		filepath.Join(filepath.Dir(helperPath), "release_smoke_app.dart"),
	)
	require.Contains(
		t,
		appBody,
		"await sdk.connect().timeout(",
		"the SDK connection must have its own Dart-level deadline",
	)
	require.Contains(t, appBody, "Directory.systemTemp")
	require.Contains(t, appBody, "release-smoke-config.json")
	require.Contains(t, appBody, "await configFile.delete()")
	require.NotContains(t, appBody, "Platform.environment")
	require.Contains(t, appBody, "FLUTTER_RELEASE_SMOKE_PASS")
	preparer := readFile(
		t,
		filepath.Join(filepath.Dir(helperPath), "prepare-release-example.mjs"),
	)
	require.NotContains(
		t,
		preparer,
		"integration_test",
		"the receipt app must not retain the flaky integration-test dependency",
	)
}

func TestEasySDKCompatibilityAntiFlakeContracts(t *testing.T) {
	root := repoRoot(t)
	rawCompat := readWorkflow(t, "compat.yml")

	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string            `yaml:"name"`
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
				Run  string            `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(rawCompat, &workflow))

	androidSteps := workflow.Jobs["android-release"].Steps
	checkoutSDKIndex := -1
	setupJavaIndex := -1
	var setupJavaUses string
	var setupJavaWith map[string]string
	for idx, step := range androidSteps {
		if step.With["repository"] == "WuKongIM/WuKongEasySDK-Android" && step.With["path"] == "release-sdk" {
			checkoutSDKIndex = idx
		}
		if strings.HasPrefix(step.Uses, "actions/setup-java@") {
			setupJavaIndex = idx
			setupJavaUses = step.Uses
			setupJavaWith = step.With
		}
	}
	require.NotEqual(t, -1, checkoutSDKIndex, "Android SDK checkout step not found")
	require.NotEqual(t, -1, setupJavaIndex, "setup-java step not found")
	require.Less(
		t,
		checkoutSDKIndex,
		setupJavaIndex,
		"Android release SDK must be checked out before setup-java computes Gradle cache keys",
	)
	require.NotContains(
		t,
		setupJavaUses,
		"cf277c60eb25467037889841efdb72551f06f6c3",
		"setup-java v4 is deprecated on Node 20 and must be upgraded to v5",
	)
	require.Equal(t, "gradle", setupJavaWith["cache"])
	for _, pattern := range []string{
		"release-sdk/**/*.gradle*",
		"release-sdk/**/gradle-wrapper.properties",
		"test/easysdk-release/android/prepare-release-example.mjs",
	} {
		require.Contains(t, setupJavaWith["cache-dependency-path"], pattern)
	}
	require.Contains(
		t,
		string(rawCompat),
		"test/easysdk-release/android/resolve-release-dependencies.sh",
	)

	for _, rel := range []string{
		"test/easysdk-release/android/resolve-release-dependencies.sh",
		"test/easysdk-release/android/run-release-smoke.sh",
	} {
		script := readFile(t, filepath.Join(root, rel))
		require.Contains(t, script, "--no-daemon", rel)
		require.Contains(t, script, "org.gradle.internal.repository.max.tentatives=", rel)
	}

	startRuntime := readFile(
		t,
		filepath.Join(root, "test", "easysdk-release", "start-runtime.sh"),
	)
	require.Contains(
		t,
		startRuntime,
		`WK_GATEWAY_SEND_TIMEOUT="${WK_GATEWAY_SEND_TIMEOUT:-15s}"`,
		"acceptance runtime must align gateway send_timeout with SDK 15s request timeout on hosted runners",
	)

	iosApp := readFile(
		t,
		filepath.Join(root, "test", "easysdk-release", "ios", "ReleaseSmoke", "ReleaseSmokeApp.swift"),
	)
	require.Contains(t, iosApp, `"stage": stage`)
}

func TestCIWorkflowPublishesCodecovOnMainAndNightlyWithoutBlockingPRs(t *testing.T) {
	root := repoRoot(t)
	rawCI := readWorkflow(t, "ci.yml")
	var ci struct {
		Permissions map[string]string `yaml:"permissions"`
		Jobs        map[string]struct {
			If          string            `yaml:"if"`
			Needs       any               `yaml:"needs"`
			Permissions map[string]string `yaml:"permissions"`
			Steps       []struct {
				Name string            `yaml:"name"`
				If   string            `yaml:"if"`
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
				Run  string            `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(rawCI, &ci))
	require.Equal(t, map[string]string{"contents": "read"}, ci.Permissions)

	// ci-ok must never depend on external Codecov publication.
	require.NotContains(t, fmt.Sprint(ci.Jobs["ci-ok"].Needs), "coverage")

	covJob, ok := ci.Jobs["coverage"]
	require.True(t, ok, "ci.yml must define a non-blocking coverage publication job")
	require.Contains(t, covJob.If, "github.event_name != 'pull_request'")
	require.Contains(t, covJob.If, "github.repository == 'WuKongIM/WuKongIM'")
	require.Equal(
		t,
		map[string]string{"contents": "read", "id-token": "write"},
		covJob.Permissions,
	)

	foundCodecovUpload := false
	for _, step := range covJob.Steps {
		if strings.HasPrefix(step.Uses, "codecov/codecov-action@") {
			foundCodecovUpload = true
			require.Equal(t, "true", step.With["use_oidc"])
			require.Equal(t, "false", step.With["fail_ci_if_error"])
			require.Equal(t, "true", step.With["disable_search"])
		}
	}
	require.True(t, foundCodecovUpload, "coverage job must invoke pinned codecov/codecov-action with OIDC")

	rawCodecov, err := os.ReadFile(filepath.Join(root, "codecov.yml"))
	require.NoError(t, err)
	var codecovCfg struct {
		Flags map[string]struct {
			Carryforward bool `yaml:"carryforward"`
		} `yaml:"flags"`
		Ignore []string `yaml:"ignore"`
	}
	require.NoError(t, yaml.Unmarshal(rawCodecov, &codecovCfg))
	for _, flag := range []string{"unit", "integration", "e2e"} {
		require.Contains(t, codecovCfg.Flags, flag)
		require.True(t, codecovCfg.Flags[flag].Carryforward, "flag %s must set carryforward: true", flag)
	}
	require.Contains(t, codecovCfg.Ignore, "**/testkit/**")

	workflowsDoc := readFile(t, filepath.Join(root, ".github", "workflows", "README.md"))
	require.Contains(t, workflowsDoc, "Codecov")
}

func readWorkflow(t *testing.T, name string) []byte {
	t.Helper()
	path := filepath.Join(repoRoot(t), ".github", "workflows", name)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	return raw
}
