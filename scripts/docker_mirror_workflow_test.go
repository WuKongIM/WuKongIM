package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// Exercise the actual Mirror immutable exact tag step from binary-release-publish.yml
// to verify local OCI staging, bounded 8 MiB / 2-concurrent Aliyun uploads,
// bounded timeout/retry recovery without re-pulling GHCR, and fail-closed tag guards.
func TestDockerMirrorStepStagesLocallyAndRetriesBoundedAliyunCopy(t *testing.T) {
	t.Parallel()

	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string            `yaml:"name"`
				Env  map[string]string `yaml:"env"`
				Run  string            `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(readWorkflow(t, "binary-release-publish.yml"), &workflow))

	var stepEnv map[string]string
	var script string
	for _, step := range workflow.Jobs["docker"].Steps {
		if step.Name == "Mirror immutable exact tag" {
			stepEnv = step.Env
			script = step.Run
			break
		}
	}
	require.NotEmpty(t, script)
	require.Equal(t, "http2client=0", stepEnv["GODEBUG"])
	require.NotEmpty(t, stepEnv["CRANE_VERSION"])
	require.NotEmpty(t, stepEnv["CRANE_ARCHIVE_SHA256"])
	require.NotEmpty(t, stepEnv["REGCTL_VERSION"])
	require.NotEmpty(t, stepEnv["REGCTL_BINARY_SHA256"])
	require.NotContains(t, script, "--insecure")
	require.NotContains(t, script, "--tls disabled")
	require.NotContains(t, script, "--tls insecure")

	const (
		canonicalImage  = "ghcr.io/wukongim/wukongim"
		dockerhubImage  = "docker.io/wukongim/wukongim"
		aliyunImage     = "registry.cn-shanghai.aliyuncs.com/wukongim/wukongim"
		imageVersion    = "3.2.2"
		canonicalDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		otherDigest     = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	)

	runMirror := func(t *testing.T, aliyunInspectMode string, failAliyunPushes int) (string, string, error) {
		t.Helper()
		dir := t.TempDir()
		binDir := filepath.Join(dir, "bin")
		runnerTemp := filepath.Join(dir, "runner-temp")
		require.NoError(t, os.MkdirAll(binDir, 0o755))
		require.NoError(t, os.MkdirAll(runnerTemp, 0o755))

		callsFile := filepath.Join(dir, "calls.log")
		pushCountFile := filepath.Join(dir, "aliyun-push-count")

		craneStub := "#!/bin/sh\n" +
			"if [ \"$1\" = version ]; then printf '%s\\n' \"${CRANE_VERSION#v}\"; exit 0; fi\n" +
			"printf 'crane %s\\n' \"$*\" >>\"$CALLS\"\n"

		regctlStub := "#!/bin/sh\n" +
			"if [ \"$1\" = version ]; then printf '%s\\n' \"$REGCTL_VERSION\"; exit 0; fi\n" +
			"printf 'regctl %s\\n' \"$*\" >>\"$CALLS\"\n" +
			"for arg in \"$@\"; do\n" +
			"  case \"$arg\" in\n" +
			"    ocidir://*)\n" +
			"      stage_path=\"${arg#ocidir://}\"\n" +
			"      stage_path=\"${stage_path%%@*}\"\n" +
			"      mkdir -p \"$stage_path\"\n" +
			"      ;;\n" +
			"  esac\n" +
			"done\n" +
			"case \"$*\" in\n" +
			"  *\"$ALIYUN_IMAGE@$CANONICAL_DIGEST\"*)\n" +
			"    count=0\n" +
			"    if [ -f \"$PUSH_COUNT_FILE\" ]; then count=$(cat \"$PUSH_COUNT_FILE\"); fi\n" +
			"    count=$((count + 1))\n" +
			"    printf '%s' \"$count\" >\"$PUSH_COUNT_FILE\"\n" +
			"    if [ \"$count\" -le \"$FAIL_ALIYUN_PUSHES\" ]; then exit 124; fi\n" +
			"    ;;\n" +
			"esac\n"

		stubs := map[string]string{
			"docker": "#!/bin/sh\n" +
				"ref=\"$4\"\n" +
				"case \"$ref\" in\n" +
				"  \"$DOCKERHUB_IMAGE:$IMAGE_VERSION\")\n" +
				"    printf '{\"manifest\":{\"digest\":\"%s\"}}\\n' \"$CANONICAL_DIGEST\"\n" +
				"    exit 0\n" +
				"    ;;\n" +
				"  \"$ALIYUN_IMAGE:$IMAGE_VERSION\")\n" +
				"    case \"$ALIYUN_INSPECT_MODE\" in\n" +
				"      missing)\n" +
				"        echo 'manifest unknown' >&2\n" +
				"        exit 1\n" +
				"        ;;\n" +
				"      conflict)\n" +
				"        printf '{\"manifest\":{\"digest\":\"%s\"}}\\n' \"$OTHER_DIGEST\"\n" +
				"        exit 0\n" +
				"        ;;\n" +
				"    esac\n" +
				"    ;;\n" +
				"esac\n" +
				"echo \"unexpected docker args: $*\" >&2\n" +
				"exit 2\n",
			"curl": "#!/bin/sh\n" +
				"out=''\n" +
				"url=''\n" +
				"while [ \"$#\" -gt 0 ]; do\n" +
				"  if [ \"$1\" = --output ]; then out=\"$2\"; shift 2; continue; fi\n" +
				"  url=\"$1\"; shift\n" +
				"done\n" +
				"case \"$url\" in\n" +
				"  *regctl-linux-amd64)\n" +
				"    cp \"$REGCTL_STUB\" \"$out\"\n" +
				"    ;;\n" +
				"  *go-containerregistry*)\n" +
				"    printf 'archive' >\"$out\"\n" +
				"    ;;\n" +
				"  *)\n" +
				"    echo \"unexpected curl url: $url\" >&2; exit 1\n" +
				"    ;;\n" +
				"esac\n",
			"sha256sum": "#!/bin/sh\n" +
				"line=$(cat)\n" +
				"printf 'sha256sum %s\\n' \"$line\" >>\"$CALLS\"\n",
			"tar": "#!/bin/sh\n" +
				"dest=''\n" +
				"while [ \"$#\" -gt 0 ]; do\n" +
				"  if [ \"$1\" = -C ]; then dest=\"$2\"; shift 2; continue; fi\n" +
				"  shift\n" +
				"done\n" +
				"cp \"$CRANE_STUB\" \"$dest/crane\"\n" +
				"chmod +x \"$dest/crane\"\n",
			"timeout": "#!/bin/sh\n" +
				"printf 'timeout %s\\n' \"$*\" >>\"$CALLS\"\n" +
				"while [ \"$#\" -gt 0 ]; do\n" +
				"  case \"$1\" in\n" +
				"    --kill-after=*) shift ;;\n" +
				"    --kill-after) shift 2 ;;\n" +
				"    -*) shift ;;\n" +
				"    *) shift; break ;;\n" +
				"  esac\n" +
				"done\n" +
				"exec \"$@\"\n",
			"sleep": "#!/bin/sh\n" +
				"printf 'sleep %s\\n' \"$*\" >>\"$CALLS\"\n",
		}

		craneStubPath := filepath.Join(dir, "crane-stub")
		regctlStubPath := filepath.Join(dir, "regctl-stub")
		require.NoError(t, os.WriteFile(craneStubPath, []byte(craneStub), 0o755))
		require.NoError(t, os.WriteFile(regctlStubPath, []byte(regctlStub), 0o755))
		for name, body := range stubs {
			require.NoError(t, os.WriteFile(filepath.Join(binDir, name), []byte(body), 0o755))
		}

		cmd := exec.Command("bash", "-c", script)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
			"RUNNER_TEMP="+runnerTemp,
			"CANONICAL_IMAGE="+canonicalImage,
			"DOCKERHUB_IMAGE="+dockerhubImage,
			"ALIYUN_IMAGE="+aliyunImage,
			"IMAGE_VERSION="+imageVersion,
			"CANONICAL_DIGEST="+canonicalDigest,
			"OTHER_DIGEST="+otherDigest,
			"CRANE_VERSION="+stepEnv["CRANE_VERSION"],
			"CRANE_ARCHIVE_SHA256="+stepEnv["CRANE_ARCHIVE_SHA256"],
			"REGCTL_VERSION="+stepEnv["REGCTL_VERSION"],
			"REGCTL_BINARY_SHA256="+stepEnv["REGCTL_BINARY_SHA256"],
			"CALLS="+callsFile,
			"PUSH_COUNT_FILE="+pushCountFile,
			"CRANE_STUB="+craneStubPath,
			"REGCTL_STUB="+regctlStubPath,
			"ALIYUN_INSPECT_MODE="+aliyunInspectMode,
			"FAIL_ALIYUN_PUSHES="+string(rune('0'+failAliyunPushes)),
		)
		out, err := cmd.CombinedOutput()
		callsBytes, _ := os.ReadFile(callsFile)
		// Verify local OCI stage directory is always cleaned up.
		_, statErr := os.Stat(filepath.Join(runnerTemp, "release-registry-copy", "aliyun-oci-stage"))
		require.True(t, os.IsNotExist(statErr), "aliyun-oci-stage must be cleaned up after mirror attempt")
		return string(callsBytes), string(out), err
	}

	t.Run("stages locally before bounded Aliyun push and no-clobber tag", func(t *testing.T) {
		calls, out, err := runMirror(t, "missing", 0)
		require.NoError(t, err, out)

		stageLine := "regctl --verbosity info image copy " + canonicalImage + "@" + canonicalDigest + " ocidir://"
		setLine := "regctl registry set registry.cn-shanghai.aliyuncs.com --blob-chunk 8388608 --blob-max 8388608 --req-concurrent 2"
		pushTarget := " " + aliyunImage + "@" + canonicalDigest
		craneLine := "crane --platform all copy --jobs 1 --no-clobber " + canonicalImage + "@" + canonicalDigest + " " + aliyunImage + ":" + imageVersion

		require.Contains(t, calls, stageLine)
		require.Contains(t, calls, setLine)
		require.Contains(t, calls, "timeout --kill-after=30 300 ")
		require.Contains(t, calls, "timeout --kill-after=30 600 ")
		require.Contains(t, calls, "regctl --verbosity info image copy ocidir://")
		require.Contains(t, calls, pushTarget)
		require.NotContains(t, calls, "image copy "+canonicalImage+"@"+canonicalDigest+" "+aliyunImage+"@"+canonicalDigest,
			"must never stream directly from GHCR into Aliyun")
		require.Contains(t, calls, craneLine)

		stageIdx := strings.Index(calls, stageLine)
		setIdx := strings.Index(calls, setLine)
		pushIdx := strings.Index(calls, pushTarget)
		craneIdx := strings.Index(calls, craneLine)
		require.Less(t, stageIdx, setIdx)
		require.Less(t, setIdx, pushIdx)
		require.Less(t, pushIdx, craneIdx)
	})

	countMatchingLines := func(log, prefix, substr string) int {
		count := 0
		for _, line := range strings.Split(log, "\n") {
			if strings.HasPrefix(line, prefix) && strings.Contains(line, substr) {
				count++
			}
		}
		return count
	}

	t.Run("retries timed-out Aliyun push from local stage without re-pulling GHCR", func(t *testing.T) {
		calls, out, err := runMirror(t, "missing", 1)
		require.NoError(t, err, out)
		require.Equal(t, 1, countMatchingLines(calls, "regctl ", "--verbosity info image copy "+canonicalImage+"@"+canonicalDigest+" ocidir://"))
		require.Equal(t, 1, countMatchingLines(calls, "timeout ", "--kill-after=30 300 "))
		require.Equal(t, 2, countMatchingLines(calls, "regctl ", " "+aliyunImage+"@"+canonicalDigest))
		require.Equal(t, 2, countMatchingLines(calls, "timeout ", "--kill-after=30 600 "))
		require.Equal(t, 1, countMatchingLines(calls, "sleep ", "10"))
		require.Equal(t, 1, countMatchingLines(calls, "crane ", "--platform all copy --jobs 1 --no-clobber "))
	})

	t.Run("fails closed without creating tag when all Aliyun push attempts fail", func(t *testing.T) {
		calls, _, err := runMirror(t, "missing", 3)
		require.Error(t, err)
		require.Equal(t, 1, countMatchingLines(calls, "regctl ", "--verbosity info image copy "+canonicalImage+"@"+canonicalDigest+" ocidir://"))
		require.Equal(t, 3, countMatchingLines(calls, "regctl ", " "+aliyunImage+"@"+canonicalDigest))
		require.Equal(t, 3, countMatchingLines(calls, "timeout ", "--kill-after=30 600 "))
		require.Equal(t, 2, countMatchingLines(calls, "sleep ", "10"))
		require.NotContains(t, calls, "crane --platform all copy")
	})

	t.Run("refuses conflicting existing immutable tag", func(t *testing.T) {
		calls, out, err := runMirror(t, "conflict", 0)
		require.Error(t, err)
		require.Contains(t, out, "is immutable and already points to")
		require.Empty(t, calls)
	})
}
