//go:build e2e

package suite

import (
	"context"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Failure inventory:
//  1. If one loopback HTTP readiness probe stalls (e.g., accepted connection
//     never answers due to startup contention or socket stall), WaitHTTPReady
//     must time out that individual probe and retry rather than blocking until
//     the entire outer readiness context expires.
func TestWaitHTTPReadyRetriesAfterStalledFirstProbe(t *testing.T) {
	prevProbeTimeout := readyProbeTimeout
	readyProbeTimeout = 150 * time.Millisecond
	t.Cleanup(func() { readyProbeTimeout = prevProbeTimeout })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	releaseStalled := make(chan struct{})
	t.Cleanup(func() { close(releaseStalled) })

	var attempts atomic.Int32
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) == 1 {
				select {
				case <-releaseStalled:
				case <-r.Context().Done():
				}
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, WaitHTTPReady(ctx, ln.Addr().String(), "/readyz"))
	require.GreaterOrEqual(t, attempts.Load(), int32(2))
}
