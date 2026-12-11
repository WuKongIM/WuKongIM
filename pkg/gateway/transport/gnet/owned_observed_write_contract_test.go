package gnet

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
)

type atomicReleaser struct {
	releases atomic.Int64
}

func (r *atomicReleaser) ReleasePayload() {
	r.releases.Add(1)
}

func TestStateConnWriteOwnedObservedFailureModes(t *testing.T) {
	t.Run("normal_write_releases_payload_and_invokes_completion_once", func(t *testing.T) {
		raw := &queuedAsyncWriteConn{}
		state := &connState{
			raw:              raw,
			maxOutboundBytes: 1024,
			runtime: &listenerRuntime{
				opts: transport.ListenerOptions{Network: "tcp", MaxOutboundBytes: 1024},
			},
		}
		raw.ctx = state
		conn := &stateConn{state: state}

		rel := &atomicReleaser{}
		var completed atomic.Int64
		var gotErr error
		if err := conn.WriteOwnedObserved([]byte("sendack-bytes"), "SENDACK", rel, func(err error) {
			completed.Add(1)
			gotErr = err
		}); err != nil {
			t.Fatalf("WriteOwnedObserved: %v", err)
		}
		if len(raw.writeCallbacks) != 1 {
			t.Fatalf("queued callbacks = %d, want 1", len(raw.writeCallbacks))
		}
		if rel.releases.Load() != 0 || completed.Load() != 0 {
			t.Fatalf("released/completed prematurely: rel=%d completed=%d", rel.releases.Load(), completed.Load())
		}
		raw.completeWrite(t, 0)
		if rel.releases.Load() != 1 || completed.Load() != 1 || gotErr != nil {
			t.Fatalf("after callback: rel=%d completed=%d err=%v", rel.releases.Load(), completed.Load(), gotErr)
		}
	})

	t.Run("unlimited_outbound_still_releases_and_completes", func(t *testing.T) {
		raw := &queuedAsyncWriteConn{}
		state := &connState{
			raw:              raw,
			maxOutboundBytes: 0,
			runtime: &listenerRuntime{
				opts: transport.ListenerOptions{Network: "tcp", MaxOutboundBytes: 0},
			},
		}
		raw.ctx = state
		conn := &stateConn{state: state}

		rel := &atomicReleaser{}
		var completed atomic.Int64
		if err := conn.WriteOwnedObserved([]byte("ack"), "SENDACK", rel, func(error) {
			completed.Add(1)
		}); err != nil {
			t.Fatalf("WriteOwnedObserved(unlimited): %v", err)
		}
		if len(raw.writeCallbacks) != 1 {
			t.Fatalf("callbacks = %d, want 1", len(raw.writeCallbacks))
		}
		raw.completeWrite(t, 0)
		if rel.releases.Load() != 1 || completed.Load() != 1 {
			t.Fatalf("unlimited callback: rel=%d completed=%d", rel.releases.Load(), completed.Load())
		}
	})

	t.Run("pre_submission_rejections_release_payload_without_calling_complete", func(t *testing.T) {
		// 1. Outbound byte limit exceeded
		raw := &queuedAsyncWriteConn{}
		state := &connState{
			raw:              raw,
			maxOutboundBytes: 4,
			runtime: &listenerRuntime{
				opts: transport.ListenerOptions{Network: "tcp", MaxOutboundBytes: 4},
			},
		}
		raw.ctx = state
		conn := &stateConn{state: state}

		rel := &atomicReleaser{}
		var completed atomic.Int64
		err := conn.WriteOwnedObserved([]byte("12345"), "SENDACK", rel, func(error) {
			completed.Add(1)
		})
		if !errors.Is(err, transport.ErrOutboundBytesExceeded) {
			t.Fatalf("overflow err = %v, want ErrOutboundBytesExceeded", err)
		}
		if rel.releases.Load() != 1 || completed.Load() != 0 {
			t.Fatalf("overflow: rel=%d completed=%d, want 1/0", rel.releases.Load(), completed.Load())
		}

		// 2. Connection closing receipt set
		state.closeReceipt.Store(&physicalCloseReceipt{})
		rel2 := &atomicReleaser{}
		err = conn.WriteOwnedObserved([]byte("12"), "SENDACK", rel2, func(error) {
			completed.Add(1)
		})
		if !errors.Is(err, transport.ErrConnectionClosing) {
			t.Fatalf("closing err = %v, want ErrConnectionClosing", err)
		}
		if rel2.releases.Load() != 1 || completed.Load() != 0 {
			t.Fatalf("closing: rel=%d completed=%d, want 1/0", rel2.releases.Load(), completed.Load())
		}
	})

	t.Run("ambiguous_async_write_error_fences_later_submissions_and_releases_subsequent_releasers", func(t *testing.T) {
		submitErr := errors.New("trigger failed")
		raw := &queuedAsyncWriteConn{writeErrors: []error{submitErr}}
		state := &connState{
			raw:              raw,
			maxOutboundBytes: 1024,
			runtime: &listenerRuntime{
				opts: transport.ListenerOptions{Network: "tcp", MaxOutboundBytes: 1024},
			},
		}
		raw.ctx = state
		conn := &stateConn{state: state}

		rel1 := &atomicReleaser{}
		var comp1 atomic.Int64
		if err := conn.WriteOwnedObserved([]byte("one"), "SENDACK", rel1, func(error) {
			comp1.Add(1)
		}); !errors.Is(err, submitErr) {
			t.Fatalf("first err = %v, want %v", err, submitErr)
		}
		// Ambiguous error retains FIFO ownership until callback/close.
		if rel1.releases.Load() != 0 {
			t.Fatalf("ambiguous error released rel1 early: %d", rel1.releases.Load())
		}

		// Subsequent call sees fenced outboundSubmitErr and synchronously releases rel2.
		rel2 := &atomicReleaser{}
		var comp2 atomic.Int64
		if err := conn.WriteOwnedObserved([]byte("two"), "SENDACK", rel2, func(error) {
			comp2.Add(1)
		}); !errors.Is(err, submitErr) {
			t.Fatalf("second err = %v, want %v", err, submitErr)
		}
		if rel2.releases.Load() != 1 || comp2.Load() != 0 {
			t.Fatalf("fenced write: rel2=%d comp2=%d, want 1/0", rel2.releases.Load(), comp2.Load())
		}
	})
}
