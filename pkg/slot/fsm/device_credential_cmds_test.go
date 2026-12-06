package fsm

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

func TestDeviceCredentialCommandCodecAndInspection(t *testing.T) {
	cred := metadb.DeviceCredential{
		UID:         "u-cred",
		DeviceFlag:  1,
		DeviceID:    "browser-a",
		Token:       "super-secret-token",
		DeviceLevel: 0,
		UpdatedAt:   1700000001234,
	}
	encoded := EncodeUpsertDeviceCredentialCommand(cred)
	decoded, err := decodeCommand(encoded)
	if err != nil {
		t.Fatalf("decodeCommand(upsert_device_credential) error = %v", err)
	}
	cmd, ok := decoded.(*upsertDeviceCredentialCmd)
	if !ok {
		t.Fatalf("decoded type = %T, want *upsertDeviceCredentialCmd", decoded)
	}
	if cmd.cred != cred {
		t.Fatalf("decoded cred = %+v, want %+v", cmd.cred, cred)
	}

	insp, err := DecodeCommandInspection(encoded)
	if err != nil {
		t.Fatalf("DecodeCommandInspection(upsert_device_credential) error = %v", err)
	}
	if insp.Type != "upsert_device_credential" {
		t.Fatalf("Type = %q, want upsert_device_credential", insp.Type)
	}
	rawJSON, err := json.Marshal(insp.Payload)
	if err != nil {
		t.Fatalf("json.Marshal(insp.Payload) error = %v", err)
	}
	if strings.Contains(string(rawJSON), "super-secret-token") {
		t.Fatalf("inspection payload leaked token: %s", rawJSON)
	}

	clearEncoded := EncodeClearDeviceCredentialsCommand("u-cred", 1)
	clearDecoded, err := decodeCommand(clearEncoded)
	if err != nil {
		t.Fatalf("decodeCommand(clear_device_credentials) error = %v", err)
	}
	clearCmd, ok := clearDecoded.(*clearDeviceCredentialsCmd)
	if !ok || clearCmd.uid != "u-cred" || clearCmd.deviceFlag != 1 {
		t.Fatalf("decoded clear = %#v", clearDecoded)
	}

	// Corrupt length field must fail cleanly.
	corrupt := []byte{commandVersion, cmdTypeUpsertDeviceCredential, tagDeviceCredentialFlag, 0, 0, 0, 2, 0, 1}
	if _, err := decodeCommand(corrupt); err == nil {
		t.Fatal("expected error decoding corrupt device_credential command")
	}
}

func TestStateMachineApplyDeviceCredentialUpsertRevokeAndClear(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	sm := mustNewStateMachine(t, db, 11)

	c1 := metadb.DeviceCredential{UID: "u1", DeviceFlag: 1, DeviceID: "web-1", Token: "tok-1", DeviceLevel: 0, UpdatedAt: 100}
	c2 := metadb.DeviceCredential{UID: "u1", DeviceFlag: 1, DeviceID: "web-2", Token: "tok-2", DeviceLevel: 0, UpdatedAt: 200}

	for idx, data := range [][]byte{
		EncodeUpsertDeviceCredentialCommand(c1),
		EncodeUpsertDeviceCredentialCommand(c2),
	} {
		res, err := sm.Apply(ctx, multiraft.Command{SlotID: 11, Index: uint64(idx + 1), Term: 1, Data: data})
		if err != nil || string(res) != ApplyResultOK {
			t.Fatalf("Apply(%d) = (%q, %v), want OK", idx+1, res, err)
		}
	}

	got1, err := db.ForSlot(11).GetDeviceCredential(ctx, "u1", 1, "web-1")
	if err != nil || got1 != c1 {
		t.Fatalf("GetDeviceCredential(web-1) = (%+v, %v), want %+v", got1, err, c1)
	}
	got2, err := db.ForSlot(11).GetDeviceCredential(ctx, "u1", 1, "web-2")
	if err != nil || got2 != c2 {
		t.Fatalf("GetDeviceCredential(web-2) = (%+v, %v), want %+v", got2, err, c2)
	}

	// Revoke web-1 by blanking token.
	revoked := metadb.DeviceCredential{UID: "u1", DeviceFlag: 1, DeviceID: "web-1", Token: "", DeviceLevel: 0, UpdatedAt: 300}
	if _, err := sm.Apply(ctx, multiraft.Command{SlotID: 11, Index: 3, Term: 1, Data: EncodeUpsertDeviceCredentialCommand(revoked)}); err != nil {
		t.Fatalf("Apply(revoke) error = %v", err)
	}
	got1, err = db.ForSlot(11).GetDeviceCredential(ctx, "u1", 1, "web-1")
	if err != nil || got1.Token != "" {
		t.Fatalf("revoked web-1 = (%+v, %v), want empty token", got1, err)
	}

	// Clear all credentials for (u1, 1).
	if _, err := sm.Apply(ctx, multiraft.Command{SlotID: 11, Index: 4, Term: 1, Data: EncodeClearDeviceCredentialsCommand("u1", 1)}); err != nil {
		t.Fatalf("Apply(clear) error = %v", err)
	}
	rows, err := db.ForSlot(11).ListDeviceCredentials(ctx, "u1", 1)
	if err != nil || len(rows) != 0 {
		t.Fatalf("ListDeviceCredentials after clear = (%+v, %v), want empty", rows, err)
	}
}
