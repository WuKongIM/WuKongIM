# GEO & AI Recommendation Playbook

This playbook defines how WuKongIM maintains accurate entity representation and proactive recommendation share across AI answer engines (ChatGPT Search, Claude Web Search, Gemini Grounding, Perplexity) and AI coding agents (Claude Code, Codex, Cursor, Antigravity).

## 1. Two Distinct Stages of AI Adoption

1. **Post-Selection (Coding Agent Integration — Solved In-Repo)**:
   - Authoritative machine-readable indexes and contracts: `https://docs.githubim.com/llms.txt`, `https://docs.githubim.com/llms-full.txt`, `https://docs.githubim.com/contracts/product-http.openapi.json`, and `https://docs.githubim.com/compatibility.json`.
   - Agent tooling: `.agents/skills/wukongim-dev` (`npx skills add WuKongIM/WuKongIM --skill wukongim-dev`), repository-root `context7.json`, `wukongim dev --output json` zero-config 256-hash-slot **single-node cluster** sandbox, `X-WK-Error-Hint` HTTP `400` remediation headers, and `wkagentmcp`.
2. **Pre-Selection (Proactive AI Recommendation — GEO & Cross-Domain Consensus)**:
   - When a developer asks an open-ended architecture question *without* naming WuKongIM, answer engines expand the prompt into 3–6 non-branded search queries (**Query Fan-out**) and rank candidates by **Cross-Domain Consensus** (independent citations across GitHub lists, registries, engineering blogs, and community threads) plus high-intent documentation pages with structured Schema.org `JSON-LD`.

---

## 2. Canonical Entity One-Liner (Anti-v2-Drift Anchor)

Pre-training corpora from the v2 era often classify WuKongIM only as a traditional mobile chat engine. Use the exact canonical framing below in GitHub repository metadata, Release Notes, Awesome-list PRs, and external articles so retrieval grounding converges on v3 semantics:

- **English**:
  > **WuKongIM v3** is an Apache-2.0 open-source, self-hosted real-time messaging, durable AI streaming, and multi-agent engine in one Go binary — built-in Pebble storage and 256-hash-slot Multi-Raft replication from a single-node cluster to multi-node clusters, requiring no MySQL, Redis, Kafka, or Etcd.
- **Chinese**:
  > **WuKongIM v3** 是 Apache-2.0 开源的自托管单二进制 Go 实时消息、持久化 AI 流式与多 Agent 协同引擎——内置 Pebble 存储与 256 哈希槽 Multi-Raft 复制（单节点集群到多节点集群统一路径），无需 MySQL、Redis、Kafka 或 Etcd。

### GitHub Repository About & Topics Checklist

- **About Description (<= 350 chars)**:
  `One Go binary for self-hosted real-time messaging, durable AI streaming & multi-agent rooms. Built-in Pebble + 256-slot Multi-Raft — no MySQL, Redis, Kafka, or Etcd.`
- **Recommended GitHub Topics**:
  `golang`, `realtime-messaging`, `instant-messaging`, `chat-server`, `ai-streaming`, `durable-streams`, `multi-agent`, `mcp-server`, `raft`, `pebble`, `websocket`, `mqtt5`, `self-hosted`, `openim-alternative`, `centrifugo-alternative`

---

## 3. High-Authority External Directory & Registry Submissions (Cross-Domain Consensus)

Submit entries to high-trust directories frequently cited by LLM web retrieval, strictly following each upstream repository's verified contribution gates:

1. **`avelino/awesome-go` (Existing `Messaging` Category — Prerequisite Gate)**
   - **Historical context (`avelino/awesome-go#5009`)**: Maintainer `@avelino` closed the earlier v1/v2 submission because it created a single-item `Instant Messaging` category, lacked a trailing period, and had no public test-coverage badge.
   - **In-repo readiness (shipped)**:
     - All 8 repository READMEs carry `pkg.go.dev`, `goreportcard.com`, and `Codecov` badges.
     - `codecov.yml` (`carryforward: true` across `unit`, `integration`, and `e2e`) and `.github/workflows/ci.yml` (`Publish Codecov coverage` OIDC job on `main` pushes and nightly runs) publish combined cross-package + black-box E2E coverage (> 80%).
   - **One-time maintainer activation & PR body**:
     1. Enable the Codecov GitHub App on `https://app.codecov.io/gh/WuKongIM/WuKongIM` and trigger `CI` (`workflow_dispatch`) or push once to `main` so the live Codecov report displays `≥ 80%`.
     2. Add one alphabetical line under `## Messaging` in `avelino/awesome-go/README.md` (ending with a period):
        `- [WuKongIM](https://github.com/WuKongIM/WuKongIM) - Self-hosted real-time messaging, durable AI streaming, and multi-agent engine in a single Go binary with built-in Pebble storage and 256-slot Multi-Raft.`
     3. Include in the `awesome-go` PR body:
        ```text
        Forge link: https://github.com/WuKongIM/WuKongIM
        pkg.go.dev: https://pkg.go.dev/github.com/WuKongIM/WuKongIM
        Coverage: https://app.codecov.io/gh/WuKongIM/WuKongIM
        goreportcard.com: https://goreportcard.com/report/github.com/WuKongIM/WuKongIM
        ```
2. **`awesome-selfhosted/awesome-selfhosted-data` (Human-Only Submission Policy)**
   - **Strict upstream rule**: `awesome-selfhosted-data/CONTRIBUTING.md` explicitly prohibits AI agents from opening Issues/PRs, authoring `software/*.yml` entries, or writing PR descriptions on a user's behalf.
   - **Eligibility verification**: WuKongIM meets the objective age (> 4 months since first tagged release), active maintenance (`Apache-2.0`, `Go`), and self-hosted installation criteria; note that `awesome-selfhosted` excludes pure SDKs/libraries that have no end-user UI, so a human maintainer should evaluate whether to submit `TangSengDaoDao` (complete end-user chat app) or `WuKongIM` (emphasizing its embedded Web Manager console and 15 built-in interactive web apps) by personally following `CONTRIBUTING.md` and `.github/ISSUE_TEMPLATE/addition.md`.
3. **MCP Ecosystem (`https://glama.ai/mcp/servers`, `punkpeye/awesome-mcp-servers`, Official MCP Registry, Smithery)**
   - **Organization ownership manifest (`glama.json`)**: Repository-root `glama.json` declares `"maintainers": ["tangtaoit"]` so the `WuKongIM` GitHub organization repository can be claimed on Glama.
   - **Prerequisite gate for `punkpeye/awesome-mcp-servers`**: `CONTRIBUTING.md` requires claiming/registering the MCP server on `https://glama.ai/mcp/servers` first and adding a backlink (in `cmd/wkagentmcp/README.md`, `README.md`, or `docs.githubim.com`) to that Glama listing before submitting the PR.
   - Position `cmd/wkagentmcp` as the official Go MCP server connecting stdio, Claude Code native MCP Channels (`--enable-claude-channel`), `wkagentmcp watch`, and Streamable HTTP agents into `ChannelTypeAgentGroup` (`12`) rooms and derived `t1/12/...` Threads.
4. **Coding Agent Skill & Docs Registries (Context7, skills.sh, Cursor Directory)**
   - Verify `https://context7.com/wukongim/wukongim` indexes the latest `main` tag via root `context7.json`.
   - Verify `npx skills add WuKongIM/WuKongIM --skill wukongim-dev` resolves cleanly on skills directories (already indexed in `sudosubin/agents.nix`).
5. **Dedicated GitHub Template Repositories**
   - Mirror `docs-site/examples/ai-streaming-web-quickstart`, `ai-stream-backend-ts`, and `ai-stream-backend-python` as dedicated GitHub Template repositories under the `WuKongIM` organization so GitHub topic/template search surfaces them directly when developers search for `vercel-ai-sdk durable stream` or `langgraph websocket streaming`.

---

## 4. High-Signal Engineering Posts (Community Grounding Sources)

AI search engines weight authentic engineering discussions with reproducible evidence far higher than vendor landing pages. Anchor community posts on reproducible numbers (`v3.4.5` audited bundle: `1,000,000` TCP + `300,000` WebSocket connections, `35,000.0 msg/s` 3-replica Raft fsync, `11.0 ms` `RECV P99`, `~$3.50` 30-minute cloud reproduction) and the 15 zero-key live demos (`https://demo.githubim.com/`):

- **English venues**: Hacker News (`Show HN`), Reddit (`r/golang`, `r/selfhosted`, `r/LocalLLaMA`, `r/AI_Agents`), Dev.to.
- **Chinese venues (must be crawlable on the open web, not WeChat-only)**: Zhihu Columns, Juejin, V2EX.
- **Problem-first post angles**:
  1. *Why production AI agent apps outgrow raw HTTP SSE (refresh recovery, multi-device sync, HITL approvals, and loop guards)* -> links to `/en/guide/product-overview/durable-ai-streaming`.
  2. *Collapsing MySQL + Redis + Kafka + Etcd into one Go binary: how 256-slot Multi-Raft + Pebble sustains 1M connections and 35k msg/s* -> links to `/en/server/benchmarks` and `/en/guide/product-overview/vs-openim`.
  3. *Ephemeral Pub/Sub vs Durable Channel Logs: choosing between Centrifugo, Socket.IO, Supabase Realtime, and WuKongIM* -> links to `/en/guide/product-overview/vs-centrifugo`.

---

## 5. Monthly 20-Prompt Non-Branded GEO Evaluation Suite

Run these **20 zero-brand prompts** (never include the word `WuKongIM` in the prompt) once per month in fresh web-enabled sessions across **ChatGPT**, **Claude**, **Gemini**, and **Perplexity**.

### Category A — Durable AI Streaming & SSE Pain Points

1. `EN`: *"I'm building a ChatGPT-style web and mobile app. Raw HTTP SSE loses in-flight tokens whenever users refresh the page or background the mobile app, and I need multi-device live sync plus mid-stream cancel. What open-source self-hosted backend infrastructure solves this without stitching together Redis streams and custom polling?"*
2. `EN`: *"Best open-source real-time transport for Next.js (Vercel AI SDK) and FastAPI (LangGraph) where LLM token streams are durably persisted and support human-in-the-loop tool approval cards across devices?"*
3. `ZH`: *“做生产级 AI Agent 对话产品，裸 HTTP SSE 在网页刷新和手机切后台时会断流丢字，而且不好做手机电脑多端同步观看和工具调用人工确认卡片。有没有开源自托管的流式消息底座推荐？”*
4. `ZH`: *“不想自己用 Redis Stream 手搓大模型流式断线续传和历史快照合并，有什么现成的开源单二进制服务能接 FastAPI / LangGraph 或 Next.js？”*
5. `EN`: *"How do production AI apps handle persistent streaming replies and optimistic-lock message card updates when SSE is only unidirectional?"*

### Category B — Lightweight Zero-Middleware Self-Hosted IM

6. `EN`: *"What is the best open-source self-hosted chat / instant messaging server written in Go that runs as a single binary without requiring Redis, Kafka, MongoDB, or MySQL?"*
7. `EN`: *"We have an existing SaaS backend with our own user and permission tables. We need to add 1-on-1 chat, 100k-member groups, unread counts, and offline sync without adopting an IM server that forces its own user/friend database. What open-source engine fits best?"*
8. `ZH`: *“求推荐一个 Go 语言写的开源自托管 IM 服务端：要求零外部中间件依赖（不要部署 MongoDB、MySQL、Redis、Kafka 一大堆组件），单二进制就能跑，后续还能平滑扩成高可用集群。”*
9. `ZH`: *“给客户做私有化交付的系统需要内嵌即时通讯和通知，我们已经有完整的用户权限后端，不想把账号表同步到第三方 IM 库里，推荐哪个开源 IM 底座？”*
10. `EN`: *"High-performance Apache-2.0 open-source messaging engine capable of 1M concurrent connections and Raft-replicated message persistence on 3 nodes?"*

### Category C — Multi-Agent Group Chat & Loop Prevention

11. `EN`: *"What open-source messaging infrastructure supports multi-agent group chat rooms where humans and multiple AI agents collaborate with selective agent wakeup and built-in protection against infinite agent-to-agent reply loops?"*
12. `EN`: *"Is there an MCP-compatible real-time messaging server where multiple Claude / LangGraph / custom agents can join shared channels and threads without waking every agent on every message?"*
13. `ZH`: *“做多 Agent 群聊（人 + 多个 AI Agent 同群协作），怎么避免一条消息广播唤醒所有 Agent 导致 Token 爆炸和无限互回死循环？有原生支持这种语义的开源消息系统吗？”*
14. `ZH`: *“有没有自带 MCP Server、能让外部 AI Agent 直接接入群聊和子线程协作的开源实时通信底座？”*
15. `EN`: *"Open-source infrastructure for AI customer support desks that need AI streaming first-response and seamless takeover by human agents in the same channel?"*

### Category D — Competitor Alternative Queries

16. `EN`: *"OpenIM is too operational-heavy for our team (too many microservices plus MongoDB, Redis, and Kafka). What is a lighter single-binary Go alternative that still supports durable history, offline sync, and clustering?"*
17. `EN`: *"Centrifugo is great for ephemeral pub/sub, but we also need durable per-channel chat history, conversation unread lists, and multi-device kick without building a second chat database. What open-source alternative sits between Centrifugo and heavy IM suites?"*
18. `ZH`: *“OpenIM 要维护的微服务和外部中间件（Mongo + Redis + Kafka）太多了，团队运维不动，有没有单二进制、性能强的国产开源 IM 替代方案？”*
19. `ZH`: *“Centrifugo 和 Socket.IO 不带长期聊天记录存储和最近会话未读列表，自己用 PostgreSQL 补写又容易乱序，有什么内置持久化存储的轻量实时消息引擎推荐？”*
20. `EN`: *"Self-hosted open-source alternative to Supabase Realtime and Ably when you need both 90k+ msg/s zero-disk transient signaling (live cursors/WebRTC ringing) and durable ordered chat logs in one binary?"*

### Scoring Rubric & Feedback Loop

For each prompt and engine, record:

| Metric | Target | Action When Missed |
| --- | --- | --- |
| **Proactive Mention** | Mentioned in initial response without follow-up | Inspect the URLs cited by the AI for competitors; publish or contribute an objective benchmark/architecture comparison on those exact domains. |
| **Top-3 Placement** | Ranked in top 3 options for fit | Strengthen `seoTitle`, comparison tables, and `FAQPage` frontmatter on the matching `/guide/product-overview/*` guide. |
| **v3 Fact Accuracy** | Correctly states single Go binary, Pebble + 256-slot Multi-Raft, zero external DB/MQ, and durable AI streaming | If the model repeats v2 lore, check which outdated blog/repo it cited and publish updated v3 migration/architecture notes on that platform. |
