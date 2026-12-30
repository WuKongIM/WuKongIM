package skillcontracts_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDeveloperSkillEnforcesV3ClusterBoundariesAndAntiHallucination(t *testing.T) {
	root := repoRoot(t)
	skillDir := filepath.Join(root, ".agents", "skills", "wukongim-dev")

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
		"WK_NODE_ID=1",
		"--admin-password-stdin",
		"/readyz",
		"POST /user/token",
		"/route",
		"Base64",
		"message_idstr",
		"setting",
		"POST /message/event",
		"stream.open",
		"stream.delta",
		"stream.finish",
		"ChannelTypeAgentGroup",
		"wkagentmcp",
		"wukongimuniappsdk",
		"references/quickstart-single-file.md",
		"references/http-and-protocol-cheatsheet.md",
	} {
		require.Contains(t, skillRaw, required)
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
		"AGENTS.md",
	} {
		require.Contains(t, quickstartRef, required)
	}

	for _, required := range []string{
		"https://docs.githubim.com/llms.txt",
		"https://docs.githubim.com/llms-full.txt",
		"/contracts/product-http.openapi.json",
		"/contracts/webhooks.openapi.json",
		"/contracts/operations-http.openapi.json",
		"/contracts/json-rpc.experimental.schema.json",
		"ChannelTypePerson",
		"ChannelTypeGroup",
		"ChannelTypeAgentGroup",
		"ChannelTypeThread",
		"SettingStream",
		"actor_kind",
		"reason_code",
	} {
		require.Contains(t, cheatsheetRef, required)
	}
}
