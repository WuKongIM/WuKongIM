import { existsSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { llms } from 'fumadocs-core/source';
import { easySdkReleases } from './easy-sdk-version';
import { resolveReleaseVersion, type ReleaseVersion } from './release-version';
import { getLLMText, source } from './source';

function loadCurrentRelease(): ReleaseVersion {
  const cwdChangelog = path.join(process.cwd(), 'CHANGELOG.md');
  const changelogPath = existsSync(cwdChangelog)
    ? cwdChangelog
    : path.join(process.cwd(), '..', 'CHANGELOG.md');
  return resolveReleaseVersion(
    readFileSync(changelogPath, 'utf8'),
    process.env.DOCS_RELEASE_TAG,
  );
}

/**
 * Renders the structured orientation header placed ahead of machine-readable
 * documentation indexes so LLMs and coding agents adopt v3 contracts accurately.
 */
export function renderLLMPreamble(release: ReleaseVersion): string {
  return [
    `# WuKongIM v3 (${release.tag})`,
    '',
    '> Open-source, self-hosted real-time messaging and AI streaming engine in one Go binary — built-in Pebble storage and 256 hash slots over Multi-Raft, with no MySQL, Redis, Kafka, or Etcd required.',
    '',
    '## Architecture & Sandbox Fast Path for AI Coding Agents',
    '',
    '- **Unified cluster semantics**: Every deployment is a cluster. A one-node deployment is a **single-node cluster** executing the same **256 hash slots** and Raft commit path as a multi-node cluster.',
    '- **Zero-config local sandbox**: Start a single-node cluster without writing a TOML file using `WK_NODE_ID=1 WK_NODE_DATA_DIR=/tmp/wukongim-dev WK_CLUSTER_LISTEN_ADDR=127.0.0.1:7001 WK_API_LISTEN_ADDR=127.0.0.1:5001 wukongim` (or container image `ghcr.io/wukongim/wukongim:' +
      release.imageTag +
      '`), then poll `GET http://127.0.0.1:5001/readyz` for `{"ready":true}`.',
    '- **Repository Skill for coding agents**: Load `.agents/skills/wukongim-dev` (`SKILL.md` + `references/`) when scaffolding chat, durable AI streaming, or multi-agent collaboration.',
    '- **Selection & AI integration guides**:',
    '  - Technology comparison (vs raw SSE, WebSocket, Socket.IO, Centrifugo, Supabase Realtime, and multi-service IM stacks): `/en/guide/product-overview/comparison` · `/zh/guide/product-overview/comparison`',
    '  - Build with AI coding agents (zero-config sandbox, single-file recipe, guardrails, and `AGENTS.md` template): `/en/guide/integration/ai-agents` · `/zh/guide/integration/ai-agents`',
    '  - Durable AI streaming replies: `/en/sdk/easy/agent-streaming` · `/zh/sdk/easy/agent-streaming`',
    '  - Multi-agent rooms (`ChannelTypeAgentGroup` = `12` & `wkagentmcp`): `/en/guide/tutorials/agent-groups` · `/zh/guide/tutorials/agent-groups`',
    '',
    '## Pinned Client SDKs & Agent Tooling',
    '',
    `- **WuKongEasySDK** (lightweight online messaging & live AI stream events): Web \`easyjssdk@${easySdkReleases.javascript.version}\`, Python \`${easySdkReleases.python.version}\`, Rust \`${easySdkReleases.rust.version}\`, C# \`${easySdkReleases.csharp.version}\`, C++ \`${easySdkReleases.cpp.version}\`, iOS \`${easySdkReleases.ios.version}\`, Android \`${easySdkReleases.android.version}\`, Flutter \`${easySdkReleases.flutter.version}\`.`,
    '- **WuKongIMSDK** (full chat client with local conversations, unread counts, and offline sync callbacks): Web `wukongimjssdk@1.3.5`, Android `WuKongIMAndroidSDK@1.5.5`, iOS `WuKongIMSDK@1.1.1`, Flutter `wukongimfluttersdk@1.7.9`, HarmonyOS `@wukong/wkim@1.1.7`.',
    '- **MCP & Multi-Agent Bridge**: `wkagentmcp` (stdio & Streamable HTTP MCP server) plus zero-dependency Node.js/Python `AgentWorker` starters (`docs-site/examples/agent-worker-ts`, `docs-site/examples/agent-worker-python`).',
    '',
    '## Critical v3 Invariants & Anti-Hallucination Rules',
    '',
    '- **Trusted-backend boundary**: Never expose the WuKongIM HTTP API (`:5001`) directly to browsers, mobile apps, or untrusted clients. Provision tokens (`POST /user/token`), gateway routes (`GET /route`), channels, and history sync exclusively inside your **trusted backend**.',
    '- **Base64 HTTP payloads**: `POST /message/send` requires a **Base64**-encoded `payload` string; `easyjssdk` `im.send(...)` accepts JSON-serializable objects directly.',
    '- **63-bit Snowflake ID safety**: Always read and store `message_idstr` (decimal string) in JavaScript/TypeScript/JSON; never cast 63-bit `message_id` integers to IEEE-754 `Number`.',
    '- **Durable AI streaming (`setting=2` + `POST /message/event`)**: Commit the base anchor message with `setting=2` (`SettingStream`) and wait for `reason == 1` before appending serialized `POST /message/event` writes (`stream.open` -> `stream.delta` -> `stream.finish` with `payload.snapshot`).',
    '- **Multi-agent rooms (`ChannelTypeAgentGroup` = `12`)**: Member `actor_kind` (`human` | `agent`) is immutable after creation (`409 actor_kind_immutable`). Use `agent_routing.wake_uids` for selective wakeup and respect loop-guard `reason_code = 31`.',
    '- **Retired SDK**: Never install retired `wukongimuniappsdk`; migrate UniApp apps to `wukongimjssdk@1.3.5` with `config.platform`.',
    '',
    '## Machine-Readable Specifications',
    '',
    '- LLM Index: `https://docs.githubim.com/llms.txt`',
    '- Complete LLM Corpus: `https://docs.githubim.com/llms-full.txt`',
    '- Complete Product HTTP OpenAPI 3.1: `https://docs.githubim.com/contracts/product-http.openapi.json`',
    '- Operations HTTP OpenAPI 3.1: `https://docs.githubim.com/contracts/operations-http.openapi.json`',
    '- Outbound Webhooks OpenAPI 3.1: `https://docs.githubim.com/contracts/webhooks.openapi.json`',
    '- Gateway JSON-RPC 2.0 Schema: `https://docs.githubim.com/contracts/json-rpc.experimental.schema.json`',
    '- Golden-Path Compatibility Snapshot: `https://docs.githubim.com/compatibility.json`',
  ].join('\n');
}

/** Renders `/llms.txt` with the v3 orientation preamble followed by the route tree. */
export async function renderLLMIndexDocument(): Promise<string> {
  const release = loadCurrentRelease();
  return `${renderLLMPreamble(release)}\n\n${llms(source).index()}`;
}

/** Renders `/llms-full.txt` with the v3 orientation preamble and every published page. */
export async function renderLLMFullDocument(pages?: readonly string[]): Promise<string> {
  const release = loadCurrentRelease();
  const resolvedPages = pages ?? (await Promise.all(source.getPages().map(getLLMText)));
  return `${renderLLMPreamble(release)}\n\n${resolvedPages.join('\n\n')}`;
}
