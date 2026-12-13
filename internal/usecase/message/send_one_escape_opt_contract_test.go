package message

import (
	"context"
	"errors"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

type zeroAllocSingleSubmitter struct {
	lastCmd SendCommand
}

func (s *zeroAllocSingleSubmitter) Send(ctx context.Context, cmd SendCommand) (SendResult, error) {
	r := s.SendOne(SendBatchItem{Context: ctx, Command: cmd})
	return r.Result, r.Err
}

func (s *zeroAllocSingleSubmitter) SendBatch(items []SendBatchItem) []SendBatchItemResult {
	out := make([]SendBatchItemResult, len(items))
	for i := range items {
		out[i] = s.SendOne(items[i])
	}
	return out
}

func (s *zeroAllocSingleSubmitter) SendOne(item SendBatchItem) SendBatchItemResult {
	s.lastCmd = item.Command
	return SendBatchItemResult{
		Result: SendResult{
			MessageID:  101,
			MessageSeq: 7,
			Reason:     ReasonSuccess,
		},
	}
}

type zeroAllocPermStore struct {
	ready bool
	fence metadb.PersonDirectoryAppendFence
}

func (s *zeroAllocPermStore) ReadPermissionsBatch(_ context.Context, reads []PermissionRead) []PermissionReadResult {
	return nil
}

func (s *zeroAllocPermStore) ReadPermissionsBatchInto(_ context.Context, reads []PermissionRead, dst []PermissionReadResult) []PermissionReadResult {
	if cap(dst) < len(reads) {
		dst = make([]PermissionReadResult, len(reads))
	} else {
		dst = dst[:len(reads)]
	}
	for i, r := range reads {
		switch r.Kind {
		case PermissionReadUserSendPolicy:
			dst[i] = PermissionReadResult{Found: true, UserPolicy: metadb.SendBanResult{Status: "ok"}}
		case PermissionReadChannel:
			state := metadb.DirectoryProjectionPending
			fence := metadb.PersonDirectoryAppendFence{}
			if s.ready {
				state = metadb.DirectoryProjectionReady
				fence = s.fence
			}
			dst[i] = PermissionReadResult{
				Found: true,
				Channel: metadb.Channel{
					ChannelID:                     r.ChannelID,
					ChannelType:                   r.ChannelType,
					DirectoryProjectionState:      state,
					DirectoryProjectionGeneration: fence.DirectoryGeneration,
				},
				PersonDirectoryFence: fence,
			}
		case PermissionReadSubscriberContains:
			dst[i] = PermissionReadResult{Found: true, Value: len(r.ChannelID) == 0 || r.ChannelID[0] != '_'}
		case PermissionReadSubscriberHasAny:
			dst[i] = PermissionReadResult{Found: false, Value: false}
		}
	}
	return dst[:len(reads)]
}

type waveDirectoryStub struct {
	calls        int
	fence        metadb.PersonDirectoryAppendFence
	err          error
	dropEmission bool
	extraEmit    bool
}

func (w *waveDirectoryStub) AdmitPersonChannelDirectory(context.Context, string, int64) error {
	w.calls++
	return w.err
}

func (w *waveDirectoryStub) AdmitPersonChannelDirectoryWaves(admissions []PersonDirectoryAdmission, emit func([]PersonDirectoryAdmissionOutcome)) {
	w.calls++
	if w.dropEmission {
		return
	}
	if w.extraEmit {
		emit([]PersonDirectoryAdmissionOutcome{
			{Index: 0, Err: w.err, PersonDirectoryFence: w.fence},
			{Index: 0, Err: w.err, PersonDirectoryFence: w.fence},
		})
		return
	}
	emit([]PersonDirectoryAdmissionOutcome{
		{Index: 0, Err: w.err, PersonDirectoryFence: w.fence},
	})
}

// TestSendOneNoEscapeOptContract verifies failure modes and allocation bounds
// of App.SendOne hot path:
//  1. Person SEND with already-Ready permission fact propagates the exact
//     PersonDirectoryFence without invoking personDirectory.
//  2. Group SEND keeps zero PersonDirectoryFence without invoking personDirectory.
//  3. Person SEND with non-Ready fact executes cold PersonDirectoryWaveEnsurer,
//     propagates returned fence or error, and catches dropped/duplicate emissions.
//  4. Hot-path SendOne does not heap-escape item or permission outcome.
func TestSendOneNoEscapeOptContract(t *testing.T) {
	readyFence := metadb.PersonDirectoryAppendFence{
		ChannelEpoch:        2,
		LeaderEpoch:         3,
		RouteGeneration:     4,
		DirectoryGeneration: 5,
	}
	coldFence := metadb.PersonDirectoryAppendFence{
		ChannelEpoch:        8,
		LeaderEpoch:         9,
		RouteGeneration:     10,
		DirectoryGeneration: 11,
	}

	t.Run("person_ready_and_group_and_cold_fallback", func(t *testing.T) {
		permStore := &zeroAllocPermStore{ready: true, fence: readyFence}
		dir := &waveDirectoryStub{fence: coldFence}
		sub := &zeroAllocSingleSubmitter{}
		app := New(Options{
			PermissionBatchStore: permStore,
			PersonDirectory:      dir,
			Submitter:            sub,
		})

		ctx := context.Background()
		personItem := SendBatchItem{
			Context: ctx,
			Command: SendCommand{
				FromUID:                "u1",
				ChannelID:              "u1@u2",
				ChannelType:            channelTypePerson,
				NormalizePersonChannel: false,
				ClientMsgNo:            "c-1",
				Payload:                []byte("hello"),
			},
		}
		res, invErr := app.SendOne(personItem)
		if invErr != nil || res.Err != nil || res.Result.Reason != ReasonSuccess {
			t.Fatalf("person ready SendOne failed: res=%+v invErr=%v", res, invErr)
		}
		if dir.calls != 0 {
			t.Fatalf("expected 0 cold directory calls on Ready fact, got %d", dir.calls)
		}
		if sub.lastCmd.PersonDirectoryFence != readyFence {
			t.Fatalf("fence = %+v, want %+v", sub.lastCmd.PersonDirectoryFence, readyFence)
		}

		// Group SEND skips person directory and keeps zero fence.
		groupItem := SendBatchItem{
			Context: ctx,
			Command: SendCommand{
				FromUID:     "u1",
				ChannelID:   "g1",
				ChannelType: channelTypeGroup,
				ClientMsgNo: "c-2",
				Payload:     []byte("hi-group"),
			},
		}
		res, invErr = app.SendOne(groupItem)
		if invErr != nil || res.Err != nil || res.Result.Reason != ReasonSuccess {
			t.Fatalf("group SendOne failed: res=%+v invErr=%v", res, invErr)
		}
		if dir.calls != 0 || sub.lastCmd.PersonDirectoryFence != (metadb.PersonDirectoryAppendFence{}) {
			t.Fatalf("group should not invoke person directory or carry fence: calls=%d fence=%+v", dir.calls, sub.lastCmd.PersonDirectoryFence)
		}

		// Cold person channel (Pending fact) must run wave ensurer and propagate coldFence.
		permStore.ready = false
		res, invErr = app.SendOne(personItem)
		if invErr != nil || res.Err != nil || res.Result.Reason != ReasonSuccess {
			t.Fatalf("cold person SendOne failed: res=%+v invErr=%v", res, invErr)
		}
		if dir.calls != 1 || sub.lastCmd.PersonDirectoryFence != coldFence {
			t.Fatalf("cold fallback mismatch: calls=%d fence=%+v want %+v", dir.calls, sub.lastCmd.PersonDirectoryFence, coldFence)
		}

		// Cold directory error must abort before submit.
		dir.err = errors.New("dir unavailable")
		res, invErr = app.SendOne(personItem)
		if invErr != nil || !errors.Is(res.Err, dir.err) || res.Result.Reason != ReasonSystemError {
			t.Fatalf("expected cold dir error, got res=%+v invErr=%v", res, invErr)
		}

		// Dropped emission must report ErrSendBatchEmissionMismatch.
		dir.err = nil
		dir.dropEmission = true
		res, invErr = app.SendOne(personItem)
		if !errors.Is(invErr, ErrSendBatchEmissionMismatch) || !errors.Is(res.Err, ErrRouteNotReady) {
			t.Fatalf("dropped emission mismatch: res=%+v invErr=%v", res, invErr)
		}

		// Duplicate emission must report ErrSendBatchEmissionMismatch.
		dir.dropEmission = false
		dir.extraEmit = true
		_, invErr = app.SendOne(personItem)
		if !errors.Is(invErr, ErrSendBatchEmissionMismatch) {
			t.Fatalf("duplicate emission mismatch: invErr=%v", invErr)
		}
	})

	t.Run("hot_path_no_item_or_outcome_escape", func(t *testing.T) {
		permStore := &zeroAllocPermStore{ready: true, fence: readyFence}
		dir := &waveDirectoryStub{fence: coldFence}
		sub := &zeroAllocSingleSubmitter{}
		app := New(Options{
			PermissionBatchStore: permStore,
			PersonDirectory:      dir,
			Submitter:            sub,
		})
		ctx := context.Background()
		item := SendBatchItem{
			Context: ctx,
			Command: SendCommand{
				FromUID:                "u1",
				ChannelID:              "u1@u2",
				ChannelType:            channelTypePerson,
				NormalizePersonChannel: false,
				ClientMsgNo:            "c-hot",
				Payload:                []byte("hello"),
			},
		}
		// Warm up caches/pools.
		for i := 0; i < 4; i++ {
			res, invErr := app.SendOne(item)
			if invErr != nil || res.Err != nil {
				t.Fatalf("warmup SendOne failed: %+v %v", res, invErr)
			}
		}

		// Before removing escaping pointers in admitSinglePersonDirectory,
		// SendOne escapes both item (~384 B) and outcome (~200 B) plus
		// singleItem/singleGroup/etc. We assert a tight bound here that fails
		// before optimization and passes after.
		allocs := testing.AllocsPerRun(200, func() {
			res, invErr := app.SendOne(item)
			if invErr != nil || res.Err != nil || res.Result.Reason != ReasonSuccess {
				t.Fatalf("SendOne failed: %+v %v", res, invErr)
			}
		})
		// With zero-alloc permStore (no cache) on non-normalized person channel:
		// permission_batch currently allocates results/denylist/allowlist on this branch
		// (PR #1252 removes those separately); eliminating item + outcome escape in
		// SendOne drops at least 2 heap allocs (~600B/op).
		if allocs > 2 {
			t.Fatalf("SendOne hot path allocated %.1f allocs/op, want <= 2 (item/outcome still escaping)", allocs)
		}
	})
}

func BenchmarkAppSendOneHotPath(b *testing.B) {
	readyFence := metadb.PersonDirectoryAppendFence{
		ChannelEpoch:        2,
		LeaderEpoch:         3,
		RouteGeneration:     4,
		DirectoryGeneration: 5,
	}
	permStore := &zeroAllocPermStore{ready: true, fence: readyFence}
	dir := &waveDirectoryStub{}
	sub := &zeroAllocSingleSubmitter{}
	app := New(Options{
		PermissionBatchStore: permStore,
		PersonDirectory:      dir,
		Submitter:            sub,
	})
	item := SendBatchItem{
		Context: context.Background(),
		Command: SendCommand{
			FromUID:                "u1",
			ChannelID:              "u1@u2",
			ChannelType:            channelTypePerson,
			NormalizePersonChannel: false,
			ClientMsgNo:            "c-bench",
			Payload:                []byte("hello"),
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := app.SendOne(item)
		if err != nil || res.Err != nil {
			b.Fatalf("SendOne failed: %+v %v", res, err)
		}
	}
}
