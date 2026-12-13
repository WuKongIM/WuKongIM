package app

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	clusterpkg "github.com/WuKongIM/WuKongIM/pkg/cluster"
	"github.com/WuKongIM/WuKongIM/pkg/plugin/pluginproto"
	"github.com/stretchr/testify/require"
)

func TestAppPluginPersistAfterAndReceiveNoCandidateZeroAlloc(t *testing.T) {
	app, err := newTestApp(t, Config{
		DataDir: t.TempDir(),
		Cluster: clusterpkg.Config{NodeID: 1},
		Plugin:  PluginConfig{Enable: true, HotReload: false},
	}, WithCluster(&fakeCluster{}))
	require.NoError(t, err)
	require.NoError(t, app.pluginHook.Start(context.Background()))
	defer app.pluginHook.Stop(context.Background())

	require.False(t, app.plugins.HasPersistAfterCandidates())
	require.False(t, app.plugins.HasReceiveCandidates())
	require.False(t, app.plugins.HasSendCandidates())

	batchObserver, ok := app.pluginReceive.(channelappend.OfflineRecipientsObserver)
	require.True(t, ok, "wired pluginReceive must implement OfflineRecipientsObserver")

	env := channelappend.CommittedEnvelope{
		MessageID:         101,
		MessageSeq:        202,
		ChannelID:         "room-a",
		ChannelType:       2,
		FromUID:           "sender-u1",
		Payload:           []byte("payload-bytes-that-must-not-clone"),
		MessageScopedUIDs: []string{"u2", "u3"},
	}
	offlineBatch := channelappend.OfflineRecipientsEvent{
		UIDs:  []string{"u2", "u3"},
		Event: env,
	}

	// Warm up metric series once before checking zero-alloc steady state.
	app.pluginPersistAfter.EnqueuePersistAfter(context.Background(), env)
	batchObserver.ObserveOfflineRecipients(context.Background(), offlineBatch)

	persistAllocs := testing.AllocsPerRun(200, func() {
		app.pluginPersistAfter.EnqueuePersistAfter(context.Background(), env)
	})
	require.Zero(t, persistAllocs, "wired pluginPersistAfterEnqueuer must allocate 0 when no plugins exist")

	receiveAllocs := testing.AllocsPerRun(200, func() {
		batchObserver.ObserveOfflineRecipients(context.Background(), offlineBatch)
	})
	require.Zero(t, receiveAllocs, "wired pluginReceiveObserver must allocate 0 when no plugins exist")

	// Registering a plugin via StartPlugin must immediately flip candidate probes true.
	_, err = app.plugins.StartPlugin(context.Background(), &pluginproto.PluginInfo{
		No:      "wk.persist",
		Methods: []string{"PersistAfter", "Receive", "Send"},
	}, "wk.persist")
	require.NoError(t, err)
	require.True(t, app.plugins.HasPersistAfterCandidates())
	require.True(t, app.plugins.HasReceiveCandidates())
	require.True(t, app.plugins.HasSendCandidates())
}
