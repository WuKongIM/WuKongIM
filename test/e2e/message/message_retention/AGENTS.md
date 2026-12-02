# message_retention AGENTS

This scenario proves `cmd/wukongim` treats manager message retention as a
cluster-authoritative logical Channel compaction boundary and that enabled
physical cleanup removes retained local message-log rows without resurrecting
them after leader restart.

## Run

```bash
WK_E2E_MESSAGE_RETENTION_REPORT=/absolute/report.json GOWORK=off go test -tags=e2e ./test/e2e/message/message_retention -count=1 -timeout 2m -p=1
```

Setting `WK_E2E_MESSAGE_RETENTION_REPORT` is optional; when set, `TestSingleNodeClusterColdChannelRetentionAfterRestart` writes its reproducible JSON report to that path.

## Rules

- Keep behavior assertions black-box through public HTTP APIs.
- Physical row cleanup may be inspected through supported read-only message
  store adapters after the inspected node is stopped.
- Cover both single-node cluster restarts and static three-node clusters with manager HTTP enabled on every node.
- Submit retention from a non-channel-leader manager node to cover RPC
  forwarding.
- Verify each node's manager message page hides retained messages before and
  after restarting the channel leader.
- After restarting a Channel leader, wait on public manager evidence for an
  active, unfenced Channel with no migration task and a healthy schedulable
  leader before issuing the post-restart SEND.
- Verify cold/unloaded channels (single-node cluster restart and concurrent
  three-node restart without failover) evaluate `dry_run`, advance boundaries
  (including `through_seq == LEO`), physically clean up both leader and
  followers in Pebble, and fail closed (`min_isr_match_offset`) when an ISR
  follower is offline.
