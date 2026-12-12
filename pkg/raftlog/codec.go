package raftlog

import "encoding/binary"

const (
	currentFormatVersion byte = 0x01
	globalScopeKind      byte = 0x00

	recordTypeManifest     byte = 0x01
	recordTypeHardState    byte = 0x11
	recordTypeAppliedIndex byte = 0x12
	recordTypeSnapshot     byte = 0x13
	recordTypeMeta         byte = 0x14
	recordTypeConfigIndex  byte = 0x15
	recordTypeEntry        byte = 0x20
)

func encodeManifestKey() []byte {
	return []byte{currentFormatVersion, globalScopeKind, recordTypeManifest}
}

func encodeMetaKeyFixed(scope Scope, recordType byte) [11]byte {
	var key [11]byte
	key[0] = currentFormatVersion
	key[1] = byte(scope.Kind)
	binary.BigEndian.PutUint64(key[2:10], scope.ID)
	key[10] = recordType
	return key
}

func encodeEntryKeyFixed(scope Scope, index uint64) [19]byte {
	var key [19]byte
	key[0] = currentFormatVersion
	key[1] = byte(scope.Kind)
	binary.BigEndian.PutUint64(key[2:10], scope.ID)
	key[10] = recordTypeEntry
	binary.BigEndian.PutUint64(key[11:19], index)
	return key
}

func encodeScopePrefix(scope Scope) []byte {
	var key [10]byte
	key[0] = currentFormatVersion
	key[1] = byte(scope.Kind)
	binary.BigEndian.PutUint64(key[2:10], scope.ID)
	return key[:]
}

func encodeMetaKey(scope Scope, recordType byte) []byte {
	key := encodeMetaKeyFixed(scope, recordType)
	return key[:]
}

func encodeHardStateKey(scope Scope) []byte {
	return encodeMetaKey(scope, recordTypeHardState)
}

func encodeAppliedIndexKey(scope Scope) []byte {
	return encodeMetaKey(scope, recordTypeAppliedIndex)
}

func encodeConfigAppliedIndexKey(scope Scope) []byte {
	return encodeMetaKey(scope, recordTypeConfigIndex)
}

func encodeSnapshotKey(scope Scope) []byte {
	return encodeMetaKey(scope, recordTypeSnapshot)
}

func encodeGroupStateKey(scope Scope) []byte {
	return encodeMetaKey(scope, recordTypeMeta)
}

func encodeEntryPrefix(scope Scope) []byte {
	return encodeMetaKey(scope, recordTypeEntry)
}

func encodeEntryPrefixEnd(scope Scope) []byte {
	return nextPrefix(encodeEntryPrefix(scope))
}

func encodeEntryKey(scope Scope, index uint64) []byte {
	key := encodeEntryKeyFixed(scope, index)
	return key[:]
}

func nextPrefix(prefix []byte) []byte {
	end := append([]byte(nil), prefix...)
	for i := len(end) - 1; i >= 0; i-- {
		if end[i] == 0xff {
			continue
		}
		end[i]++
		return end[:i+1]
	}
	return []byte{0xff}
}
