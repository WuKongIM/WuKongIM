package store

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

func TestMessageDBFactoryReadPersistedMessagesIsolationAndCMN(t *testing.T) {
	ctx := context.Background()
	factory := NewMessageDBFactory(t.TempDir())
	t.Cleanup(func() { _ = factory.Close() })

	longCMN := "factory-long-cmn-" + strings.Repeat("q", 180)
	ids := []ch.ChannelID{
		{ID: "f-ch-0", Type: 2},
		{ID: "f-ch-1", Type: 2},
		{ID: "f-ch-2", Type: 2},
	}
	for i, id := range ids {
		st, err := factory.ChannelStore(ch.ChannelKeyForID(id), id)
		require.NoError(t, err)
		if i != 1 { // channel 1 empty
			recs := make([]ch.Record, 3)
			for m := range recs {
				cmn := fmt.Sprintf("fcmn-%d-%d", i, m)
				if i == 2 && m == 1 {
					cmn = longCMN
				}
				recs[m] = ch.Record{
					ID:          uint64(30000 + i*100 + m),
					FromUID:     "sender-a",
					ClientMsgNo: cmn,
					Payload:     []byte(fmt.Sprintf("fbody-%d-%d", i, m)),
					SizeBytes:   16,
				}
			}
			_, err = st.AppendLeader(ctx, AppendLeaderRequest{Records: recs})
			require.NoError(t, err)
		} else {
			_, err = st.Load(ctx)
			require.NoError(t, err)
		}
		_, err = st.LoadRetentionState(ctx)
		require.NoError(t, err)
		require.NoError(t, st.Close())
	}

	reqs := []PersistedMessageBatchRequest{
		{ID: ids[0], Request: ReadCommittedRequest{FromSeq: 3, Limit: 5, MaxBytes: 1 << 20, Reverse: true}},
		{ID: ids[1], Request: ReadCommittedRequest{FromSeq: 3, Limit: 5, MaxBytes: 1 << 20, Reverse: true}},
		{ID: ids[2], Request: ReadCommittedRequest{FromSeq: 3, Limit: 5, MaxBytes: 1 << 20, Reverse: true}},
		{ID: ch.ChannelID{ID: "f-cold", Type: 2}, Request: ReadCommittedRequest{FromSeq: 3, Limit: 5, MaxBytes: 1 << 20, Reverse: true}},
	}
	out := make([]ReadCommittedResult, len(reqs))
	hits := make([]bool, len(reqs))
	errs := make([]error, len(reqs))

	exceeded, err := factory.ReadPersistedMessages(ctx, reqs, 8<<20, out, hits, errs)
	require.NoError(t, err)
	require.False(t, exceeded)
	require.True(t, hits[0])
	require.True(t, hits[1])
	require.True(t, hits[2])
	require.False(t, hits[3])
	for i := range errs {
		require.NoError(t, errs[i])
	}
	require.Len(t, out[0].Messages, 3)
	require.Empty(t, out[1].Messages)
	require.Len(t, out[2].Messages, 3)
	require.Equal(t, longCMN, out[2].Messages[1].ClientMsgNo)
	require.Equal(t, "fcmn-0-2", out[0].Messages[0].ClientMsgNo)
	require.Equal(t, "fcmn-0-0", out[0].Messages[2].ClientMsgNo)

	// Prove 3-index slice isolation: appending to out[0].Messages must not overwrite out[2].Messages[0].
	wantCh2FirstID := out[2].Messages[0].MessageID
	wantCh2FirstCMN := out[2].Messages[0].ClientMsgNo
	wantCh2FirstPayload := append([]byte(nil), out[2].Messages[0].Payload...)
	out[0].Messages = append(out[0].Messages, ch.Message{MessageID: 888888, ClientMsgNo: "clobber"})
	out[0].Messages[0].Payload[0] = '!'
	require.Equal(t, wantCh2FirstID, out[2].Messages[0].MessageID)
	require.Equal(t, wantCh2FirstCMN, out[2].Messages[0].ClientMsgNo)
	require.True(t, bytes.Equal(wantCh2FirstPayload, out[2].Messages[0].Payload))

	// Budget exceeded must return (true, nil).
	outSmall := make([]ReadCommittedResult, len(reqs))
	hitsSmall := make([]bool, len(reqs))
	errsSmall := make([]error, len(reqs))
	exceeded, err = factory.ReadPersistedMessages(ctx, reqs, 10, outSmall, hitsSmall, errsSmall)
	require.NoError(t, err)
	require.True(t, exceeded)
}
