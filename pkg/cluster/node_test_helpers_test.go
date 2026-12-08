package cluster

import (
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
)

const (
	// Keep test listener ports outside Linux (32768-60999) and macOS
	// (49152-65535) ephemeral outbound ranges while sharing the same block
	// partitioning as test/e2e/suite/ports.go so concurrent test binaries claim
	// disjoint blocks via their sentinel listeners.
	testLoopbackPortStart      = 20000
	testLoopbackPortCount      = 10000
	testLoopbackPortBlockCount = 32
	testLoopbackPortBlockSize  = testLoopbackPortCount / testLoopbackPortBlockCount
)

var testLoopbackPortCursor atomic.Uint32

var testLoopbackPortLease struct {
	once sync.Once

	// sentinel stays bound for the lifetime of the test process so other test
	// processes cannot claim the same port block.
	sentinel net.Listener
	start    int
	count    int
	err      error
}

func validNodeConfig(t *testing.T) Config {
	t.Helper()
	return Config{NodeID: 1, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir()}
}

func reserveTestLoopbackPortBlock() (int, int, error) {
	testLoopbackPortLease.once.Do(func() {
		firstBlock := os.Getpid() % testLoopbackPortBlockCount
		var lastErr error
		for offset := range testLoopbackPortBlockCount {
			block := (firstBlock + offset) % testLoopbackPortBlockCount
			sentinelPort := testLoopbackPortStart + block*testLoopbackPortBlockSize
			sentinelAddr := fmt.Sprintf("127.0.0.1:%d", sentinelPort)
			listener, err := net.Listen("tcp", sentinelAddr)
			if err != nil {
				lastErr = err
				continue
			}
			testLoopbackPortLease.sentinel = listener
			testLoopbackPortLease.start = sentinelPort + 1
			testLoopbackPortLease.count = testLoopbackPortBlockSize - 1
			return
		}
		testLoopbackPortLease.err = fmt.Errorf("reserve loopback port block: exhausted %d blocks: %w", testLoopbackPortBlockCount, lastErr)
	})
	return testLoopbackPortLease.start, testLoopbackPortLease.count, testLoopbackPortLease.err
}

func freeTCPAddr(tb testing.TB) string {
	tb.Helper()
	blockStart, blockCount, err := reserveTestLoopbackPortBlock()
	if err != nil {
		tb.Fatal(err)
	}
	var lastErr error
	for range blockCount {
		port := blockStart + int(testLoopbackPortCursor.Add(1)-1)%blockCount
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			lastErr = err
			continue
		}
		if err := ln.Close(); err != nil {
			tb.Fatal(err)
		}
		return addr
	}
	tb.Fatalf("reserve loopback address: exhausted process block of %d ports: %v", blockCount, lastErr)
	return ""
}

func nodeControlSnapshot() control.Snapshot {
	return control.Snapshot{
		Revision:     1,
		ControllerID: 1,
		Nodes: []control.Node{
			{NodeID: 1, Addr: "127.0.0.1:1001", Roles: []control.Role{control.RoleData}, Status: control.NodeAlive},
			{NodeID: 2, Addr: "127.0.0.1:1002", Roles: []control.Role{control.RoleData}, Status: control.NodeAlive},
			{NodeID: 3, Addr: "127.0.0.1:1003", Roles: []control.Role{control.RoleData}, Status: control.NodeAlive},
		},
		Slots:     []control.SlotAssignment{{SlotID: 1, DesiredPeers: []uint64{1, 2, 3}, ConfigEpoch: 1, PreferredLeader: 1}},
		HashSlots: control.HashSlotTable{Revision: 1, Count: 4, Ranges: []control.HashSlotRange{{From: 0, To: 3, SlotID: 1}}},
	}
}

func waitUntil(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met before deadline")
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
