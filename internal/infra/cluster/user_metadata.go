package cluster

import (
	"context"
	"errors"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// UserMetadataNode exposes cluster Slot metadata operations used by the user usecase.
type UserMetadataNode interface {
	CreateUserMetadata(context.Context, metadb.User) error
	GetUserMetadata(context.Context, string) (metadb.User, error)
	UpsertDeviceMetadata(context.Context, metadb.Device) error
	GetDeviceMetadata(context.Context, string, int64) (metadb.Device, error)
}

// UserMetadataScanNode exposes cluster user metadata page scans for manager lists.
type UserMetadataScanNode interface {
	ScanUsersSlotPage(context.Context, uint32, metadb.UserCursor, int) ([]metadb.User, metadb.UserCursor, bool, error)
}

// UserDeviceCredentialNode exposes per-device credential mutations and resolution.
type UserDeviceCredentialNode interface {
	UpsertDeviceCredentialMetadata(context.Context, metadb.DeviceCredential) error
	ClearDeviceCredentialsMetadata(context.Context, string, int64) error
	ResolveDeviceMetadata(context.Context, string, int64, string) (metadb.Device, error)
}

// UserMetadataBatchNode exposes concurrent multi-Slot user and device batch persistence.
type UserMetadataBatchNode interface {
	EnsureUsersAndUpsertDevices(context.Context, []metadb.Device) (int, error)
}

// UserMetadataStore adapts cluster Slot metadata to the entry-agnostic user usecase.
type UserMetadataStore struct {
	node      UserMetadataNode
	scanNode  UserMetadataScanNode
	credNode  UserDeviceCredentialNode
	batchNode UserMetadataBatchNode
}

// NewUserMetadataStore creates a cluster-backed user metadata store.
func NewUserMetadataStore(node UserMetadataNode) *UserMetadataStore {
	scanNode, _ := node.(UserMetadataScanNode)
	credNode, _ := node.(UserDeviceCredentialNode)
	batchNode, _ := node.(UserMetadataBatchNode)
	return &UserMetadataStore{node: node, scanNode: scanNode, credNode: credNode, batchNode: batchNode}
}

// CreateUser persists UID metadata through Slot ownership.
func (s *UserMetadataStore) CreateUser(ctx context.Context, user metadb.User) error {
	if s == nil || s.node == nil {
		return metadb.ErrNotFound
	}
	return s.node.CreateUserMetadata(ctx, user)
}

// GetUser reads UID metadata from the current Slot route.
func (s *UserMetadataStore) GetUser(ctx context.Context, uid string) (metadb.User, error) {
	if s == nil || s.node == nil {
		return metadb.User{}, metadb.ErrNotFound
	}
	return s.node.GetUserMetadata(ctx, uid)
}

// UpsertDevice persists per-device token metadata through Slot ownership.
func (s *UserMetadataStore) UpsertDevice(ctx context.Context, device metadb.Device) error {
	if s == nil || s.node == nil {
		return metadb.ErrNotFound
	}
	return s.node.UpsertDeviceMetadata(ctx, device)
}

// GetDevice reads per-device token metadata from the current Slot route.
func (s *UserMetadataStore) GetDevice(ctx context.Context, uid string, deviceFlag int64) (metadb.Device, error) {
	if s == nil || s.node == nil {
		return metadb.Device{}, metadb.ErrNotFound
	}
	return s.node.GetDeviceMetadata(ctx, uid, deviceFlag)
}

// UpsertDeviceCredential persists a per-(UID, DeviceFlag, DeviceID) credential through Slot ownership.
func (s *UserMetadataStore) UpsertDeviceCredential(ctx context.Context, cred metadb.DeviceCredential) error {
	if s == nil || s.credNode == nil {
		return metadb.ErrNotFound
	}
	return s.credNode.UpsertDeviceCredentialMetadata(ctx, cred)
}

// ClearDeviceCredentials clears all per-device credentials under (UID, DeviceFlag) through Slot ownership.
func (s *UserMetadataStore) ClearDeviceCredentials(ctx context.Context, uid string, deviceFlag int64) error {
	if s == nil || s.credNode == nil {
		return metadb.ErrNotFound
	}
	return s.credNode.ClearDeviceCredentialsMetadata(ctx, uid, deviceFlag)
}

// ResolveDevice reads authoritative CONNECT credentials for (UID, DeviceFlag, DeviceID).
func (s *UserMetadataStore) ResolveDevice(ctx context.Context, uid string, deviceFlag int64, deviceID string) (metadb.Device, error) {
	if s == nil {
		return metadb.Device{}, metadb.ErrNotFound
	}
	if s.credNode != nil {
		return s.credNode.ResolveDeviceMetadata(ctx, uid, deviceFlag, deviceID)
	}
	return s.GetDevice(ctx, uid, deviceFlag)
}

// EnsureUsersAndUpsertDevices creates missing UID metadata rows and persists device
// tokens concurrently across Slot ownership when supported by the backing node.
func (s *UserMetadataStore) EnsureUsersAndUpsertDevices(ctx context.Context, devices []metadb.Device) (int, error) {
	if s == nil || s.node == nil {
		return 0, metadb.ErrNotFound
	}
	if s.batchNode != nil {
		return s.batchNode.EnsureUsersAndUpsertDevices(ctx, append([]metadb.Device(nil), devices...))
	}
	accepted := 0
	for _, device := range devices {
		if _, err := s.node.GetUserMetadata(ctx, device.UID); errors.Is(err, metadb.ErrNotFound) {
			if createErr := s.node.CreateUserMetadata(ctx, metadb.User{UID: device.UID}); createErr != nil && !errors.Is(createErr, metadb.ErrAlreadyExists) {
				return accepted, createErr
			}
		} else if err != nil {
			return accepted, err
		}
		if err := s.node.UpsertDeviceMetadata(ctx, device); err != nil {
			return accepted, err
		}
		accepted++
	}
	return accepted, nil
}

// ScanUsersSlotPage returns one user metadata page for a physical Slot.
func (s *UserMetadataStore) ScanUsersSlotPage(ctx context.Context, slotID uint32, after metadb.UserCursor, limit int) ([]metadb.User, metadb.UserCursor, bool, error) {
	if s == nil || s.scanNode == nil {
		return nil, metadb.UserCursor{}, false, metadb.ErrNotFound
	}
	return s.scanNode.ScanUsersSlotPage(ctx, slotID, after, limit)
}
