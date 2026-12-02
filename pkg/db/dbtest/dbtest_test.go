package dbtest

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

func TestOpenMetaDBCommitsAndIsolatesInstances(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbA := OpenMetaDB(t)
	dbB := OpenMetaDB(t)

	shardA := dbA.HashSlot(1)
	if err := shardA.UpsertUser(ctx, meta.User{UID: "alice", Token: "tk"}); err != nil {
		t.Fatalf("UpsertUser(): %v", err)
	}

	got, ok, err := shardA.GetUser(ctx, "alice")
	if err != nil || !ok || got.UID != "alice" {
		t.Fatalf("dbA.GetUser(alice) = (%+v, %v, %v), want alice", got, ok, err)
	}
	if _, ok, err := dbB.HashSlot(1).GetUser(ctx, "alice"); err != nil || ok {
		t.Fatalf("dbB.GetUser(alice) = (%v, %v), want (false, nil)", ok, err)
	}
}
