package cluster

import (
	"net"
	"strconv"
	"sync"
	"testing"
)

func TestFreeTCPAddrReservesDistinctNonEphemeralPorts(t *testing.T) {
	seen := make(map[string]struct{}, 64)
	for range 64 {
		addr := freeTCPAddr(t)
		host, rawPort, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatalf("SplitHostPort(%q) error = %v", addr, err)
		}
		if host != "127.0.0.1" {
			t.Fatalf("host = %q, want 127.0.0.1", host)
		}
		port, err := strconv.Atoi(rawPort)
		if err != nil {
			t.Fatalf("Atoi(%q) error = %v", rawPort, err)
		}
		if port < testLoopbackPortStart || port >= testLoopbackPortStart+testLoopbackPortCount {
			t.Fatalf("port = %d, want non-ephemeral [%d, %d)", port, testLoopbackPortStart, testLoopbackPortStart+testLoopbackPortCount)
		}
		if _, dup := seen[addr]; dup {
			t.Fatalf("duplicate address reserved: %s", addr)
		}
		seen[addr] = struct{}{}
	}
}

func TestFreeTCPAddrConcurrentAllocationsAreDistinct(t *testing.T) {
	const workers = 16
	const perWorker = 4
	results := make(chan string, workers*perWorker)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for range perWorker {
				results <- freeTCPAddr(t)
			}
		}()
	}
	wg.Wait()
	close(results)

	seen := make(map[string]struct{}, workers*perWorker)
	for addr := range results {
		if _, dup := seen[addr]; dup {
			t.Fatalf("concurrent duplicate address reserved: %s", addr)
		}
		seen[addr] = struct{}{}
	}
}

func TestFreeTCPAddrSkipsOccupiedPort(t *testing.T) {
	first := freeTCPAddr(t)
	_, rawPort, err := net.SplitHostPort(first)
	if err != nil {
		t.Fatalf("SplitHostPort(%q) error = %v", first, err)
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil {
		t.Fatalf("Atoi(%q) error = %v", rawPort, err)
	}
	nextAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port+1))
	ln, err := net.Listen("tcp", nextAddr)
	if err != nil {
		// If port+1 happened to be a block boundary or already busy, simply ensure
		// freeTCPAddr still returns a bindable distinct port.
		second := freeTCPAddr(t)
		if second == first {
			t.Fatalf("expected distinct address after %s", first)
		}
		return
	}
	defer ln.Close()

	second := freeTCPAddr(t)
	if second == nextAddr {
		t.Fatalf("freeTCPAddr returned occupied address %s", nextAddr)
	}
}
