# Message Thread API and Channel Contract

Server design and API specification for native WuKongIM v3 Message Threads ([issue #1159](https://github.com/WuKongIM/WuKongIM/issues/1159)).

A Message Thread is modeled as an independent derived channel with `channel_type = 13` (`ChannelTypeThread`), routing messages on the cluster's standard 256 Hash Slots without creating subscriber lists or recent-conversation records.

## Derived Channel Identity (`channel_type = 13`)

Thread channels only attach to persistent messages in **Person/DM (`1`)** and **Group (`2`)** parent channels. Nested threads (attaching a thread to a message inside `channel_type = 13`) are rejected.

### Encoding Format

```text
t1/<parent_channel_type>/<root_message_id>/<base64_raw_url(parent_channel_id)>
```

- `t1`: Fixed format prefix (`ChannelTypeThread = 13`).
- `parent_channel_type`: `1` (Person) or `2` (Group).
- `root_message_id`: Canonical non-zero decimal `uint64` message ID of the root message inside the parent channel.
- `base64_raw_url(parent_channel_id)`: Unpadded URL-safe Base64 encoding of the parent channel ID (`max 1024 bytes` total encoded Thread ChannelID; cannot itself be a command or thread channel ID).

### Person (DM) Normalization and Projection

- **Storage and 256-Slot Routing**: Always use canonical `uidA@uidB` ordering for Person parents so both participants route to the same Slot and Thread Channel.
- **Entry and Viewer Projection**: Callers can pass the peer UID as the parent ID in `POST /channel/thread/summaries` or `POST /message/send` sugar, or pass a peer-projected `t1/1/<root_id>/<base64_raw_url(peer_uid)>` ID in TCP/HTTP `SEND` and `/channel/messagesync`. Outbound `RECV`, `/channel/messagesync`, `/channel/messagesyncbatch`, `/channel/messageupdates`, `POST /channel/thread/summaries`, and HTTP `thread_channel_id` responses project the parent ID back to the peer UID for each recipient/caller.

## Sending Thread Replies

### 1. Native WKProto (`TCP` / `WebSocket`) and HTTP (`POST /message/send`)

Clients and backends send directly to `channel_type = 13` with the encoded `channel_id`. Permission checks, send-ban/blacklist/whitelist rules, disband checks, and DM participant validation evaluate dynamically against the parent channel.

### 2. HTTP Syntax Sugar (`POST /message/send`)

Backends can also pass the parent channel (`channel_id` + `channel_type` `1` or `2`) together with `thread_root_message_id` (canonical positive decimal `uint64` string):

```json
{
  "from_uid": "alice",
  "channel_id": "team-room",
  "channel_type": 2,
  "thread_root_message_id": "987654321",
  "client_msg_no": "reply-1",
  "payload": "cmVwbHktMQ=="
}
```

Successful responses return `thread_channel_id` and `thread_channel_type: 13`:

```json
{
  "reason": 1,
  "message_id": 987654999,
  "message_seq": 1,
  "client_msg_no": "reply-1",
  "thread_channel_id": "t1/2/987654321/dGVhbS1yb29t",
  "thread_channel_type": 13
}
```

Passing `thread_root_message_id` when `channel_type` is already `13`, passing whitespace-only `thread_root_message_id`, or passing a non-canonical integer is rejected with HTTP `400`.

### Root Validation and Header Flags

- **Root Existence and Sender Visibility**: The persistent root message must exist on the parent channel (`rootSeq > max(JoinSeq - 1, DeletedToSeq)` when parent membership exists; system senders are exempt from the visibility floor). Otherwise `POST /message/send` returns HTTP `200` with `reason: 4` (`ReasonChannelNotExist`, matching legacy `/message/send` reason reporting) and WKProto `SENDACK` returns `ReasonChannelNotExist`.
- **`NoPersist` (`no_persist = 1`)**: Allowed for transient thread signals (such as typing indicators). Routed through parent channel authority so transient signals never create `TableIDChannelRuntimeMeta` rows on the thread channel.
- **`SyncOnce` / `RequestScoped`**: Rejected on `channel_type = 13`.

## Batch Thread Summaries (`POST /channel/thread/summaries`)

Clients fetch reply counts and optional latest-reply previews on demand per visible viewport/page using a single batch endpoint, avoiding per-message fanout requests or hot-actor wakeups.

### Request

```json
{
  "login_uid": "alice",
  "channel_id": "team-room",
  "channel_type": 2,
  "root_message_ids": ["987654321", "987654322"],
  "include_last_reply": 1
}
```

- `login_uid`: Required viewer UID. Subject to parent channel read permission (group membership / DM participation / non-disbanded check).
- `channel_id` & `channel_type`: Parent channel (`1` or `2`).
- `root_message_ids`: Required array of 1 to 200 canonical positive decimal message ID strings (deduplicated).
- `include_last_reply`: Optional integer (`0` or `1`, default `0`). When `1`, returns the latest non-deleted persistent reply in `last_reply` (including edit overlays).

### Response

```json
{
  "summaries": [
    {
      "root_message_id": "987654321",
      "thread_channel_id": "t1/2/987654321/dGVhbS1yb29t",
      "thread_channel_type": 13,
      "reply_count": 2,
      "last_reply_seq": 2,
      "last_reply": {
        "message_id": 987654999,
        "message_idstr": "987654999",
        "message_seq": 2,
        "channel_id": "t1/2/987654321/dGVhbS1yb29t",
        "channel_type": 13,
        "from_uid": "bob",
        "payload": "..."
      }
    }
  ]
}
```

- Response includes HTTP header `X-WK-Content-Epoch` so callers displaying `last_reply` can pass `expected_content_epoch` to `POST /message/update`.
- Roots with zero persistent replies, missing roots, or roots at or below the caller's parent visibility floor (`max(JoinSeq - 1, DeletedToSeq)`) are omitted from `summaries`.
- Reads execute directly against persisted disk state on each Thread's 256-Slot leader under restore admission, keeping cold threads unactivated in memory.

## History Sync, Lookup, and Message Edits

- `POST /channel/messagesync`, `POST /channel/messagesyncbatch`, and `POST /messages`: Support `channel_type = 13`. Caller authorization and visibility verify that the parent root message seq exceeds the caller's parent visibility floor (`max(JoinSeq - 1, DeletedToSeq)`); once verified, the Thread channel is scanned from `message_seq = 1` (never applying parent seq floors to Thread seqs).
- `POST /message/update`, `POST /channel/messageupdates`, and online `message_updated` WebSocket/TCP hints: Supported on Thread replies. `POST /message/update` validates DM participation, thread identity, parent non-disband state, and `X-WK-Content-Epoch` (following trusted backend edit semantics); `POST /channel/messageupdates` enforces parent membership and root visibility floor (`max(JoinSeq - 1, DeletedToSeq)`). Parent channel clear-history advances the parent visibility floor, hiding both the root message and its thread for that user.

## Zero-Conversation and Management Invariants

- **Zero Recent Conversations**: `channel_type = 13` never writes `TableIDSubscriber` or `TableIDUserChannelMembership` rows (enforced in both usecases and `pkg/db/meta` storage guards). `POST /conversation/list` and `POST /conversation/sync` exclude `channel_type = 13`.
- **Rejected Conversation/Channel Mutations**: `POST /conversations/setUnread`, `POST /conversations/delete`, `POST /conversations/clearUnread`, `POST /conversations/activate`, `POST /channel`, `POST /channel/info`, `POST /channel/subscriber_add`, `POST /channel/subscriber_remove`, `POST /channel/subscriber_remove_all`, `POST /channel/delete`, `POST /channel/send_ban`, and `POST /channel/blacklist_*` / `POST /channel/whitelist_*` / `POST /message/cmd/bind` mutations all reject `channel_type = 13`.

## Client Guidance and Rolling Upgrade Gate

- **Client Refresh Pattern**: Maintain parent timeline rendering normally; call `POST /channel/thread/summaries` for visible messages on initial screen load and reconnect, and optimistically increment local `reply_count` / `last_reply` when receiving realtime `RECV` frames with `channel_type = 13`.
- **Rolling Upgrade Gate**: Because legacy nodes do not recognize `ChannelTypeThread = 13` or non-activating Thread summary reads, **upgrade all cluster nodes before enabling `channel_type = 13` client or API traffic**. There are no breaking wire-frame or storage-encoding changes for existing channels (`1`, `2`, etc.).
