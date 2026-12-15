package replication

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
)

type directStorageProtectionFactoryStub struct {
	channelstore.Factory
	enabled           bool
	directProtected   bool
	directErr         error
	directCalls       atomic.Int32
	channelStoreCalls atomic.Int32
}

func (f *directStorageProtectionFactoryStub) MQTTStorageEnabled() bool {
	return f.enabled
}

func (f *directStorageProtectionFactoryStub) MQTTStorageProtection(_ context.Context, _ ch.ChannelKey, _ ch.ChannelID) (bool, error) {
	f.directCalls.Add(1)
	return f.directProtected, f.directErr
}

func (f *directStorageProtectionFactoryStub) ChannelStore(ch.ChannelKey, ch.ChannelID) (channelstore.ChannelStore, error) {
	f.channelStoreCalls.Add(1)
	return nil, errors.New("ChannelStore must not be called when direct MQTTStorageProtection is implemented")
}

type legacyOnlyStorageProtectionStore struct {
	channelstore.ChannelStore
	protected bool
	err       error
	closed    atomic.Int32
}

func (s *legacyOnlyStorageProtectionStore) MQTTStorageProtection(context.Context) (bool, error) {
	return s.protected, s.err
}

func (s *legacyOnlyStorageProtectionStore) Close() error {
	s.closed.Add(1)
	return nil
}

type legacyOnlyStorageProtectionFactoryStub struct {
	channelstore.Factory
	store *legacyOnlyStorageProtectionStore
}

func (f *legacyOnlyStorageProtectionFactoryStub) MQTTStorageEnabled() bool { return true }

func (f *legacyOnlyStorageProtectionFactoryStub) ChannelStore(ch.ChannelKey, ch.ChannelID) (channelstore.ChannelStore, error) {
	return f.store, nil
}

// TestStoreAdapterStorageProtectedDirectFastPathOptContract defines all failure
// modes for avoiding ChannelStore open/close in storeAdapter.storageProtected
// before implementation:
//  1. When Factory implements direct MQTTStorageProtection(ctx, key, id),
//     storageProtected invokes it directly and NEVER calls Factory.ChannelStore.
//  2. Direct fast path preserves true, false, and error returns accurately.
//  3. When MQTTStorageEnabled() is false, neither direct nor ChannelStore runs.
//  4. Legacy factories without the direct method fall back cleanly to
//     ChannelStore + MQTTStorageProtection + Close.
func TestStoreAdapterStorageProtectedDirectFastPathOptContract(t *testing.T) {
	q := LoadRequest{ChannelKey: "2:test-ch", ChannelID: ch.ChannelID{ID: "test-ch", Type: 2}}

	// 1 & 2. Direct fast path: false, true, error — zero ChannelStore calls.
	for _, tc := range []struct {
		name      string
		protected bool
		err       error
	}{
		{name: "absent", protected: false},
		{name: "protected", protected: true},
		{name: "error", err: errors.New("boom")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &directStorageProtectionFactoryStub{enabled: true, directProtected: tc.protected, directErr: tc.err}
			adapter := &storeAdapter{cfg: StoreAdapterConfig{Factory: f}}
			got, err := adapter.storageProtected(context.Background(), q, 1)
			if got != tc.protected || !errors.Is(err, tc.err) {
				t.Fatalf("storageProtected = (%v, %v), want (%v, %v)", got, err, tc.protected, tc.err)
			}
			if f.directCalls.Load() != 1 || f.channelStoreCalls.Load() != 0 {
				t.Fatalf("directCalls=%d channelStoreCalls=%d, want 1/0", f.directCalls.Load(), f.channelStoreCalls.Load())
			}
		})
	}

	// 3. Disabled MQTT storage short-circuits immediately.
	disabled := &directStorageProtectionFactoryStub{enabled: false}
	disabledAdapter := &storeAdapter{cfg: StoreAdapterConfig{Factory: disabled}}
	got, err := disabledAdapter.storageProtected(context.Background(), q, 1)
	if err != nil || got || disabled.directCalls.Load() != 0 || disabled.channelStoreCalls.Load() != 0 {
		t.Fatalf("disabled = (%v, %v) calls=%d/%d", got, err, disabled.directCalls.Load(), disabled.channelStoreCalls.Load())
	}

	// 4. Legacy factory without direct port falls back to ChannelStore + Close.
	legacyStore := &legacyOnlyStorageProtectionStore{protected: true}
	legacyAdapter := &storeAdapter{cfg: StoreAdapterConfig{Factory: &legacyOnlyStorageProtectionFactoryStub{store: legacyStore}}}
	got, err = legacyAdapter.storageProtected(context.Background(), q, 1)
	if err != nil || !got || legacyStore.closed.Load() != 1 {
		t.Fatalf("legacy = (%v, %v) closed=%d, want (true, nil) closed=1", got, err, legacyStore.closed.Load())
	}
}
