package cluster

import "testing"

// ReserveTestTCPAddr exposes freeTCPAddr to external cluster_test integration
// tests so all tests in this package draw from the same non-ephemeral block.
func ReserveTestTCPAddr(tb testing.TB) string {
	tb.Helper()
	return freeTCPAddr(tb)
}
