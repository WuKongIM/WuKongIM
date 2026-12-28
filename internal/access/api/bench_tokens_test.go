package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	userusecase "github.com/WuKongIM/WuKongIM/internal/usecase/user"
)

type batchRecordingUserUsecase struct {
	recordingUserUsecase
	batches  [][]userusecase.UpdateTokenCommand
	accepted int
	batchErr error
}

func (b *batchRecordingUserUsecase) UpdateTokensBatch(_ context.Context, cmds []userusecase.UpdateTokenCommand) (int, error) {
	b.batches = append(b.batches, append([]userusecase.UpdateTokenCommand(nil), cmds...))
	if b.batchErr != nil {
		return b.accepted, b.batchErr
	}
	return len(cmds), nil
}

func TestBenchTokensPersistThroughUserUsecase(t *testing.T) {
	users := &recordingUserUsecase{}
	srv := New(Options{BenchEnabled: true, BenchToken: "bench-secret", Users: users})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/bench/v1/users/tokens", strings.NewReader(`{"run_id":"run","batch_id":"batch","upsert":true,"users":[{"uid":"u1","token":"t1","device_flag":0,"device_level":1},{"uid":"u2","token":"t2","device_flag":1}]}`))
	req.Header.Set("Authorization", "Bearer bench-secret")
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(users.tokenCommands) != 2 {
		t.Fatalf("status=%d persisted=%d; want 200 and 2", rec.Code, len(users.tokenCommands))
	}
	for i, want := range []userusecase.UpdateTokenCommand{{UID: "u1", Token: "t1", DeviceFlag: 0, DeviceLevel: 1}, {UID: "u2", Token: "t2", DeviceFlag: 1}} {
		if users.tokenCommands[i] != want {
			t.Fatalf("token command %d mismatch", i)
		}
	}
}

func TestBenchTokensUsesBatchUpdaterAndCountsPartialPrefix(t *testing.T) {
	users := &batchRecordingUserUsecase{}
	srv := New(Options{BenchEnabled: true, BenchToken: "bench-secret", Users: users})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/bench/v1/users/tokens", strings.NewReader(`{"run_id":"run","batch_id":"batch","upsert":true,"users":[{"uid":"u1","token":"t1","device_flag":0,"device_level":1},{"uid":"u2","token":"t2","device_flag":1}]}`))
	req.Header.Set("Authorization", "Bearer bench-secret")
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(users.batches) != 1 || len(users.batches[0]) != 2 || len(users.tokenCommands) != 0 {
		t.Fatalf("status=%d batches=%d serial=%d; want 200, 1 batch of 2, 0 serial calls", rec.Code, len(users.batches), len(users.tokenCommands))
	}
	if got := srv.counts["accepted_users"]; got != 2 {
		t.Fatalf("accepted_users = %d, want 2", got)
	}

	// Partial failure must still count the durable prefix and redact internal errors.
	partialUsers := &batchRecordingUserUsecase{accepted: 1, batchErr: errors.New("private-token-value")}
	partialSrv := New(Options{BenchEnabled: true, Users: partialUsers})
	partialRec := httptest.NewRecorder()
	partialSrv.Handler().ServeHTTP(partialRec, httptest.NewRequest(http.MethodPost, "/bench/v1/users/tokens", strings.NewReader(`{"run_id":"run","batch_id":"b2","users":[{"uid":"u1","token":"t1"},{"uid":"u2","token":"t2"}]}`)))
	if partialRec.Code != http.StatusInternalServerError || strings.Contains(partialRec.Body.String(), "private-token-value") {
		t.Fatalf("partial status=%d body=%s; want 500 redacted", partialRec.Code, partialRec.Body.String())
	}
	if got := partialSrv.counts["accepted_users"]; got != 1 {
		t.Fatalf("partial accepted_users = %d, want 1", got)
	}
}

func TestBenchTokensRejectUnavailableOrFailedPersistence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		users  UserUsecase
		status int
	}{
		{"missing", nil, http.StatusNotImplemented},
		{"failed", &recordingUserUsecase{err: errors.New("private-token-value")}, http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := New(Options{BenchEnabled: true, Users: tc.users})
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/bench/v1/users/tokens", strings.NewReader(`{"run_id":"run","batch_id":"batch","users":[{"uid":"u1","token":"t1"}]}`)))
			if rec.Code != tc.status || strings.Contains(rec.Body.String(), "private-token-value") {
				t.Fatalf("status=%d; want %d without private error", rec.Code, tc.status)
			}
		})
	}
}
