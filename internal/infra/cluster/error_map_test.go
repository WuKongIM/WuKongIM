package cluster

import (
	"errors"
	"fmt"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	slotproxy "github.com/WuKongIM/WuKongIM/pkg/slot/proxy"
)

// TestMapAppendErrorMapsSlotProxyTransientRoutingErrors verifies that
// transient slot-proxy authority failures encountered during append metadata
// resolution map to retryable channelappend routing errors instead of
// falling through to permanent channelappend.ErrAppendFailed.
func TestMapAppendErrorMapsSlotProxyTransientRoutingErrors(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		wantClass error
		wantCause error
	}{
		{
			name:      "slot proxy stale read route",
			err:       slotproxy.ErrReadStaleRoute,
			wantClass: channelappend.ErrStaleRoute,
			wantCause: slotproxy.ErrReadStaleRoute,
		},
		{
			name:      "wrapped slot proxy stale read route with not submitted",
			err:       fmt.Errorf("%w: %w", channelruntime.ErrAppendNotSubmitted, slotproxy.ErrReadStaleRoute),
			wantClass: channelappend.ErrStaleRoute,
			wantCause: slotproxy.ErrReadStaleRoute,
		},
		{
			name:      "slot proxy not leader",
			err:       slotproxy.ErrNotLeader,
			wantClass: channelappend.ErrNotLeader,
			wantCause: slotproxy.ErrNotLeader,
		},
		{
			name:      "slot proxy no leader",
			err:       slotproxy.ErrNoLeader,
			wantClass: channelappend.ErrRouteNotReady,
			wantCause: slotproxy.ErrNoLeader,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mapped := mapAppendError(tc.err)
			if !errors.Is(mapped, tc.wantClass) {
				t.Fatalf("mapAppendError(%v) = %v, want %v", tc.err, mapped, tc.wantClass)
			}
			if !errors.Is(mapped, tc.wantCause) {
				t.Fatalf("mapAppendError(%v) = %v, lost wrapped cause %v", tc.err, mapped, tc.wantCause)
			}
			if errors.Is(mapped, channelappend.ErrAppendFailed) {
				t.Fatalf("mapAppendError(%v) = %v, must not fall through to ErrAppendFailed", tc.err, mapped)
			}
			if errors.Is(tc.err, channelruntime.ErrAppendNotSubmitted) && !errors.Is(mapped, channelappend.ErrAppendNotSubmitted) {
				t.Fatalf("mapAppendError(%v) = %v, lost ErrAppendNotSubmitted", tc.err, mapped)
			}
		})
	}
}
