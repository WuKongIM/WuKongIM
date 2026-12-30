# WuKongIM v3 HTTP API, Protocol Dictionaries & Machine Contracts

## 1. Canonical Machine-Readable Endpoints

| Artifact | Canonical URL | Purpose |
| --- | --- | --- |
| LLM Documentation Index | `https://docs.githubim.com/llms.txt` | Structured v3 architecture preamble + bilingual documentation route index |
| Complete LLM Corpus | `https://docs.githubim.com/llms-full.txt` | Full text of all published v3 pages, protocol tables, and OpenAPI schemas |
| Per-Page Markdown | `https://docs.githubim.com/llms.mdx/{zh\|en}/{slug}/content.md` | Exact Markdown + contract supplement for one documentation page |
| Complete Product HTTP OpenAPI 3.1 | `https://docs.githubim.com/contracts/product-http.openapi.json` | All source-registered trusted-backend HTTP operations (`x-wukongim-trust`) |
| Operations HTTP OpenAPI 3.1 | `https://docs.githubim.com/contracts/operations-http.openapi.json` | `/healthz`, `/readyz`, `/metrics`, and `/top/v1/snapshot` |
| Outbound Webhooks OpenAPI 3.1 | `https://docs.githubim.com/contracts/webhooks.openapi.json` | `msg.before_send`, `msg.notify`, `msg.offline`, `user.onlinestatus`, `user.session.status`, `agent.loop_limit` |
| Gateway JSON-RPC Schema | `https://docs.githubim.com/contracts/json-rpc.experimental.schema.json` | Bounded JSON-RPC 2.0 WebSocket frame schemas (`connect`, `send`, `recv`, `recvack`, `event`, `ping`) |
| Compatibility Snapshot | `https://docs.githubim.com/compatibility.json` | Verified golden-path SDK/cluster/runtime metadata |

## 2. High-Frequency Product HTTP Operations (Trusted Backend Only)

| Operation | Method & Path | Critical Field Rules |
| --- | --- | --- |
| Readiness check | `GET /readyz` | Returns `200` `{"ready":true}` once Controller and 256 hash slots are ready (`503` while starting/draining). |
| Upsert device token | `POST /user/token` | `uid`, `token`, `device_flag` (`0` APP, `1` WEB, `2` PC, `99` SYSTEM), `device_level` (`0` Slave, `1` Master). |
| Discover Gateway route | `GET /route?uid=<uid>` / `POST /route` | Returns `tcp_addr`, `ws_addr`, and optional `wss_addr`. |
| Create/update Channel | `POST /channel` | Creates group (`2`) or AgentGroup (`12` with `member_specs` & `agent_group_policy`). |
| Add group subscribers | `POST /channel/subscriber_add` | `channel_id`, `channel_type`, `subscribers` (`minItems: 1`), optional `reset` (`0` or `1`). |
| Send durable/transient message | `POST /message/send` | `payload` MUST be Base64. Save `client_msg_no`. Read `message_idstr` (never 53-bit float `message_id`). Optional `setting` (`2` for `SettingStream`), `header` (`no_persist`, `sync_once`, `red_dot`), `agent_routing`. |
| Append AI stream / message event | `POST /message/event` | Requires committed base message with `setting=2` and matching `channel_id`, `channel_type`, `from_uid`, `client_msg_no`. Unique idempotent `event_id`. |
| Sync message event projection | `POST /message/event/sync` | Reconnect recovery for `stream.open`/`stream.delta`/`stream.finish` projections. |
| Edit message with optimistic lock | `POST /message/update` | In-place content update using decimal edit versions (`409` on version conflict). |
| Sync single-channel history | `POST /channel/messagesync` | `login_uid`, `channel_id`, `channel_type`, `start_message_seq`, `end_message_seq`, `limit` (`<= 10000`), `pull_mode`. |
| List conversations | `POST /conversation/list` | Paginated conversation list with `completed_coverage`, `tombstones_retained_since`, and `ConversationLastMessage` (`message_idstr`). |
| Inspect/update AgentGroup members | `GET /channel/members`, `POST /channel/member_attributes` | `limit` `1..256` on `GET`; `actor_kind` is immutable after creation (`409 actor_kind_immutable`). |

## 3. Protocol Dictionaries (Go Wire Authority)

### Channel Types

| Value | Constant | Typical Use |
| --- | --- | --- |
| `1` | `ChannelTypePerson` | 1v1 direct chat (`channel_id` is the peer UID; server normalizes pair storage) |
| `2` | `ChannelTypeGroup` | Standard group chat, AI assistant room, collaborative workspace |
| `3` | `ChannelTypeCustomerService` | Customer support desk |
| `4` / `5` | `ChannelTypeCommunity` / `ChannelTypeCommunityTopic` | Community and sub-topic channels |
| `6` / `7` / `8` | `ChannelTypeInfo` / `ChannelTypeData` / `ChannelTypeTemp` | Transient info, data, or temporary subscriber (`POST /tmpchannel/subscriber_set`) channels |
| `9` | `ChannelTypeLive` | High-fanout live room & barrage |
| `10` | `ChannelTypeVisitors` | Visitor session channel |
| `11` | `ChannelTypeAgent` | 1v1 human-to-agent channel |
| `12` | `ChannelTypeAgentGroup` | Multi-agent + human room with `actor_kind`, `wake_mode`, `read_only`, selective `wake_uids`, and loop guards |
| `13` | `ChannelTypeThread` | Derived sub-discussion thread (canonical ID `t1/<parent_type>/<parent_id>/<root_msg_no>`) |

### Message Header Bits & Settings

- **Header flags**: `NoPersist` (bit `0` — pure transient signaling/cursors, 0 disk writes), `RedDot` (bit `1` — unread badge increment), `SyncOnce` (bit `2` — command message consumed via `/message/sync` + `/message/syncack`), `DUP` (bit `3` — duplicate delivery indicator).
- **Setting bitmask**:
  - `SettingStream = 2` (`1 << 1`): marks a durable base message as an active stream anchor for `POST /message/event`.
  - `SettingTopic = 8` (`1 << 3`), `SettingNoEncrypt = 16` (`1 << 4`), `SettingSignal = 32` (`1 << 5`), `SettingReceiptEnabled = 128` (`1 << 7`).

### Common `reason_code` & HTTP Failure Diagnostics

- `reason_code = 1` (`ReasonSuccess`): Quorum-committed or connection authenticated.
- `reason_code = 2` (`ReasonAuthFail`): Token mismatch on Gateway `CONNECT`; re-provision via `POST /user/token` with matching `device_flag`.
- `reason_code = 4` (`ReasonInBlacklist`) / `reason_code = 13` (`ReasonNotAllowSend`): Sender blocked by denylist, send-ban, or `read_only=true`.
- `reason_code = 31` (`ReasonAgentLoopLimitExceeded`): `ChannelTypeAgentGroup` hit `max_consecutive_agent_turns` or `max_hop_depth`; pause automatic agent retries until a `human` member sends a message.
- HTTP `400`: Invalid JSON, unencoded non-Base64 `payload`, missing `client_msg_no`/`event_id`, or `GET /channel/members` `limit > 256`.
- HTTP `409`: Optimistic-lock conflict on `/message/update` or `actor_kind_immutable` on AgentGroup member update.
- HTTP `503` (`MaintenanceError` / `RetryRequiredError`): Node not ready yet, slot leader election in flight, or `restore maintenance is active`; back off and retry idempotently with the same `client_msg_no` / `event_id`.
