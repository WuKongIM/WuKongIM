package app

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChannelReactorPoolLabelZeroAllocs(t *testing.T) {
	require.Equal(t, "reactor_unknown", channelReactorPoolLabel(-1))
	for id := 0; id < 64; id++ {
		require.Equal(t, fmt.Sprintf("reactor_%d", id), channelReactorPoolLabel(id))
	}
	require.Equal(t, "reactor_64", channelReactorPoolLabel(64))

	var sink string
	allocs := testing.AllocsPerRun(100, func() {
		sink = channelReactorPoolLabel(0)
		sink = channelReactorPoolLabel(15)
		sink = channelReactorPoolLabel(63)
	})
	_ = sink
	require.Zero(t, allocs, "channelReactorPoolLabel must not allocate for reactor IDs 0..63")
}
