package cluster

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	metafsm "github.com/WuKongIM/WuKongIM/pkg/slot/fsm"
)

func TestEnsureUsersAndUpsertDevicesFailureModes(t *testing.T) {
	var nilNode *Node
	if accepted, err := nilNode.EnsureUsersAndUpsertDevices(context.Background(), []metadb.Device{{UID: "u1", Token: "t1"}}); !errors.Is(err, ErrNotStarted) || accepted != 0 {
		t.Fatalf("nil node = (%d, %v), want (0, ErrNotStarted)", accepted, err)
	}

	proposer := &collectingMembershipProposer{}
	node := newStartedSlotProxyPortNode(t, proposer)

	// Canceled context must fail before submitting any proposals.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if accepted, err := node.EnsureUsersAndUpsertDevices(canceled, []metadb.Device{{UID: "u1", Token: "t1"}}); !errors.Is(err, context.Canceled) || accepted != 0 {
		t.Fatalf("canceled = (%d, %v), want (0, context.Canceled)", accepted, err)
	}
	if reqs := proposer.take(); len(reqs) != 0 {
		t.Fatalf("canceled submitted %d proposals, want 0", len(reqs))
	}

	// Empty slice is a no-op.
	if accepted, err := node.EnsureUsersAndUpsertDevices(context.Background(), nil); err != nil || accepted != 0 {
		t.Fatalf("empty = (%d, %v), want (0, nil)", accepted, err)
	}

	// Any blank UID fails upfront BEFORE proposing earlier valid items.
	if accepted, err := node.EnsureUsersAndUpsertDevices(context.Background(), []metadb.Device{
		{UID: "u1", Token: "t1"},
		{UID: "", Token: "t2"},
	}); !errors.Is(err, metadb.ErrInvalidArgument) || accepted != 0 {
		t.Fatalf("blank UID = (%d, %v), want (0, ErrInvalidArgument)", accepted, err)
	}
	if reqs := proposer.take(); len(reqs) != 0 {
		t.Fatalf("invalid batch submitted %d proposals, want 0", len(reqs))
	}
}

func TestEnsureUsersAndUpsertDevicesDeduplicatesAndSkipsExistingUsers(t *testing.T) {
	proposer := &collectingMembershipProposer{}
	node := newStartedSlotProxyPortNode(t, proposer)

	// Attach a real local MetaDB and pre-create u-existing so Wave 1 skips CreateUser for it.
	metaDB, err := metadb.Open(t.TempDir())
	if err != nil {
		t.Fatalf("metadb.Open(): %v", err)
	}
	defer metaDB.Close()
	node.defaultSlotMetaDB = metaDB

	existingRoute, err := node.RouteKey("u-existing")
	if err != nil {
		t.Fatalf("RouteKey(u-existing): %v", err)
	}
	if err := metaDB.ForHashSlot(existingRoute.HashSlot).CreateUser(context.Background(), metadb.User{UID: "u-existing"}); err != nil {
		t.Fatalf("seed CreateUser: %v", err)
	}

	devices := []metadb.Device{
		{UID: "u-existing", DeviceFlag: 0, Token: "t-ex-0", DeviceLevel: 0},
		{UID: "u-new", DeviceFlag: 0, Token: "t-new-0", DeviceLevel: 0},
		{UID: "u-new", DeviceFlag: 1, Token: "t-new-1", DeviceLevel: 1},
	}
	accepted, err := node.EnsureUsersAndUpsertDevices(context.Background(), devices)
	if err != nil || accepted != 3 {
		t.Fatalf("EnsureUsersAndUpsertDevices() = (%d, %v), want (3, nil)", accepted, err)
	}
	reqs := proposer.take()
	var createUsers, upsertDevices int
	for _, req := range reqs {
		inspected, err := metafsm.DecodeCommandInspection(req.Command)
		if err != nil {
			t.Fatalf("DecodeCommandInspection: %v", err)
		}
		switch inspected.Type {
		case "create_user":
			createUsers++
			if inspected.Payload["uid"] != "u-new" {
				t.Fatalf("unexpected create_user uid = %v, want only u-new", inspected.Payload["uid"])
			}
		case "upsert_device":
			upsertDevices++
		default:
			t.Fatalf("unexpected command type %q", inspected.Type)
		}
	}
	if createUsers != 1 || upsertDevices != 3 {
		t.Fatalf("createUsers=%d upsertDevices=%d, want 1 and 3", createUsers, upsertDevices)
	}
}

func TestEnsureUsersAndUpsertDevicesConcurrentWavesCancelAndJoinOnError(t *testing.T) {
	cause := errors.New("slot raft unavailable")
	proposer := newControlledMembershipProposer(64)
	proposer.failHashSlot = 0
	proposer.failErr = cause
	defer proposer.releaseAll()

	node, uids := membershipSchedulingNode(t, proposer)
	// Ensure we have devices across all 16 hash slots.
	devices := make([]metadb.Device, 0, len(uids)*2)
	for i, uid := range uids {
		devices = append(devices, metadb.Device{UID: uid, DeviceFlag: 0, Token: fmt.Sprintf("tok-%d", i)})
	}

	var (
		accepted int
		err      error
		mu       sync.Mutex
	)
	done := make(chan struct{})
	go func() {
		a, e := node.EnsureUsersAndUpsertDevices(context.Background(), devices)
		mu.Lock()
		accepted, err = a, e
		mu.Unlock()
		close(done)
	}()

	// Verify multiple slots enter concurrently (not serialized one-by-one).
	var firstWave []*controlledMembershipProposal
	for range 8 {
		firstWave = append(firstWave, awaitControlledMembershipProposal(t, proposer.entered))
	}
	if got := proposer.maxActiveCount(); got < 2 {
		t.Fatalf("maxActiveCount = %d, want concurrent fanout >= 2", got)
	}

	// Release all proposals; slot 0 fails with cause, which must cancel remaining work and join workers cleanly.
	proposer.releaseAll()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("EnsureUsersAndUpsertDevices did not join workers after failure")
	}
	mu.Lock()
	gotAccepted, gotErr := accepted, err
	mu.Unlock()
	if !errors.Is(gotErr, cause) {
		t.Fatalf("err = %v, want %v", gotErr, cause)
	}
	if gotAccepted != 0 {
		// Failure happened in Wave 1 (CreateUser), so zero device upserts should have been accepted.
		t.Fatalf("accepted = %d, want 0 when Wave 1 CreateUser fails", gotAccepted)
	}
}
