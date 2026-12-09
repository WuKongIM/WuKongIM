package session_test

import (
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
)

type batchValueSetter interface {
	SetValues(map[string]any)
}

func TestSessionSetValuesBatchContractAndRace(t *testing.T) {
	sess := session.New(session.Config{ID: 1})
	setter, ok := sess.(batchValueSetter)
	if !ok {
		t.Fatal("session does not implement batch SetValues")
	}

	// Nil and empty maps are safe no-ops.
	setter.SetValues(nil)
	setter.SetValues(map[string]any{})
	if got := sess.Value(gatewaytypes.SessionValueUID); got != nil {
		t.Fatalf("UID after empty SetValues = %v, want nil", got)
	}

	// Mixed hot and custom values in one batch.
	setter.SetValues(map[string]any{
		gatewaytypes.SessionValueUID:               "u1",
		gatewaytypes.SessionValueDeviceID:          "d1",
		gatewaytypes.SessionValueDeviceFlag:        uint8(1),
		gatewaytypes.SessionValueDeviceLevel:       uint8(1),
		gatewaytypes.SessionValueProtocolVersion:   uint8(5),
		gatewaytypes.SessionValueProtocolName:      "wkproto",
		gatewaytypes.SessionValueEncryptionEnabled: true,
		gatewaytypes.SessionValueAESKey:            []byte("0123456789abcdef"),
		gatewaytypes.SessionValueAESIV:             []byte("abcdef0123456789"),
		gatewaytypes.SessionValueCrypto:            "crypto-handle",
		"custom.a":                                 42,
		"custom.b":                                 "ok",
	})
	if sess.Value(gatewaytypes.SessionValueUID) != "u1" ||
		sess.Value(gatewaytypes.SessionValueDeviceID) != "d1" ||
		sess.Value(gatewaytypes.SessionValueProtocolName) != "wkproto" ||
		sess.Value(gatewaytypes.SessionValueCrypto) != "crypto-handle" ||
		sess.Value("custom.a") != 42 ||
		sess.Value("custom.b") != "ok" {
		t.Fatalf("unexpected session values after batch SetValues")
	}

	// Partial overwrite must preserve previously set hot keys.
	setter.SetValues(map[string]any{
		gatewaytypes.SessionValueDeviceID: "d2",
	})
	if sess.Value(gatewaytypes.SessionValueUID) != "u1" || sess.Value(gatewaytypes.SessionValueDeviceID) != "d2" {
		t.Fatalf("partial overwrite lost or missed hot value: uid=%v dev=%v",
			sess.Value(gatewaytypes.SessionValueUID), sess.Value(gatewaytypes.SessionValueDeviceID))
	}

	// Concurrent SetValues, SetValue, and Value must be race-free.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 64; i++ {
				setter.SetValues(map[string]any{
					gatewaytypes.SessionValueUID:      "u1",
					gatewaytypes.SessionValueDeviceID: "d2",
					"custom.concurrent":               id,
				})
				sess.SetValue(gatewaytypes.SessionValueProtocolVersion, uint8(5))
				_ = sess.Value(gatewaytypes.SessionValueUID)
				_ = sess.Value("custom.concurrent")
			}
		}(g)
	}
	wg.Wait()
}

func BenchmarkSessionConnectHotValuesInit(b *testing.B) {
	connectValues := map[string]any{
		gatewaytypes.SessionValueUID:               "bench-uid-001",
		gatewaytypes.SessionValueDeviceID:          "ios-device-001",
		gatewaytypes.SessionValueDeviceFlag:        uint8(1),
		gatewaytypes.SessionValueDeviceLevel:       uint8(1),
		gatewaytypes.SessionValueProtocolVersion:   uint8(5),
		gatewaytypes.SessionValueEncryptionEnabled: true,
		gatewaytypes.SessionValueAESKey:            []byte("0123456789abcdef"),
		gatewaytypes.SessionValueAESIV:             []byte("abcdef0123456789"),
		gatewaytypes.SessionValueCrypto:            struct{}{},
	}

	b.Run("per_key_SetValue", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			sess := session.New(session.Config{ID: uint64(i + 1)})
			for k, v := range connectValues {
				sess.SetValue(k, v)
			}
		}
	})

	b.Run("batch_SetValues", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			sess := session.New(session.Config{ID: uint64(i + 1)})
			sess.(batchValueSetter).SetValues(connectValues)
		}
	})
}
