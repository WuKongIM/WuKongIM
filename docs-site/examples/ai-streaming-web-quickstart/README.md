# Full-Stack AI Streaming Web Quickstart (`WuKongIM v3` + `easyjssdk@2.0.5`)

Minimal full-stack blueprint showing how to build a **ChatGPT-style streaming web app** on WuKongIM v3 with **durable streaming replies**, a live **Stop Generating** button (`AbortController` → `stream.cancel` → `stream.finish`), and **zero-loss page-refresh recovery** (`/channel/messagesync` `event_summary_mode: "full"`).

Works out of the box with a built-in streaming simulator (no LLM API key required), or set `OPENAI_API_KEY` (and optional `OPENAI_BASE_URL` / `OPENAI_MODEL`) to stream any OpenAI-compatible model (OpenAI, DeepSeek, Groq, Ollama, vLLM, OpenRouter).

## Architecture

- **Browser (`public/index.html`, `public/app.mjs`, `src/client/stream-state.mjs`)**: Connects directly to the WuKongIM Gateway WebSocket via `easyjssdk@2.0.5` (`WKIMEvent.Message` + `WKIMEvent.CustomEvent`) — never touches `:5001` or LLM keys.
- **Trusted Backend BFF (`src/server/bff.mjs`, `src/server/main.mjs`, `src/server/openai-stream.mjs`)**: Loopback-fenced Node.js server using `@wukongim/ai-stream-backend` (`WuKongBackendClient.pipeTextStream`) for token provisioning, group setup, micro-batched streaming, mid-stream cancellation, and reconnect history sync.

## Run in 3 Commands

```bash
# 1. Start a zero-config 256-slot WuKongIM single-node cluster
wukongim dev

# 2. Install easyjssdk@2.0.5 and start the local BFF + Web UI
cd docs-site/examples/ai-streaming-web-quickstart
npm install
npm start
```

Open `http://127.0.0.1:4173`, send a prompt, click **Stop Generating** mid-reply, and **reload the page** to verify persisted history recovery.

## Run Tests

```bash
npm run check
```
