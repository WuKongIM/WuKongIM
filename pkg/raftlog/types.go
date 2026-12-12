package raftlog

import (
	"encoding/binary"
	"errors"

	"go.etcd.io/raft/v3/raftpb"
)

const (
	logMetaHeaderSize   = 5*8 + 4
	groupMetaHeaderSize = logMetaHeaderSize
	appliedIndexSize    = 8
	defaultWriteChSize  = 1024
)

type logMeta struct {
	FirstIndex    uint64
	LastIndex     uint64
	AppliedIndex  uint64
	SnapshotIndex uint64
	SnapshotTerm  uint64
	ConfState     raftpb.ConfState
}

type groupMeta = logMeta

func (m logMeta) Marshal() ([]byte, error) {
	return m.marshalInto(nil)
}

// marshalInto encodes logMeta into dst when dst has sufficient capacity,
// avoiding separate ConfState and header buffer allocations on hot writes.
func (m logMeta) marshalInto(dst []byte) ([]byte, error) {
	confStateSize := m.ConfState.Size()
	total := logMetaHeaderSize + confStateSize
	var data []byte
	if cap(dst) >= total {
		data = dst[:total]
	} else {
		data = make([]byte, total)
	}
	binary.BigEndian.PutUint64(data[0:8], m.FirstIndex)
	binary.BigEndian.PutUint64(data[8:16], m.LastIndex)
	binary.BigEndian.PutUint64(data[16:24], m.AppliedIndex)
	binary.BigEndian.PutUint64(data[24:32], m.SnapshotIndex)
	binary.BigEndian.PutUint64(data[32:40], m.SnapshotTerm)
	binary.BigEndian.PutUint32(data[40:44], uint32(confStateSize))
	if confStateSize > 0 {
		n, err := m.ConfState.MarshalToSizedBuffer(data[44:total])
		if err != nil {
			return nil, err
		}
		if n != confStateSize {
			copy(data[44:], data[total-n:total])
			binary.BigEndian.PutUint32(data[40:44], uint32(n))
			data = data[:logMetaHeaderSize+n]
		}
	}
	return data, nil
}

func (m *logMeta) Unmarshal(data []byte) error {
	if len(data) < logMetaHeaderSize {
		return errors.New("raftstorage: invalid log metadata encoding")
	}

	m.FirstIndex = binary.BigEndian.Uint64(data[0:8])
	m.LastIndex = binary.BigEndian.Uint64(data[8:16])
	m.AppliedIndex = binary.BigEndian.Uint64(data[16:24])
	m.SnapshotIndex = binary.BigEndian.Uint64(data[24:32])
	m.SnapshotTerm = binary.BigEndian.Uint64(data[32:40])

	confStateSize := binary.BigEndian.Uint32(data[40:44])
	if len(data[44:]) != int(confStateSize) {
		return errors.New("raftstorage: invalid log metadata conf state size")
	}

	var confState raftpb.ConfState
	if confStateSize > 0 {
		if err := confState.Unmarshal(data[44:]); err != nil {
			return err
		}
	}
	m.ConfState = cloneConfState(confState)
	return nil
}
