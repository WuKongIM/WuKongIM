package fsm

import (
	"encoding/binary"
	"fmt"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const (
	cmdTypeUpsertDeviceCredential uint8 = 83
	cmdTypeClearDeviceCredentials uint8 = 84

	tagDeviceCredentialUID       uint8 = 1
	tagDeviceCredentialFlag      uint8 = 2
	tagDeviceCredentialDeviceID  uint8 = 3
	tagDeviceCredentialToken     uint8 = 4
	tagDeviceCredentialLevel     uint8 = 5
	tagDeviceCredentialUpdatedAt uint8 = 6
)

type upsertDeviceCredentialCmd struct {
	cred metadb.DeviceCredential
}

func (c *upsertDeviceCredentialCmd) apply(wb *metadb.WriteBatch, hashSlot uint16) error {
	return wb.UpsertDeviceCredential(hashSlot, c.cred)
}

type clearDeviceCredentialsCmd struct {
	uid        string
	deviceFlag int64
}

func (c *clearDeviceCredentialsCmd) apply(wb *metadb.WriteBatch, hashSlot uint16) error {
	return wb.ClearDeviceCredentials(hashSlot, c.uid, c.deviceFlag)
}

// EncodeUpsertDeviceCredentialCommand encodes a per-device credential upsert
// (or token-blanking revocation) into a binary Slot FSM command.
func EncodeUpsertDeviceCredentialCommand(c metadb.DeviceCredential) []byte {
	size := headerSize +
		tlvOverhead + len(c.UID) +
		tlvOverhead + 8 +
		tlvOverhead + len(c.DeviceID) +
		tlvOverhead + len(c.Token) +
		tlvOverhead + 8 +
		tlvOverhead + 8

	buf := make([]byte, size)
	off := 0
	buf[off] = commandVersion
	off++
	buf[off] = cmdTypeUpsertDeviceCredential
	off++

	off = putStringField(buf, off, tagDeviceCredentialUID, c.UID)
	off = putInt64Field(buf, off, tagDeviceCredentialFlag, c.DeviceFlag)
	off = putStringField(buf, off, tagDeviceCredentialDeviceID, c.DeviceID)
	off = putStringField(buf, off, tagDeviceCredentialToken, c.Token)
	off = putInt64Field(buf, off, tagDeviceCredentialLevel, c.DeviceLevel)
	_ = putInt64Field(buf, off, tagDeviceCredentialUpdatedAt, c.UpdatedAt)
	return buf
}

// EncodeClearDeviceCredentialsCommand encodes a command that clears all
// per-device credentials under (UID, DeviceFlag).
func EncodeClearDeviceCredentialsCommand(uid string, deviceFlag int64) []byte {
	size := headerSize +
		tlvOverhead + len(uid) +
		tlvOverhead + 8

	buf := make([]byte, size)
	off := 0
	buf[off] = commandVersion
	off++
	buf[off] = cmdTypeClearDeviceCredentials
	off++

	off = putStringField(buf, off, tagDeviceCredentialUID, uid)
	_ = putInt64Field(buf, off, tagDeviceCredentialFlag, deviceFlag)
	return buf
}

func decodeUpsertDeviceCredential(data []byte) (command, error) {
	var c metadb.DeviceCredential
	off := 0
	for off < len(data) {
		tag, value, n, err := readTLV(data[off:])
		if err != nil {
			return nil, err
		}
		off += n
		switch tag {
		case tagDeviceCredentialUID:
			c.UID = string(value)
		case tagDeviceCredentialFlag:
			if len(value) != 8 {
				return nil, fmt.Errorf("%w: bad DeviceCredential Flag length", metadb.ErrCorruptValue)
			}
			c.DeviceFlag = int64(binary.BigEndian.Uint64(value))
		case tagDeviceCredentialDeviceID:
			c.DeviceID = string(value)
		case tagDeviceCredentialToken:
			c.Token = string(value)
		case tagDeviceCredentialLevel:
			if len(value) != 8 {
				return nil, fmt.Errorf("%w: bad DeviceCredential Level length", metadb.ErrCorruptValue)
			}
			c.DeviceLevel = int64(binary.BigEndian.Uint64(value))
		case tagDeviceCredentialUpdatedAt:
			if len(value) != 8 {
				return nil, fmt.Errorf("%w: bad DeviceCredential UpdatedAt length", metadb.ErrCorruptValue)
			}
			c.UpdatedAt = int64(binary.BigEndian.Uint64(value))
		default:
			// Unknown tag — skip for forward compatibility.
		}
	}
	return &upsertDeviceCredentialCmd{cred: c}, nil
}

func decodeClearDeviceCredentials(data []byte) (command, error) {
	var cmd clearDeviceCredentialsCmd
	off := 0
	for off < len(data) {
		tag, value, n, err := readTLV(data[off:])
		if err != nil {
			return nil, err
		}
		off += n
		switch tag {
		case tagDeviceCredentialUID:
			cmd.uid = string(value)
		case tagDeviceCredentialFlag:
			if len(value) != 8 {
				return nil, fmt.Errorf("%w: bad ClearDeviceCredentials Flag length", metadb.ErrCorruptValue)
			}
			cmd.deviceFlag = int64(binary.BigEndian.Uint64(value))
		default:
			// Unknown tag — skip for forward compatibility.
		}
	}
	return &cmd, nil
}
