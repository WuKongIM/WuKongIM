package multiraft

import (
	"bytes"
	"testing"

	"go.etcd.io/raft/v3/raftpb"
)

func TestCloneMessageMultiEntryPayloadCapacityIsolation(t *testing.T) {
	t.Parallel()

	orig := raftpb.Message{
		Type:    raftpb.MsgApp,
		From:    1,
		To:      2,
		Term:    3,
		Context: []byte("ctx-1"),
		Entries: []raftpb.Entry{
			{Term: 3, Index: 10, Data: []byte("alpha")},
			{Term: 3, Index: 11, Data: nil},
			{Term: 3, Index: 12, Data: []byte("bravo")},
			{Term: 3, Index: 13, Data: []byte("charlie")},
		},
	}

	for _, storageMode := range []bool{false, true} {
		var cloned raftpb.Message
		if storageMode {
			cloned = cloneStorageMessage(orig)
		} else {
			cloned = cloneMessage(orig, true)
		}
		// Appending to entry 0 must never overwrite entry 2's backing memory.
		cloned.Entries[0].Data = append(cloned.Entries[0].Data, 'X', 'Y', 'Z')
		if !bytes.Equal(cloned.Entries[2].Data, []byte("bravo")) {
			t.Fatalf("storageMode=%v entry[0] append clobbered entry[2]: %q", storageMode, cloned.Entries[2].Data)
		}
		if cloned.Entries[1].Data != nil {
			t.Fatalf("storageMode=%v expected nil entry[1].Data, got %q", storageMode, cloned.Entries[1].Data)
		}
		cloned.Entries[2].Data[0] = 'Z'
		if !bytes.Equal(orig.Entries[2].Data, []byte("bravo")) {
			t.Fatalf("storageMode=%v mutation leaked to original entry[2]", storageMode)
		}
	}
}

func BenchmarkCloneMessageMultiEntry(b *testing.B) {
	msg := raftpb.Message{
		Type:    raftpb.MsgApp,
		From:    1,
		To:      2,
		Term:    3,
		Entries: make([]raftpb.Entry, 8),
	}
	for i := range msg.Entries {
		msg.Entries[i] = raftpb.Entry{Term: 3, Index: uint64(i + 1), Data: bytes.Repeat([]byte{byte(i + 1)}, 128)}
	}
	b.Run("cloneMessage", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = cloneMessage(msg, true)
		}
	})
	b.Run("cloneStorageMessage", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = cloneStorageMessage(msg)
		}
	})
}
