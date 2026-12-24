package meta

import (
	"context"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/schema"
)

// MaxDeviceCredentialsPerFlag caps the number of per-device credentials stored
// for one (UID, DeviceFlag) pair; oldest entries are evicted deterministically.
const MaxDeviceCredentialsPerFlag = 64

// DeviceCredential stores per-(UID, DeviceFlag, DeviceID) token state.
// An existing row with an empty Token represents an explicitly revoked device
// and prevents CONNECT verification from falling back to a legacy shared token.
type DeviceCredential struct {
	UID         string
	DeviceFlag  int64
	DeviceID    string
	Token       string
	DeviceLevel int64
	UpdatedAt   int64
}

type deviceCredentialGroupKey struct {
	hashSlot   HashSlot
	uid        string
	deviceFlag int64
}

const (
	deviceCredentialColumnUID        uint16 = 1
	deviceCredentialColumnDeviceFlag uint16 = 2
	deviceCredentialColumnDeviceID   uint16 = 3
	deviceCredentialColumnValue      uint16 = 4
)

var deviceCredentialTable = registerMetaTable(TableSpec[DeviceCredential]{
	ID:   TableIDDeviceCredential,
	Name: "device_credential",
	Columns: []schema.Column{
		{ID: deviceCredentialColumnUID, Name: "uid", Type: schema.TypeString, Required: true},
		{ID: deviceCredentialColumnDeviceFlag, Name: "device_flag", Type: schema.TypeInt64, Required: true},
		{ID: deviceCredentialColumnDeviceID, Name: "device_id", Type: schema.TypeString, Required: true},
		{ID: deviceCredentialColumnValue, Name: "value", Type: schema.TypeBytes},
	},
	Families: []schema.Family{{ID: deviceCredentialPrimaryFamilyID, Name: "primary", Columns: []uint16{deviceCredentialColumnValue}}},
	Primary: PrimarySpec[DeviceCredential]{
		IndexID:  deviceCredentialPrimaryIndexID,
		FamilyID: deviceCredentialPrimaryFamilyID,
		Name:     "pk_device_credential",
		Columns:  []uint16{deviceCredentialColumnUID, deviceCredentialColumnDeviceFlag, deviceCredentialColumnDeviceID},
		Layout:   KeyLayout{KeyString, KeyInt64Ordered, KeyString},
		Key: func(cred DeviceCredential) KeyParts {
			return KeyParts{String(cred.UID), Int64Ordered(cred.DeviceFlag), String(cred.DeviceID)}
		},
	},
	Validate: validateDeviceCredential,
	EncodeValue: func(cred DeviceCredential) ([]byte, error) {
		return encodeDeviceCredentialValue(cred), nil
	},
	DecodeValue: func(primary KeyParts, value []byte) (DeviceCredential, error) {
		return decodeDeviceCredentialValue(primary[0].S, primary[1].I64, primary[2].S, value)
	},
})

// DeviceCredentialTable describes the per-device credential table schema.
var DeviceCredentialTable = deviceCredentialTable.Schema()

// UpsertDeviceCredential stores one per-device credential and deterministically
// evicts the oldest entries when (UID, DeviceFlag) exceeds MaxDeviceCredentialsPerFlag.
func (s *Shard) UpsertDeviceCredential(ctx context.Context, cred DeviceCredential) error {
	if err := s.check(ctx); err != nil {
		return err
	}
	batch := s.db.NewBatch()
	defer batch.Close()
	if err := stageUpsertDeviceCredential(batch, s.hashSlot, cred); err != nil {
		return err
	}
	return batch.Commit(ctx)
}

// GetDeviceCredential returns one per-device credential by (UID, DeviceFlag, DeviceID).
func (s *Shard) GetDeviceCredential(ctx context.Context, uid string, deviceFlag int64, deviceID string) (DeviceCredential, bool, error) {
	if err := validateKeyString(uid); err != nil {
		return DeviceCredential{}, false, err
	}
	if err := validateKeyString(deviceID); err != nil {
		return DeviceCredential{}, false, err
	}
	return deviceCredentialTable.Get(ctx, s, KeyParts{String(uid), Int64Ordered(deviceFlag), String(deviceID)})
}

// ListDeviceCredentials returns all per-device credentials stored for (UID, DeviceFlag).
func (s *Shard) ListDeviceCredentials(ctx context.Context, uid string, deviceFlag int64) ([]DeviceCredential, error) {
	if err := s.check(ctx); err != nil {
		return nil, err
	}
	if err := validateKeyString(uid); err != nil {
		return nil, err
	}
	rows, _, _, err := deviceCredentialTable.ScanPrimaryPrefix(ctx, s, KeyParts{String(uid), Int64Ordered(deviceFlag)}, nil, 0)
	return rows, err
}

// ClearDeviceCredentials deletes all per-device credentials stored for (UID, DeviceFlag).
func (s *Shard) ClearDeviceCredentials(ctx context.Context, uid string, deviceFlag int64) error {
	if err := s.check(ctx); err != nil {
		return err
	}
	batch := s.db.NewBatch()
	defer batch.Close()
	if err := stageClearDeviceCredentials(batch, s.hashSlot, uid, deviceFlag); err != nil {
		return err
	}
	return batch.Commit(ctx)
}

func stageUpsertDeviceCredential(b *Batch, hashSlot HashSlot, cred DeviceCredential) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if err := validateDeviceCredential(cred); err != nil {
		return err
	}
	pk := KeyParts{String(cred.UID), Int64Ordered(cred.DeviceFlag), String(cred.DeviceID)}
	primaryKey, err := deviceCredentialTable.primaryRowKey(hashSlot, pk)
	if err != nil {
		return err
	}
	value := encodeDeviceCredentialValue(cred)
	b.addOp(hashSlot, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		group, err := state.loadDeviceCredentialGroup(ctx, hashSlot, cred.UID, cred.DeviceFlag)
		if err != nil {
			return err
		}
		group[cred.DeviceID] = cred
		for len(group) > MaxDeviceCredentialsPerFlag {
			victim, ok := oldestDeviceCredentialVictim(group, cred.DeviceID)
			if !ok {
				break
			}
			victimKey, err := deviceCredentialTable.primaryRowKey(hashSlot, KeyParts{
				String(victim.UID),
				Int64Ordered(victim.DeviceFlag),
				String(victim.DeviceID),
			})
			if err != nil {
				return err
			}
			if err := batch.Delete(victimKey); err != nil {
				return err
			}
			delete(group, victim.DeviceID)
			state.setTableRow(string(victimKey), tableRowOverlay{exists: false})
		}
		if err := batch.Set(primaryKey, value); err != nil {
			return err
		}
		state.setTableRow(string(primaryKey), tableRowOverlay{value: value, exists: true})
		return nil
	})
	return nil
}

func stageClearDeviceCredentials(b *Batch, hashSlot HashSlot, uid string, deviceFlag int64) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if err := validateKeyString(uid); err != nil {
		return err
	}
	b.addOp(hashSlot, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		group, err := state.loadDeviceCredentialGroup(ctx, hashSlot, uid, deviceFlag)
		if err != nil {
			return err
		}
		for deviceID, cred := range group {
			key, err := deviceCredentialTable.primaryRowKey(hashSlot, KeyParts{
				String(cred.UID),
				Int64Ordered(cred.DeviceFlag),
				String(cred.DeviceID),
			})
			if err != nil {
				return err
			}
			if err := batch.Delete(key); err != nil {
				return err
			}
			state.setTableRow(string(key), tableRowOverlay{exists: false})
			delete(group, deviceID)
		}
		return nil
	})
	return nil
}

func (state *batchCommitState) loadDeviceCredentialGroup(ctx context.Context, hashSlot HashSlot, uid string, deviceFlag int64) (map[string]DeviceCredential, error) {
	if state.deviceCredentialGroups == nil {
		state.deviceCredentialGroups = make(map[deviceCredentialGroupKey]map[string]DeviceCredential)
	}
	gk := deviceCredentialGroupKey{hashSlot: hashSlot, uid: uid, deviceFlag: deviceFlag}
	if existing, ok := state.deviceCredentialGroups[gk]; ok {
		return existing, nil
	}
	shard := &Shard{db: state.db, hashSlot: hashSlot}
	rows, _, _, err := deviceCredentialTable.ScanPrimaryPrefix(ctx, shard, KeyParts{String(uid), Int64Ordered(deviceFlag)}, nil, 0)
	if err != nil {
		return nil, err
	}
	group := make(map[string]DeviceCredential, len(rows)+1)
	for _, row := range rows {
		group[row.DeviceID] = row
	}
	state.deviceCredentialGroups[gk] = group
	return group, nil
}

func oldestDeviceCredentialVictim(group map[string]DeviceCredential, keepDeviceID string) (DeviceCredential, bool) {
	var victim DeviceCredential
	found := false
	for _, row := range group {
		if row.DeviceID == keepDeviceID {
			continue
		}
		if !found || row.UpdatedAt < victim.UpdatedAt || (row.UpdatedAt == victim.UpdatedAt && row.DeviceID < victim.DeviceID) {
			victim = row
			found = true
		}
	}
	return victim, found
}

func validateDeviceCredential(cred DeviceCredential) error {
	if err := validateKeyString(cred.UID); err != nil {
		return err
	}
	return validateKeyString(cred.DeviceID)
}

func encodeDeviceCredentialValue(cred DeviceCredential) []byte {
	value := appendValueString(nil, cred.Token)
	value = appendValueInt64(value, cred.DeviceLevel)
	value = appendValueInt64(value, cred.UpdatedAt)
	return value
}

func decodeDeviceCredentialValue(uid string, deviceFlag int64, deviceID string, value []byte) (DeviceCredential, error) {
	token, rest, err := readValueString(value)
	if err != nil {
		return DeviceCredential{}, err
	}
	deviceLevel, rest, err := readValueInt64(rest)
	if err != nil {
		return DeviceCredential{}, err
	}
	updatedAt, rest, err := readValueInt64(rest)
	if err != nil {
		return DeviceCredential{}, err
	}
	if len(rest) != 0 {
		return DeviceCredential{}, dberrors.ErrCorruptValue
	}
	return DeviceCredential{
		UID:         uid,
		DeviceFlag:  deviceFlag,
		DeviceID:    deviceID,
		Token:       token,
		DeviceLevel: deviceLevel,
		UpdatedAt:   updatedAt,
	}, nil
}
