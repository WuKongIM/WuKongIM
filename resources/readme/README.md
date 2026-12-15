# README visual assets

The banner is an illustration. All application screenshots are direct browser
captures of the repository's current embedded UIs, taken on **2026-10-02**.
Screenshots have only been exported or compressed; UI text and results were not
painted, replaced, or generated.

## Capture identity

- Server source: `3261bbf6755d8cd504731b76214588311976f00c`.
- Server build: `GOWORK=off go build -o /tmp/wukongim-readme-redesign-server ./cmd/wukongim`.
  This is a development build, not a released-package screenshot.
- Chat SDK: `wukongimjssdk@1.4.0-beta.1`; the other three demos use
  `easyjssdk@2.0.5`.
- Runtime: a loopback-only single-node cluster with 256 hash slots and client
  Token authentication enabled. Streaming and AI behavior use simulated models.
- Manager: a separate isolated single-node cluster with 256 hash slots,
  eight logical Slots, authentication enabled, and a dummy account with
  read permissions only. No administrative operations were performed.
- Desktop viewport: 1440 × 900. Mobile chat: 390 × 844.

| Asset | Captured state |
| --- | --- |
| `chat-demo-en.png`, `chat-demo.jpg` | Alice and Bob connected in independent browser contexts; both message directions verified in the actual English and Chinese UIs |
| `chat-demo-mobile-cn.webp` | Current mobile layout with synchronized history from the same test conversation |
| `stream-demo.webp` | Question sent through the SDK; simulated-model reply received and completed |
| `support-demo.webp` | Visitor handoff accepted; human agent reply received in the visitor UI |
| `agent-demo.webp` | Document retrieval completed; creating a test to-do awaits confirmation |
| `manager-nodes-en.jpg`, `manager-nodes-cn.jpg` | One alive, ready node with fresh reported health, viewed with read permissions (2026-10-02 capture) |
| `mqtt-demo.webp` | MQTT 5 Smart Store Demo: freezer alarm, remote cooling command, QoS 1 execution receipt, recovery, and IM colleague note (2026-12-02 capture from `9557e677a`) |
| `live-demo.webp` | Live Product Launch Demo: two live viewers exchanging transient barrages and likes with pinned host notice (2026-12-02 capture from `9557e677a`) |
| `swarm-demo.webp` | Multi-Agent Swarm Demo (`ChannelTypeAgentGroup = 12`): 4 live WS agents executing selective wakeup and `stream.finish` handoff chain (`hopDepth: 0->3`) with Chain Guard policy (2026-12-14 capture from `132b8627a` at `1024 × 640` lossless WebP) |
| `multidevice-demo.webp` | Multi-Device Sync & Kick Demo: 4 active terminals, cross-device sync, same-type Master kick (`presence_conflict`), and coexistence of PC and dual Web Slave tabs (2026-12-14 capture from `132b8627a` at `1024 × 640` lossless WebP) |
| `webhook-demo.webp` | Webhook Moderation & Offline Push Demo: HMAC-verified `msg.before_send` allow/redaction/rejection (`reason_code=200`) and `msg.offline` lockscreen push delivery (2026-12-14 capture from `132b8627a` at `1024 × 640` lossless WebP) |
| `collab-demo.webp` | Team Collab & Message Evolution Demo: `/message/update` edit (`v1`), `409 version_conflict` optimistic lock, derived `t1/2` Thread reply, and Event-Lane approval card (2026-12-14 capture from `132b8627a` at `1024 × 640` lossless WebP) |
| `groupguard-demo.webp` | Group Governance & Privacy Floor Demo: `JoinSeq` pre-join history isolation for newly joined member, announcement whitelist rejection (`code=13`), and denylist rejection (`code=4`) (2026-12-14 capture from `132b8627a` at `1024 × 640` lossless WebP) |
| `cmd-demo.webp` | SyncOnce CMD & Silent Push Demo: System UID `sync_once=1` commands updating order/banner/theme state, offline 3-CMD ordered replay + ACK, `no_persist=1` contrast, and zero chat inbox pollution (2026-12-14 capture from `132b8627a` at `1024 × 640` lossless WebP) |
| `whiteboard-demo.webp` | Realtime Collaborative Whiteboard Demo: dual-canvas WS sync with `no_persist=1` transient cursor/pulse frames (0 persisted) and durable `message_seq` vector strokes caught up after offline reconnect (2026-12-14 capture from `b020bfbc3` at `1024 × 640` lossless WebP) |
| `call-demo.webp` | Audio/Video Call Signaling Demo: 3 live WS terminals, active voice call with `no_persist=1` ICE pulses, Bob Phone answered while Bob PC stopped ringing via `sync_once=1` CMD with zero chat inbox pollution (2026-12-14 capture from `b020bfbc3` at `1024 × 640` lossless WebP) |
| `trace-demo.webp` | Message Trace X-Ray Demo: 5 real microsecond kernel stages from `/debug/diagnostics/trace` (`record_count=2` batching), `client_msg_no` reverse lookup banner, 8 Metadata Raft Slots grid, and live `/top/v1/snapshot` metrics (2026-12-14 capture from `b020bfbc3` at `1024 × 640` lossless WebP) |
| `manager-cluster-en.webp`, `manager-cluster-cn.webp` | Three-node loopback Raft cluster (`256` hash slots, `12` logical Slots, `3` replicas) viewed in English and Chinese Manager with read-only permissions (2026-12-02 capture at `1680 × 945`) |
| `manager-slots-en.webp`, `manager-slots-cn.webp` | Three-node Manager Slots view showing 256 hash-slot distribution, quorum status, leaders, and Raft log heights (2026-12-02 capture at `1680 × 945`) |
| `architecture-en.svg`, `architecture-cn.svg` | Vector architecture diagrams summarizing WuKongIM v3's single-binary core and zero external middleware design |
| `wukongim-hero.webp` | Precision Core 3:1 hero banner (`2400 × 800` WebP with transparent rounded corners, obsidian single-binary monolith, 5-node `W` topology, 256-slot Raft dial, and 4 protocol conduits) |

The asset hashes, dimensions, source identities, and verified states are recorded
in [capture-manifest.json](./capture-manifest.json). These captures do not qualify
a later release or imply that simulated models are live external services.

## Refresh the screenshots

1. Build the server from the intended source revision. Start the source launcher
   with `WK_DEMO_SERVER_BIN=/path/to/binary node demo/start.mjs --no-open`.
2. Use the actual launcher URLs. In independent browser contexts, connect the
   README's dummy Alice and Bob identities, send messages in both directions,
   and confirm the recipient receives each exact text before capture.
3. Capture English and Chinese chat separately, then mobile history. Start each
   remaining Demo through its UI; verify streaming completion, visitor handoff
   and human reply, or the pending tool confirmation before capture.
4. For Manager, start a separate loopback cluster with authentication enabled and
   a read-only dummy account. Confirm one node is alive and ready before capture.
5. Export screenshots directly from the browser. Keep PNG or use JPEG quality 94;
   use lossless WebP for the scenario previews. Preserve complete UI content.
6. Update the manifest and both READMEs together, inspect desktop/mobile layout
   and full-size links, then stop only the test processes created for capture.

## Banner specification

The current `wukongim-hero.webp` (`2400 × 800`, 3:1 aspect ratio, WebP `-q 94 -alpha_q 100 -m 6 -sharp_yuv` with transparent rounded corners) uses the **Precision Core** visual direction aligned with the v3 launch palette (`#090808` obsidian base, `#E8532A` / `#FF7E52` ember coral, `#FFBE78` amber gold, `#60A5FA` sky, `#36D399` emerald):

- **Left typographic anchor**: `SELF-HOSTED · ZERO EXTERNAL DEPS` eyebrow, `WuKongIM` wordmark (`WuKong` warm ivory + `IM` coral gradient), `Single-Binary Real-Time Engine.` subtitle, and capability legend (`Chat`, `AI Agents`, `Live`, `IoT`).
- **Right precision schematic**: exact 256-slot radial Raft dial (`000` / `064` / `128` / `192` cardinal markers and 3 balanced quorum leader arcs), four protocol conduits (`WKProto · TCP/WS`, `AI Stream · Swarm`, `Fanout · 100k`, `MQTT 5 · QoS 1`), and a central machined obsidian `ONE BINARY` core housing the illuminated 5-node `W` brand routing topology.
- **Rendering pipeline**: deterministic HTML/SVG rendered in headless Chrome at 2× sRGB (`2400 × 800`) and encoded via `cwebp` for crisp subpixel geometry on both GitHub Light and Dark themes.
