import { llms } from 'fumadocs-core/source';
import { easySdkReleases } from './easy-sdk-version';
import { fullSdkPlatforms } from './navigation';
import { loadCurrentReleaseVersion, type ReleaseVersion } from './release-version';
import { getLLMText, source } from './source';

/** Core facts required in every rendered LLM orientation preamble. */
export const requiredLLMPreambleFacts = [
  '# WuKongIM v3',
  'single-node cluster',
  '256 hash slots',
  'no MySQL, Redis, Kafka, or Etcd',
  'wukongim dev',
  'X-WK-Error-Hint',
  'ai-stream-backend-ts',
  'ai-stream-backend-python',
  'ai-streaming-web-quickstart',
  '--entrypoint /usr/local/bin/wukongim',
  'WK_LOG_DIR=/var/lib/wukongim/logs',
  '.agents/skills/wukongim-dev',
  'trusted backend',
  'WuKongIM HTTP API',
  'Base64',
  'message_idstr',
  'setting=2',
  'POST /message/event',
  'POST /channel/messagesync',
  'ChannelTypeAgentGroup',
  'Chain Guard',
  'wkagentmcp',
  'wukongimuniappsdk',
  '/en/guide/product-overview/comparison',
  '/en/guide/product-overview/vs-openim',
  '/en/guide/product-overview/vs-centrifugo',
  '/en/guide/product-overview/durable-ai-streaming',
  '/en/guide/integration/ai-agents',
  '/en/guide/tutorials/vercel-ai-sdk',
  '/en/guide/tutorials/fastapi-langgraph',
  'https://docs.githubim.com/llms.txt',
  'https://docs.githubim.com/llms-full.txt',
  'https://docs.githubim.com/contracts/product-http.openapi.json',
  'https://docs.githubim.com/contracts/operations-http.openapi.json',
  'https://docs.githubim.com/contracts/webhooks.openapi.json',
  'https://docs.githubim.com/contracts/json-rpc.experimental.schema.json',
  'https://docs.githubim.com/compatibility.json',
] as const;

/**
 * Renders the structured orientation header placed ahead of machine-readable
 * documentation indexes so LLMs and coding agents adopt v3 contracts accurately.
 */
export function renderLLMPreamble(release: ReleaseVersion): string {
  const fullSdkSummary = fullSdkPlatforms
    .map((platform) => `${platform.label} \`${platform.packageName}@${platform.version}\``)
    .join(', ');
  const jsFullSdk = fullSdkPlatforms.find((platform) => platform.slug === 'javascript');
  if (!jsFullSdk) {
    throw new Error('missing JavaScript platform in fullSdkPlatforms');
  }

  return [
    `# WuKongIM v3 (${release.tag})`,
    '',
    '> Open-source, self-hosted real-time messaging and AI streaming engine in one Go binary — built-in Pebble storage and 256 hash slots over Multi-Raft, with no MySQL, Redis, Kafka, or Etcd required.',
    '',
    '## Architecture & Sandbox Fast Path for AI Coding Agents',
    '',
    '- **Unified cluster semantics**: Every deployment is a cluster. A one-node deployment is a **single-node cluster** executing the same **256 hash slots** and Raft commit path as a multi-node cluster.',
    '- **Zero-config local sandbox**: Start an isolated 256-slot single-node cluster in one command with `wukongim dev` (`wukongim dev --output json` for automated harnesses, auto-cleaning its ephemeral `data_dir` on exit), via env vars `WK_NODE_ID=1 WK_NODE_DATA_DIR=/tmp/wukongim-dev WK_CLUSTER_LISTEN_ADDR=127.0.0.1:7001 WK_API_LISTEN_ADDR=127.0.0.1:5001 wukongim`, or in Docker with `--entrypoint /usr/local/bin/wukongim -e WK_NODE_ID=1 -e WK_NODE_DATA_DIR=/var/lib/wukongim -e WK_LOG_DIR=/var/lib/wukongim/logs -e WK_CLUSTER_LISTEN_ADDR=127.0.0.1:7001 -e WK_API_LISTEN_ADDR=0.0.0.0:5001 ghcr.io/wukongim/wukongim:' +
      release.imageTag +
      '`, then poll `GET http://127.0.0.1:5001/readyz` for `{"ready":true}`.',
    '- **Repository Skill for coding agents**: Load `.agents/skills/wukongim-dev` (`SKILL.md` + `references/`) when scaffolding chat, durable AI streaming, or multi-agent collaboration.',
    '- **Selection & AI integration guides**:',
    '  - Technology comparison overview (vs raw SSE, WebSocket, Socket.IO, Centrifugo, Supabase Realtime, and OpenIM): `/en/guide/product-overview/comparison` · `/zh/guide/product-overview/comparison`',
    '  - WuKongIM vs OpenIM & multi-service IM stacks (single Go binary vs MongoDB + Redis + Kafka): `/en/guide/product-overview/vs-openim` · `/zh/guide/product-overview/vs-openim`',
    '  - WuKongIM vs Centrifugo, Socket.IO & Supabase Realtime (durable channel logs vs ephemeral pub/sub): `/en/guide/product-overview/vs-centrifugo` · `/zh/guide/product-overview/vs-centrifugo`',
    '  - Durable AI streaming vs raw HTTP SSE (refresh recovery, multi-device sync, HITL tool approvals & loop guards): `/en/guide/product-overview/durable-ai-streaming` · `/zh/guide/product-overview/durable-ai-streaming`',
    '  - Build with AI coding agents (zero-config sandbox, single-file recipe, guardrails, and `AGENTS.md` template): `/en/guide/integration/ai-agents` · `/zh/guide/integration/ai-agents`',
    '  - Durable AI streaming replies: `/en/sdk/easy/agent-streaming` · `/zh/sdk/easy/agent-streaming`',
    '  - WuKongEasySDK full capabilities (offline history, conversations, unread counts, multi-device, push): `/en/sdk/easy/full-capabilities` · `/zh/sdk/easy/full-capabilities`',
    '  - Vercel AI SDK (Next.js App Router) durable streaming: `/en/guide/tutorials/vercel-ai-sdk` · `/zh/guide/tutorials/vercel-ai-sdk`',
    '  - FastAPI + LangGraph / OpenAI Agents durable streaming: `/en/guide/tutorials/fastapi-langgraph` · `/zh/guide/tutorials/fastapi-langgraph`',
    '  - Multi-agent rooms (`ChannelTypeAgentGroup` = `12` & `wkagentmcp`): `/en/guide/tutorials/agent-groups` · `/zh/guide/tutorials/agent-groups`',
    '',
    '## Pinned Client SDKs & Agent Tooling',
    '',
    `- **WuKongEasySDK** (recommended default — thin transport SDK sharing 100% of WuKongIM server capabilities via your trusted backend + HTTP API for offline sync, conversations, unread, multi-device, push, and live AI stream events): Web \`easyjssdk@${easySdkReleases.javascript.version}\`, Python \`${easySdkReleases.python.version}\`, Rust \`${easySdkReleases.rust.version}\`, C# \`${easySdkReleases.csharp.version}\`, C++ \`${easySdkReleases.cpp.version}\`, iOS \`${easySdkReleases.ios.version}\`, Android \`${easySdkReleases.android.version}\`, Flutter \`${easySdkReleases.flutter.version}\`.`,
    `- **WuKongIMSDK** (optional managed-state SDK over WKProto binary protocol when you explicitly want SDK-owned local DB, conversations, unread counts, raw TCP, HarmonyOS, or UniApp): ${fullSdkSummary}.`,
    '- **Trusted-Backend AI Stream Bridges & Full-Stack Starter (zero external backend deps)**: TypeScript `docs-site/examples/ai-stream-backend-ts` (`WuKongBackendClient.pipeTextStream`), Python `docs-site/examples/ai-stream-backend-python` (`WuKongBackendClient.pipe_text_stream_async`), and the runnable full-stack ChatGPT-style starter `docs-site/examples/ai-streaming-web-quickstart` (`easyjssdk` UI + loopback BFF + Stop Generating `AbortController` + `/channel/messagesync` reload recovery).',
    '- **MCP & Multi-Agent Bridge**: `wkagentmcp` (stdio & Streamable HTTP MCP server) plus zero-dependency Node.js/Python `AgentWorker` starters (`docs-site/examples/agent-worker-ts`, `docs-site/examples/agent-worker-python`).',
    '',
    '## Critical v3 Invariants & Anti-Hallucination Rules',
    '',
    '- **Trusted-backend boundary**: Never expose the **WuKongIM HTTP API** (`:5001`) directly to browsers, mobile apps, or untrusted clients. Provision tokens (`POST /user/token`), gateway routes (`GET /route`, `POST /route/batch`), channels, and history sync exclusively inside your **trusted backend**.',
    '- **Base64 HTTP payloads & self-healing `400` hints**: `POST /message/send` requires a **Base64**-encoded `payload` string (`easyjssdk` `im.send(...)` accepts JSON-serializable objects directly). On HTTP `400` responses from `/message/send`, `/message/event`, and `/user/token`, inspect the `X-WK-Error-Hint` response header for exact remediation guidance.',
    '- **63-bit Snowflake ID safety**: Always read and store `message_idstr` (decimal string) on `POST /channel/messagesync`, `POST /conversation/list`, `POST /messages`, and Webhook payloads; on `POST /message/send` responses, extract raw 63-bit `message_id` from JSON text before `JSON.parse` rather than coercing to IEEE-754 `Number`.',
    '- **Durable AI streaming (`setting=2` + `POST /message/event`)**: Commit the base anchor message with `setting=2` (`SettingStream`) and wait for `reason == 1` before appending serialized `POST /message/event` writes (`stream.open` -> `stream.delta` -> `stream.finish` with `payload.snapshot`). Recover offline stream state via `POST /channel/messagesync` (`event_summary_mode: "full"`).',
    '- **Multi-agent rooms (`ChannelTypeAgentGroup` = `12`)**: Member `actor_kind` (`human` | `agent`) is immutable after creation (`409 actor_kind_immutable`). Use `agent_routing.wake_uids` on `POST /message/send` (or top-level `wake_uids` on `POST /message/event` `stream.finish`) for Selective Wakeup, encode derived Threads as `t1/<parent_type>/<root_message_id>/<base64url(parent_id)>`, and respect **Chain Guard** `reason_code = 31`.',
    `- **Retired SDK**: Never install retired \`wukongimuniappsdk\`; migrate UniApp apps to \`${jsFullSdk.packageName}@${jsFullSdk.version}\` and never manually set \`config.platform\` (the SDK auto-detects \`uni.connectSocket\`, \`wx.connectSocket\`, or \`WebSocket\`).`,
    '',
    '## Machine-Readable Specifications',
    '',
    '- LLM Index: `https://docs.githubim.com/llms.txt`',
    '- Complete LLM Corpus: `https://docs.githubim.com/llms-full.txt`',
    '- Complete WuKongIM HTTP API OpenAPI 3.1: `https://docs.githubim.com/contracts/product-http.openapi.json`',
    '- Operations HTTP OpenAPI 3.1: `https://docs.githubim.com/contracts/operations-http.openapi.json`',
    '- Outbound Webhooks OpenAPI 3.1: `https://docs.githubim.com/contracts/webhooks.openapi.json`',
    '- Gateway JSON-RPC 2.0 Schema: `https://docs.githubim.com/contracts/json-rpc.experimental.schema.json`',
    '- Golden-Path Compatibility Snapshot: `https://docs.githubim.com/compatibility.json`',
  ].join('\n');
}

/** Renders `/llms.txt` with the v3 orientation preamble followed by the route tree. */
export async function renderLLMIndexDocument(): Promise<string> {
  const release = loadCurrentReleaseVersion();
  return `${renderLLMPreamble(release)}\n\n${llms(source).index()}`;
}

/** Renders `/llms-full.txt` with the v3 orientation preamble and every published page. */
export async function renderLLMFullDocument(): Promise<string> {
  const release = loadCurrentReleaseVersion();
  const resolvedPages = await Promise.all(source.getPages().map(getLLMText));
  return `${renderLLMPreamble(release)}\n\n${resolvedPages.join('\n\n')}`;
}
