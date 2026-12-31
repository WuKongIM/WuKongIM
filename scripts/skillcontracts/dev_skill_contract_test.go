package skillcontracts_test

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var changelogReleaseHeadingRe = regexp.MustCompile(`(?m)^## \[v([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?)\] - \d{4}-\d{2}-\d{2}$`)

func TestDeveloperSkillEnforcesV3ClusterBoundariesAndAntiHallucination(t *testing.T) {
	root := repoRoot(t)
	skillDir := filepath.Join(root, ".agents", "skills", "wukongim-dev")

	changelogRaw := readFile(t, filepath.Join(root, "CHANGELOG.md"))
	releaseMatch := changelogReleaseHeadingRe.FindStringSubmatch(changelogRaw)
	require.Len(t, releaseMatch, 2, "CHANGELOG.md must have at least one release heading")
	expectedImageRef := "ghcr.io/wukongim/wukongim:" + strings.TrimSpace(releaseMatch[1])

	skillRaw := readFile(t, filepath.Join(skillDir, "SKILL.md"))
	quickstartRef := readFile(
		t,
		filepath.Join(skillDir, "references", "quickstart-single-file.md"),
	)
	cheatsheetRef := readFile(
		t,
		filepath.Join(skillDir, "references", "http-and-protocol-cheatsheet.md"),
	)

	for _, required := range []string{
		"single-node cluster",
		"256",
		"no MySQL, Redis, Kafka, or Etcd",
		"trusted backend",
		"Never expose the WuKongIM HTTP API",
		"wukongim dev",
		"--output json",
		"WK_NODE_ID=1",
		"--entrypoint /usr/local/bin/wukongim",
		"WK_LOG_DIR=/var/lib/wukongim/logs",
		expectedImageRef,
		"--admin-password-stdin",
		"/readyz",
		"POST /user/token",
		"GET /route",
		"POST /route/batch",
		"Base64",
		"message_idstr",
		"setting",
		"POST /message/event",
		"POST /channel/messagesync",
		"event_summary_mode",
		"POST /message/eventsync",
		"stream.open",
		"stream.delta",
		"stream.finish",
		"top-level `wake_uids`",
		"ChannelTypeAgentGroup",
		"Chain Guard",
		"t1/<parent_type>/<root_message_id>/<base64url(parent_id)>",
		"wkagentmcp",
		"ai-stream-backend-ts",
		"ai-stream-backend-python",
		"ai-streaming-web-quickstart",
		"pipeTextStream",
		"/en/guide/tutorials/vercel-ai-sdk",
		"/en/guide/tutorials/fastapi-langgraph",
		"wukongimuniappsdk",
		"never manually set `config.platform`",
		"references/quickstart-single-file.md",
		"references/http-and-protocol-cheatsheet.md",
	} {
		require.Contains(t, skillRaw, required)
	}

	for _, forbidden := range []string{
		"/message/event/sync",
		":latest",
		"Product HTTP",
		"t1/12/<group>/<root_msg_no>",
		"with `config.platform`",
	} {
		require.NotContains(t, skillRaw, forbidden)
		require.NotContains(t, quickstartRef, forbidden)
		require.NotContains(t, cheatsheetRef, forbidden)
	}

	require.True(
		t,
		appearsBefore(
			skillRaw,
			"## 1. Zero-Config Single-Node Cluster Sandbox",
			"## 3. Core Messaging & AI Streaming Workflows",
		),
		"the developer Skill must establish sandbox readiness and the trusted-backend boundary before client/message workflows",
	)

	for _, required := range []string{
		"easyjssdk",
		"WKIMEvent.CustomEvent",
		"POST /message/send",
		"POST /message/event",
		"POST /channel/messagesync",
		"event?.type === 'stream.finish'",
		"await streamFinished",
		"await runMinimalAIStreamDemo()",
		"AGENTS.md",
	} {
		require.Contains(t, quickstartRef, required)
	}
	require.NotContains(t, quickstartRef, "sendResult = (await wkPost('/message/send'")

	for _, required := range []string{
		"https://docs.githubim.com/llms.txt",
		"https://docs.githubim.com/llms-full.txt",
		"/contracts/product-http.openapi.json",
		"/contracts/webhooks.openapi.json",
		"/contracts/operations-http.openapi.json",
		"/contracts/json-rpc.experimental.schema.json",
		"POST /route/batch",
		"member_specs",
		"POST /message/eventsync",
		"`limit` `0..256`",
		"ChannelTypePerson",
		"ChannelTypeGroup",
		"ChannelTypeCustomerService",
		"deprecated",
		"ChannelTypeVisitors",
		"ChannelTypeAgentGroup",
		"ChannelTypeThread",
		"t1/<parent_type>/<root_message_id>/<base64url(parent_id)>",
		"SettingStream",
		"actor_kind",
		"reason_code = 11` (`ReasonNotAllowSend`)",
		"reason_code = 13` (`ReasonNotInWhitelist`)",
		"reason_code = 25` (`ReasonSendBan`)",
		"reason_code = 31` (`ReasonAgentLoopLimitExceeded`)",
		"X-WK-Error-Hint",
	} {
		require.Contains(t, cheatsheetRef, required)
	}
	require.NotContains(t, cheatsheetRef, "`client_msg_no` / `message_id`")
}
