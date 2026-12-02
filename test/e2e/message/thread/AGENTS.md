# Message Thread E2E

## Existing contract and scope

This scenario verifies native WuKongIM v3 message threads (`ChannelTypeThread = 13`)
against real `cmd/wukongim` processes through public WKProto TCP, WebSocket JSON-RPC,
and HTTP endpoints.

## Failure inventory (recorded before the test)

- WKProto TCP or HTTP `thread_root_message_id` sugar fails to create or route
  thread replies, or omits `thread_channel_id`/`thread_channel_type`.
- `NoPersist` thread messages materialize phantom runtime metadata and appear in
  `/channel/thread/summaries`.
- Thread messages pollute parent `/channel/messagesync`, `/conversation/list`, or
  `/conversation/sync` (previews, unread badges, or `ChannelType = 13` entries).
- `POST /channel/thread/summaries` miscounts replies when recovery barriers exist,
  omits `X-WK-Content-Epoch`, or fails when queried by the latest reply sender.
- Person (DM) thread IDs fail to converge across participants, leak wrong peer views,
  or allow non-participant spoofing.
- Parent permissions (membership, ban, denylist, disband), parent visibility floors
  (`JoinSeq`, `DeletedToSeq`), or domain guards (direct channel/conversation/cmdsync
  mutations on `type = 13`) fail open.
- Edits via `POST /message/update` on thread replies fail to notify parent subscribers,
  get dropped by `/channel/messageupdates` when parent `JoinSeq > 1`, or lose state across
  whole-cluster restart.

## Execution

Run across both single-node cluster and three-node cluster topologies (256 Hash Slots,
Token authentication enabled):

```sh
WK_E2E_THREAD_REPORT_DIR=/tmp/wk-thread-e2e GOWORK=off go test -tags=e2e ./test/e2e/message/thread -count=1 -timeout=6m -p=1 -v
```

`WK_E2E_THREAD_REPORT_DIR` controls where `report.json` is written (defaults to
`/tmp/wk-thread-e2e`). `WK_E2E_BINARY` may point at a prebuilt `cmd/wukongim` binary.
