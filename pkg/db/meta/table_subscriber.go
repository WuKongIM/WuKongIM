package meta

import (
	"bytes"
	"context"
	"encoding/binary"
	"slices"
	"strings"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/schema"
)

const (
	subscriberColumnChannelID   uint16 = 1
	subscriberColumnChannelType uint16 = 2
	subscriberColumnUID         uint16 = 3
	subscriberColumnIncarnation uint16 = 4
)

var subscriberTable = registerMetaTable(TableSpec[Subscriber]{
	ID:   TableIDSubscriber,
	Name: "subscriber",
	Columns: []schema.Column{
		{ID: subscriberColumnChannelID, Name: "channel_id", Type: schema.TypeString, Required: true},
		{ID: subscriberColumnChannelType, Name: "channel_type", Type: schema.TypeInt64, Required: true},
		{ID: subscriberColumnUID, Name: "uid", Type: schema.TypeString, Required: true},
		{ID: subscriberColumnIncarnation, Name: "incarnation", Type: schema.TypeUint64},
	},
	Families: []schema.Family{{ID: subscriberPrimaryFamilyID, Name: "primary", Columns: []uint16{subscriberColumnIncarnation}}},
	Primary: PrimarySpec[Subscriber]{
		IndexID:  subscriberPrimaryIndexID,
		FamilyID: subscriberPrimaryFamilyID,
		Name:     "pk_subscriber",
		Columns:  []uint16{subscriberColumnChannelID, subscriberColumnChannelType, subscriberColumnUID},
		Layout:   KeyLayout{KeyString, KeyInt64Ordered, KeyString},
		Key: func(subscriber Subscriber) KeyParts {
			return subscriberPrimaryKey(subscriber.ChannelID, subscriber.ChannelType, subscriber.UID)
		},
	},
	Validate:           validateSubscriber,
	EncodeValueWithKey: encodeSubscriberValue,
	DecodeValueWithKey: decodeSubscriberValue,
})

// SubscriberTable describes the subscriber table schema.
var SubscriberTable = subscriberTable.Schema()

// SubscriberMutationResult reports the distinct requested UIDs and rows that
// changed in one committed subscriber-set mutation.
type SubscriberMutationResult struct {
	RequestedCount int
	ChangedCount   int
}

// AddSubscribers adds sorted unique subscribers and advances channel mutation version.
func (s *Shard) AddSubscribers(ctx context.Context, channelID string, channelType int64, uids []string, mutationVersion uint64) error {
	return s.mutateSubscribers(ctx, channelID, channelType, uids, mutationVersion, true)
}

// RemoveSubscribers removes subscribers and advances channel mutation version.
func (s *Shard) RemoveSubscribers(ctx context.Context, channelID string, channelType int64, uids []string, mutationVersion uint64) error {
	return s.mutateSubscribers(ctx, channelID, channelType, uids, mutationVersion, false)
}

// ContainsSubscriber reports whether uid belongs to a channel.
func (s *Shard) ContainsSubscriber(ctx context.Context, channelID string, channelType int64, uid string) (bool, error) {
	if err := s.check(ctx); err != nil {
		return false, err
	}
	if err := validateKeyString(channelID); err != nil {
		return false, err
	}
	if err := validateKeyString(uid); err != nil {
		return false, err
	}
	var keyBuf [128]byte
	key := appendSubscriberRowKey(keyBuf[:0], s.hashSlot, channelID, channelType, uid, subscriberPrimaryFamilyID)
	if s.readSnapshot != nil {
		return s.readSnapshot.ViewKeyValue(key, validateSubscriberValue)
	}
	return s.db.engine.ViewKeyValue(key, validateSubscriberValue)
}

func (s *Shard) viewIter(start, end []byte, fn func(*engine.Iter) error) error {
	if s.readSnapshot != nil {
		return s.readSnapshot.ViewIter(start, end, fn)
	}
	return s.db.engine.ViewIter(start, end, fn)
}

// HasSubscribers reports whether a channel has at least one subscriber.
func (s *Shard) HasSubscribers(ctx context.Context, channelID string, channelType int64) (bool, error) {
	if err := s.check(ctx); err != nil {
		return false, err
	}
	if err := validateKeyString(channelID); err != nil {
		return false, err
	}
	var prefixBuf [128]byte
	var endBuf [128]byte
	prefix := appendSubscriberRowPrefix(prefixBuf[:0], s.hashSlot, channelID, channelType)
	end := appendPrefixEnd(endBuf[:0], prefix)
	has := false
	err := s.viewIter(prefix, end, func(iter *engine.Iter) error {
		for ok := iter.First(); ok; ok = iter.Next() {
			if err := contextErr(ctx); err != nil {
				return err
			}
			rawKey := iter.KeyView()
			if _, ok := parseSubscriberRowKeyUID(prefix, rawKey); !ok {
				continue
			}
			val, err := iter.ValueView()
			if err != nil {
				return err
			}
			if err := validateSubscriberValue(rawKey, val); err != nil {
				return err
			}
			has = true
			return nil
		}
		return iter.Error()
	})
	if err != nil {
		return false, err
	}
	return has, nil
}

// SnapshotSubscribers returns all subscribers in stable UID order.
func (s *Shard) SnapshotSubscribers(ctx context.Context, channelID string, channelType int64) ([]string, error) {
	var out []string
	cursor := ""
	for {
		page, next, done, err := s.ListSubscribersPage(ctx, channelID, channelType, cursor, 256)
		if err != nil {
			return nil, err
		}
		out = append(out, page...)
		if done {
			return out, nil
		}
		cursor = next
	}
}

// ListSubscribersPage returns subscribers after cursorUID in stable UID order.
func (s *Shard) ListSubscribersPage(ctx context.Context, channelID string, channelType int64, cursorUID string, limit int) ([]string, string, bool, error) {
	if err := s.check(ctx); err != nil {
		return nil, "", false, err
	}
	if err := validateKeyString(channelID); err != nil {
		return nil, "", false, err
	}
	if limit <= 0 {
		return nil, "", true, nil
	}
	if cursorUID != "" {
		if err := validateKeyString(cursorUID); err != nil {
			return nil, "", false, err
		}
	}

	var (
		prefixBuf [128]byte
		endBuf    [128]byte
		afterBuf  [128]byte
		startBuf  [128]byte
	)
	prefix := appendSubscriberRowPrefix(prefixBuf[:0], s.hashSlot, channelID, channelType)
	end := appendPrefixEnd(endBuf[:0], prefix)
	start := prefix
	if cursorUID != "" {
		afterKey := appendSubscriberRowKey(afterBuf[:0], s.hashSlot, channelID, channelType, cursorUID, subscriberPrimaryFamilyID)
		start = appendPrefixEnd(startBuf[:0], afterKey)
		if len(start) == 0 || (len(end) > 0 && bytes.Compare(start, end) >= 0) {
			return make([]string, 0), "", true, nil
		}
	}

	var (
		uidArena strings.Builder
		uidLens  []uint16
		done     = true
	)
	err := s.viewIter(start, end, func(iter *engine.Iter) error {
		for ok := iter.First(); ok; ok = iter.Next() {
			if err := contextErr(ctx); err != nil {
				return err
			}
			rawKey := iter.KeyView()
			rawUID, ok := parseSubscriberRowKeyUID(prefix, rawKey)
			if !ok {
				continue
			}
			val, err := iter.ValueView()
			if err != nil {
				return err
			}
			if err := validateSubscriberValue(rawKey, val); err != nil {
				return err
			}
			if len(uidLens) == 0 {
				growCap := limit
				if growCap > 256 {
					growCap = 256
				}
				uidLens = make([]uint16, 0, growCap)
				uidArena.Grow(growCap * 16)
			}
			uidArena.Write(rawUID)
			uidLens = append(uidLens, uint16(len(rawUID)))
			if len(uidLens) == limit {
				done = false
				return nil
			}
		}
		return iter.Error()
	})
	if err != nil {
		return nil, "", false, err
	}
	if len(uidLens) == 0 {
		return make([]string, 0), "", true, nil
	}
	pool := uidArena.String()
	uids := make([]string, len(uidLens))
	pos := 0
	for i, n := range uidLens {
		endPos := pos + int(n)
		uids[i] = pool[pos:endPos]
		pos = endPos
	}
	if done {
		return uids, "", true, nil
	}
	return uids, uids[len(uids)-1], false, nil
}

func parseSubscriberRowKeyUID(prefix, rawKey []byte) ([]byte, bool) {
	if !bytes.HasPrefix(rawKey, prefix) {
		return nil, false
	}
	rawUID, tail, ok := readRawKeyString(rawKey[len(prefix):])
	if !ok || len(tail) != 2 || binary.BigEndian.Uint16(tail) != subscriberPrimaryFamilyID {
		return nil, false
	}
	return rawUID, true
}

func (s *Shard) mutateSubscribers(ctx context.Context, channelID string, channelType int64, uids []string, mutationVersion uint64, add bool) error {
	if err := s.check(ctx); err != nil {
		return err
	}
	if channelType == channelTypeThread {
		return dberrors.ErrInvalidArgument
	}
	if err := validateKeyString(channelID); err != nil {
		return err
	}
	normalized, err := normalizeSubscriberUIDs(uids)
	if err != nil {
		return err
	}
	unlock := s.lock()
	defer unlock()
	s.db.subscriberWitness.beginWrite(s.hashSlot)
	defer s.db.subscriberWitness.endWrite(s.hashSlot)
	s.db.channelWitness.beginWrite(s.hashSlot)
	defer s.db.channelWitness.endWrite(s.hashSlot)

	primaryKey := encodeChannelRowKey(s.hashSlot, channelID, channelType, channelPrimaryFamilyID)
	value, ok, err := s.db.get(primaryKey)
	if err != nil {
		return err
	}
	if !ok {
		return dberrors.ErrNotFound
	}
	channel, err := decodeChannelValue(channelID, channelType, value)
	if err != nil {
		return err
	}
	if mutationVersion > channel.SubscriberMutationVersion {
		channel.SubscriberMutationVersion = mutationVersion
	}

	batch := s.db.engine.NewBatch()
	defer batch.Close()
	state := &batchCommitState{db: s.db}
	var keyBuf [128]byte
	var valBuf [32]byte
	keyPrefix := appendSubscriberRowPrefix(keyBuf[:0], s.hashSlot, channelID, channelType)
	prefixLen := len(keyPrefix)
	for _, uid := range normalized {
		key := keycodec.AppendString(keyPrefix[:prefixLen], uid)
		key = keycodec.AppendUint16(key, subscriberPrimaryFamilyID)
		exists, err := s.db.engine.Exists(key)
		if err != nil {
			return err
		}
		if add {
			if !exists {
				incarnation, err := allocateSubscriberIncarnation(state, s.hashSlot)
				if err != nil {
					return err
				}
				value, err := encodeSubscriberValueInto(valBuf[:0], key, incarnation)
				if err != nil {
					return err
				}
				if err = batch.Set(key, value); err != nil {
					return err
				}
				channel.SubscriberCount++
			}
		} else {
			if exists && channel.SubscriberCount > 0 {
				channel.SubscriberCount--
			}
			if err := batch.Delete(key); err != nil {
				return err
			}
		}
	}
	if err := flushSubscriberSequence(state, batch, s.hashSlot); err != nil {
		return err
	}
	if err := s.stageChannel(batch, primaryKey, channel); err != nil {
		return err
	}
	if err := s.db.commitTrackedBatch(batch, true); err != nil {
		return err
	}
	s.db.forgetChannel(primaryKey)
	return nil
}

func subscriberPrimaryKey(channelID string, channelType int64, uid string) KeyParts {
	return KeyParts{String(channelID), Int64Ordered(channelType), String(uid)}
}

func subscriberRowKey(hashSlot HashSlot, channelID string, channelType int64, uid string) ([]byte, error) {
	return subscriberTable.primaryRowKey(hashSlot, subscriberPrimaryKey(channelID, channelType, uid))
}

func validateSubscriber(subscriber Subscriber) error {
	if subscriber.ChannelType == channelTypeThread {
		return dberrors.ErrInvalidArgument
	}
	if err := validateKeyString(subscriber.ChannelID); err != nil {
		return err
	}
	return validateKeyString(subscriber.UID)
}

func normalizeSubscriberUIDs(uids []string) ([]string, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	if len(uids) == 1 {
		if err := validateKeyString(uids[0]); err != nil {
			return nil, err
		}
		return uids, nil
	}
	out := make([]string, len(uids))
	for i, uid := range uids {
		if err := validateKeyString(uid); err != nil {
			return nil, err
		}
		out[i] = uid
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}
