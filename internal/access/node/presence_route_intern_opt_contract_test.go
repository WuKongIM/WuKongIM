package node

import (
	"strings"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/stretchr/testify/require"
)

// TestPresenceRouteInternOptContract defines all failure modes for interning
// UID, DeviceID, and Listener in readPresenceRoute via internNodeRPCBytes:
//  1. Decoded fields match exact encoded values across warm and cold routes.
//  2. Mutating wire bytes after readPresenceRoute MUST NOT corrupt decoded strings.
//  3. Oversized (>96 B) UID/DeviceID/Listener fall back cleanly without polluting
//     the interner.
//  4. Warm readPresenceRoute incurs 0 allocs/op (down from 3 allocs/op).
func TestPresenceRouteInternOptContract(t *testing.T) {
	route := presence.Route{
		UID:           "u-pres-route-intern-001",
		OwnerNodeID:   2,
		OwnerBootID:   9,
		OwnerSeq:      17,
		SessionID:     501,
		DeviceID:      "dev-pres-intern-001",
		DeviceFlag:    1,
		DeviceLevel:   1,
		Listener:      "tcp-wkproto",
		ConnectedUnix: 1700000000,
		LastSeenUnix:  1700000010,
	}
	wire := appendPresenceRoute(nil, route)

	// Warm 2-hit interning admission.
	for i := 0; i < 3; i++ {
		got, next, err := readPresenceRoute(wire, 0)
		require.NoError(t, err)
		require.Equal(t, len(wire), next)
		require.Equal(t, route, got)
	}

	// Wire mutation safety (both warm interned and cold oversized strings).
	wireCopy := append([]byte(nil), wire...)
	gotWarm, _, err := readPresenceRoute(wireCopy, 0)
	require.NoError(t, err)
	for i := range wireCopy {
		wireCopy[i] = 'X'
	}
	require.Equal(t, route, gotWarm)

	longRoute := presence.Route{
		UID:      strings.Repeat("u", 120),
		DeviceID: strings.Repeat("d", 120),
		Listener: strings.Repeat("l", 120),
	}
	longWire := appendPresenceRoute(nil, longRoute)
	gotLong, _, err := readPresenceRoute(longWire, 0)
	require.NoError(t, err)
	for i := range longWire {
		longWire[i] = 'Z'
	}
	require.Equal(t, longRoute, gotLong)

	// Warm allocation contract: 0 allocs/op.
	if !raceEnabled {
		allocs := testing.AllocsPerRun(200, func() {
			got, next, rerr := readPresenceRoute(wire, 0)
			if rerr != nil || next != len(wire) || got.UID != route.UID || got.DeviceID != route.DeviceID || got.Listener != route.Listener {
				t.Fatalf("unexpected readPresenceRoute result: (%+v, %d, %v)", got, next, rerr)
			}
		})
		if allocs != 0 {
			t.Fatalf("warm readPresenceRoute allocs = %.1f/op, want 0", allocs)
		}
	}
}
