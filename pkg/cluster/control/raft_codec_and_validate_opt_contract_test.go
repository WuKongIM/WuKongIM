package control

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"
	"time"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/stretchr/testify/require"
	"go.etcd.io/raft/v3/raftpb"
)

func TestRaftCodecAndSnapshotValidateOptContract(t *testing.T) {
	t.Run("encode_and_decode_raft_batch_byte_exact_and_roundtrip", func(t *testing.T) {
		cases := []struct {
			name     string
			messages []raftpb.Message
		}{
			{
				name:     "nil_slice",
				messages: nil,
			},
			{
				name:     "empty_slice",
				messages: []raftpb.Message{},
			},
			{
				name: "single_heartbeat",
				messages: []raftpb.Message{
					{
						Type:   raftpb.MsgHeartbeat,
						To:     2,
						From:   1,
						Term:   7,
						Commit: 42,
					},
				},
			},
			{
				name: "heartbeat_resp_with_context_and_empty_slices",
				messages: []raftpb.Message{
					{
						Type:       raftpb.MsgHeartbeatResp,
						To:         1,
						From:       3,
						Term:       7,
						LogTerm:    6,
						Index:      100,
						Entries:    []raftpb.Entry{},
						Commit:     99,
						Vote:       1,
						Reject:     true,
						RejectHint: 98,
						Context:    []byte{0x00, 0x01, '"', '\\', '<', '>', '&', 0xff, 'a', 'b', 'c'},
						Responses:  []raftpb.Message{},
					},
				},
			},
			{
				name: "empty_context_non_nil",
				messages: []raftpb.Message{
					{
						Type:    raftpb.MsgReadIndex,
						To:      1,
						From:    2,
						Term:    9,
						Context: []byte{},
					},
				},
			},
			{
				name: "multi_message_scalar_batch_max_uint64",
				messages: []raftpb.Message{
					{
						Type:       raftpb.MsgAppResp,
						To:         1,
						From:       2,
						Term:       ^uint64(0),
						LogTerm:    123456789012345,
						Index:      987654321098765,
						Commit:     111,
						Vote:       222,
						Reject:     false,
						RejectHint: ^uint64(0) - 1,
					},
					{
						Type:    raftpb.MsgHeartbeat,
						To:      1,
						From:    3,
						Term:    4,
						Commit:  8,
						Context: []byte("read-ctx-1"),
					},
				},
			},
			{
				name: "non_scalar_entries_fallback",
				messages: []raftpb.Message{
					{
						Type:    raftpb.MsgApp,
						To:      2,
						From:    1,
						Term:    5,
						LogTerm: 4,
						Index:   10,
						Commit:  9,
						Entries: []raftpb.Entry{
							{Term: 5, Index: 11, Type: raftpb.EntryNormal, Data: []byte("cmd-1")},
						},
					},
				},
			},
			{
				name: "non_scalar_snapshot_fallback",
				messages: []raftpb.Message{
					{
						Type: raftpb.MsgSnap,
						To:   3,
						From: 1,
						Term: 5,
						Snapshot: &raftpb.Snapshot{
							Data: []byte("snap-payload"),
							Metadata: raftpb.SnapshotMetadata{
								Index: 50,
								Term:  5,
								ConfState: raftpb.ConfState{
									Voters: []uint64{1, 2, 3},
								},
							},
						},
					},
				},
			},
			{
				name: "non_scalar_responses_fallback",
				messages: []raftpb.Message{
					{
						Type: raftpb.MsgStorageAppend,
						To:   1,
						From: 1,
						Term: 2,
						Responses: []raftpb.Message{
							{Type: raftpb.MsgStorageAppendResp, To: 1, From: 1, Term: 2, Index: 3},
						},
					},
				},
			},
		}

		// Also verify every defined raftpb.MessageType value round-trips byte-identically.
		allTypes := make([]raftpb.Message, 0, len(raftpb.MessageType_name))
		for typ := range raftpb.MessageType_name {
			allTypes = append(allTypes, raftpb.Message{
				Type: raftpb.MessageType(typ),
				To:   2,
				From: 1,
				Term: uint64(typ) + 1,
			})
		}
		cases = append(cases, struct {
			name     string
			messages []raftpb.Message
		}{name: "all_message_types", messages: allTypes})

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				wantJSON, err := json.Marshal(tc.messages)
				require.NoError(t, err)
				wantWire := append(clusternet.PutHeader(nil, controlRPCVersion, controlKindRaftBatch), wantJSON...)

				gotWire, err := EncodeRaftBatch(tc.messages)
				require.NoError(t, err)
				require.True(t, bytes.Equal(wantWire, gotWire), "wire mismatch:\nwant=%s\ngot =%s", string(wantWire[2:]), string(gotWire[2:]))

				var wantDecoded []raftpb.Message
				require.NoError(t, json.Unmarshal(wantJSON, &wantDecoded))

				gotDecoded, err := DecodeRaftBatch(gotWire)
				require.NoError(t, err)
				require.True(t, reflect.DeepEqual(wantDecoded, gotDecoded), "decoded mismatch:\nwant=%#v\ngot =%#v", wantDecoded, gotDecoded)
			})
		}
	})

	t.Run("decode_raft_batch_fallback_and_malformed_inputs", func(t *testing.T) {
		validFallbackJSONs := []string{
			`[ { "type" : "MsgHeartbeat" , "to" : 2 , "from" : 1 , "term" : 3 , "snapshot" : null , "context" : "" } ]`,
			`[{"to":2,"type":8,"from":1,"term":4,"context":null,"entries":null,"responses":null}]`,
			`[{"type":8,"to":2,"from":1,"term":4,"unknownField":123}]`,
		}
		for _, raw := range validFallbackJSONs {
			var want []raftpb.Message
			require.NoError(t, json.Unmarshal([]byte(raw), &want))
			wire := append(clusternet.PutHeader(nil, controlRPCVersion, controlKindRaftBatch), raw...)
			got, err := DecodeRaftBatch(wire)
			require.NoError(t, err)
			require.True(t, reflect.DeepEqual(want, got), "raw=%s\nwant=%#v\ngot =%#v", raw, want, got)
		}

		invalidInputs := [][]byte{
			nil,
			{controlRPCVersion},
			{controlRPCVersion + 1, controlKindRaftBatch, '[', ']'},
			{controlRPCVersion, controlKindTaskRequest, '[', ']'},
			append(clusternet.PutHeader(nil, controlRPCVersion, controlKindRaftBatch), `[{"type":8`...),
			append(clusternet.PutHeader(nil, controlRPCVersion, controlKindRaftBatch), `[{"type":8}]trailing`...),
			append(clusternet.PutHeader(nil, controlRPCVersion, controlKindRaftBatch), `[{"type":8,"to":999999999999999999999999999}]`...),
			append(clusternet.PutHeader(nil, controlRPCVersion, controlKindRaftBatch), `[{"type":8,"context":"!!!not-base64!!!"}]`...),
			append(clusternet.PutHeader(nil, controlRPCVersion, controlKindRaftBatch), `[{"type":8,"reject":maybe}]`...),
			append(clusternet.PutHeader(nil, controlRPCVersion, controlKindRaftBatch), `[{"type":8,"to":01}]`...),
		}
		for i, input := range invalidInputs {
			_, err := DecodeRaftBatch(input)
			require.Error(t, err, "invalid input %d should fail", i)
		}
	})

	t.Run("raft_transport_send_small_and_large_grouping", func(t *testing.T) {
		var (
			mu       sync.Mutex
			received = make(map[uint64][]raftpb.Message)
			doneCh   = make(chan struct{}, 32)
		)
		sender := raftCaptureSender(func(ctx context.Context, nodeID uint64, kind uint8, payload []byte) error {
			require.Equal(t, clusternet.RPCControlRaft, kind)
			msgs, err := DecodeRaftBatch(payload)
			require.NoError(t, err)
			mu.Lock()
			received[nodeID] = append(received[nodeID], msgs...)
			mu.Unlock()
			doneCh <- struct{}{}
			return nil
		})
		tr := NewRaftTransportWithOptions(sender, RaftTransportOptions{
			WorkerCount:        2,
			QueueSizePerWorker: 16,
			Timeout:            time.Second,
		})
		defer tr.Stop()

		// Empty and To==0 messages should not trigger any send.
		tr.Send(nil)
		tr.Send([]raftpb.Message{{Type: raftpb.MsgHeartbeat, To: 0, From: 1}})

		// Single message fast path.
		tr.Send([]raftpb.Message{{Type: raftpb.MsgHeartbeat, To: 2, From: 1, Term: 1}})
		<-doneCh

		// Small multi-destination + multi-message-per-destination path (<= 8 msgs).
		tr.Send([]raftpb.Message{
			{Type: raftpb.MsgHeartbeat, To: 2, From: 1, Term: 2, Index: 1},
			{Type: raftpb.MsgHeartbeat, To: 3, From: 1, Term: 2, Index: 2},
			{Type: raftpb.MsgHeartbeat, To: 0, From: 1, Term: 2, Index: 99},
			{Type: raftpb.MsgAppResp, To: 2, From: 1, Term: 2, Index: 3},
		})
		<-doneCh
		<-doneCh

		// Large batch (> 8 msgs) map fallback path across 10 destinations.
		large := make([]raftpb.Message, 0, 12)
		for i := uint64(10); i < 20; i++ {
			large = append(large, raftpb.Message{Type: raftpb.MsgHeartbeat, To: i, From: 1, Term: 3, Index: i})
		}
		large = append(large,
			raftpb.Message{Type: raftpb.MsgAppResp, To: 10, From: 1, Term: 3, Index: 100},
			raftpb.Message{Type: raftpb.MsgHeartbeat, To: 0, From: 1, Term: 3, Index: 999},
		)
		tr.Send(large)
		for i := 0; i < 10; i++ {
			<-doneCh
		}

		mu.Lock()
		defer mu.Unlock()
		require.Len(t, received[2], 3)
		require.Equal(t, uint64(1), received[2][0].Term)
		require.Equal(t, uint64(1), received[2][1].Index)
		require.Equal(t, uint64(3), received[2][2].Index)
		require.Len(t, received[3], 1)
		require.Equal(t, uint64(2), received[3][0].Index)
		require.Len(t, received[10], 2)
		require.Equal(t, uint64(10), received[10][0].Index)
		require.Equal(t, uint64(100), received[10][1].Index)
		require.NotContains(t, received, uint64(0))
	})

	t.Run("snapshot_validate_failure_modes_small_and_large", func(t *testing.T) {
		validSmall := makeControlTestSnapshot(3, 12, 3)
		require.NoError(t, validSmall.Validate())

		// Large cluster (>16 nodes, >32 slots, >8 peers) exercises map fallback paths.
		validLarge := makeControlTestSnapshot(20, 40, 9)
		require.NoError(t, validLarge.Validate())

		// Verify error cases on small snapshot.
		mutate := func(fn func(*Snapshot)) error {
			cp := makeControlTestSnapshot(3, 12, 3)
			fn(&cp)
			return cp.Validate()
		}
		require.Error(t, mutate(func(s *Snapshot) { s.HashSlots.Count = 0 }))
		require.Error(t, mutate(func(s *Snapshot) { s.Nodes[0].NodeID = 0 }))
		require.Error(t, mutate(func(s *Snapshot) { s.Nodes = append(s.Nodes, s.Nodes[0]) }))
		require.Error(t, mutate(func(s *Snapshot) { s.Nodes[0].JoinState = "bogus" }))
		require.Error(t, mutate(func(s *Snapshot) { s.Slots[0].SlotID = 0 }))
		require.Error(t, mutate(func(s *Snapshot) { s.Slots = append(s.Slots, s.Slots[0]) }))
		require.Error(t, mutate(func(s *Snapshot) { s.Slots[0].DesiredPeers = nil }))
		require.Error(t, mutate(func(s *Snapshot) { s.Nodes[0].Roles = []Role{RoleController} }))
		require.Error(t, mutate(func(s *Snapshot) { s.Nodes[0].JoinState = NodeJoinStateJoining }))
		require.Error(t, mutate(func(s *Snapshot) { s.Slots[0].DesiredPeers = []uint64{1, 1, 2} }))
		require.Error(t, mutate(func(s *Snapshot) { s.Slots[0].PreferredLeader = 99 }))
		require.Error(t, mutate(func(s *Snapshot) { s.HashSlots.Ranges = nil }))
		require.Error(t, mutate(func(s *Snapshot) { s.HashSlots.Ranges[0].SlotID = 0 }))
		require.Error(t, mutate(func(s *Snapshot) { s.HashSlots.Ranges[0].SlotID = 999 }))
		require.Error(t, mutate(func(s *Snapshot) { s.HashSlots.Ranges[1].From++ }))
		require.Error(t, mutate(func(s *Snapshot) { s.HashSlots.Count = 257 }))
		require.Error(t, mutate(func(s *Snapshot) {
			s.Tasks = []ReconcileTask{{TaskID: "t1", SlotID: 999, Kind: TaskKindBootstrap, Step: TaskStepCreateSlot, Status: TaskStatusPending}}
		}))
		require.Error(t, mutate(func(s *Snapshot) {
			s.OpsMCP = &OpsMCPState{Enabled: true, OwnerNodeID: 999, Credentials: []OpsMCPCredential{{ID: "c1"}}}
		}))

		// Verify duplicate detection on large snapshot (>16 nodes, >32 slots, >8 peers).
		largeDupNode := makeControlTestSnapshot(20, 40, 9)
		largeDupNode.Nodes = append(largeDupNode.Nodes, largeDupNode.Nodes[19])
		require.Error(t, largeDupNode.Validate())

		largeDupSlot := makeControlTestSnapshot(20, 40, 9)
		largeDupSlot.Slots = append(largeDupSlot.Slots, largeDupSlot.Slots[39])
		require.Error(t, largeDupSlot.Validate())

		largeDupPeer := makeControlTestSnapshot(20, 40, 9)
		largeDupPeer.Slots[0].DesiredPeers[8] = largeDupPeer.Slots[0].DesiredPeers[0]
		require.Error(t, largeDupPeer.Validate())

		largeBadLeader := makeControlTestSnapshot(20, 40, 9)
		largeBadLeader.Slots[0].PreferredLeader = 19
		require.Error(t, largeBadLeader.Validate())
	})
}

type raftCaptureSender func(ctx context.Context, nodeID uint64, kind uint8, payload []byte) error

func (f raftCaptureSender) Send(ctx context.Context, nodeID uint64, kind uint8, payload []byte) error {
	return f(ctx, nodeID, kind, payload)
}

func makeControlTestSnapshot(nodeCount, slotCount, replicaCount int) Snapshot {
	nodes := make([]Node, nodeCount)
	for i := 0; i < nodeCount; i++ {
		nodes[i] = Node{
			NodeID:    uint64(i + 1),
			Addr:      "127.0.0.1:7000",
			Roles:     []Role{RoleController, RoleData},
			JoinState: NodeJoinStateActive,
		}
	}
	slots := make([]SlotAssignment, slotCount)
	for i := 0; i < slotCount; i++ {
		peers := make([]uint64, replicaCount)
		for j := 0; j < replicaCount; j++ {
			peers[j] = uint64(j + 1)
		}
		slots[i] = SlotAssignment{
			SlotID:          uint32(i + 1),
			DesiredPeers:    peers,
			PreferredLeader: peers[0],
		}
	}
	ranges := make([]HashSlotRange, 0, slotCount)
	const totalHashSlots = 256
	perSlot := totalHashSlots / slotCount
	rem := totalHashSlots % slotCount
	cur := uint16(0)
	for i := 0; i < slotCount; i++ {
		width := perSlot
		if i < rem {
			width++
		}
		ranges = append(ranges, HashSlotRange{
			From:   cur,
			To:     cur + uint16(width) - 1,
			SlotID: uint32(i + 1),
		})
		cur += uint16(width)
	}
	return Snapshot{
		Revision:  1,
		Nodes:     nodes,
		Slots:     slots,
		HashSlots: HashSlotTable{Count: totalHashSlots, Ranges: ranges},
	}
}
