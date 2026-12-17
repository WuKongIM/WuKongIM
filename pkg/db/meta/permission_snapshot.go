package meta

import (
	"context"
	"errors"
	"sync"

	dberrors "github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

// PermissionFactKind selects a raw metadata fact, never a business decision.
type PermissionFactKind uint8

const (
	PermissionFactChannel PermissionFactKind = iota + 1
	PermissionFactSubscriber
	PermissionFactHasSubscribers
	PermissionFactUser
	PermissionFactAgentGroupMember
)

// PermissionFactRead is scoped to a caller-validated logical Hash Slot.
type PermissionFactRead struct {
	Kind        PermissionFactKind
	HashSlot    uint16
	ChannelID   string
	ChannelType int64
	UID         string
}

// PersonDirectoryAppendFence binds one Ready observation to its runtime authority.
// Zero means no proof. It must never be refreshed by an append retry.
type PersonDirectoryAppendFence struct {
	ChannelEpoch        uint64
	LeaderEpoch         uint64
	RouteGeneration     uint64
	DirectoryGeneration uint64
}

// Valid requires every component of the source and runtime incarnation.
func (f PersonDirectoryAppendFence) Valid() bool {
	return f.ChannelEpoch != 0 && f.LeaderEpoch != 0 && f.RouteGeneration != 0 && f.DirectoryGeneration != 0
}

// PermissionFact returns policy-only user state; credentials never escape.
type PermissionFact struct {
	PersonDirectoryFence PersonDirectoryAppendFence `json:"PersonDirectoryFence,omitzero"`
	Channel              Channel
	UserPolicy           SendBanResult
	AgentMember          AgentGroupMember `json:"AgentMember,omitzero"`
	Found                bool
	Value                bool
}

// permissionSnapshotScratch holds reusable key buffers and pre-bound decode
// callbacks so ReadPermissionSnapshot avoids per-call closure and stack buffer
// heap escapes. All request-scoped references are cleared before returning to
// the pool.
type permissionSnapshotScratch struct {
	keyBuf [128]byte
	// subBounds is allocated lazily only when a batch includes HasSubscribers.
	subBounds *permissionSubBounds

	curFact          *PermissionFact
	curChannelID     string
	curChannelType   int64
	curFence         PersonDirectoryAppendFence
	curHasWriteFence bool

	decodeUserFn         func(value []byte) error
	decodeChannelFn      func(value []byte) error
	decodeRuntimeFenceFn func(k, value []byte) error
}

type permissionSubBounds struct {
	startBufs [2][128]byte
	endBufs   [2][128]byte
}

var permissionSnapshotScratchPool = sync.Pool{
	New: func() any {
		sc := &permissionSnapshotScratch{}
		sc.decodeUserFn = sc.decodeUser
		sc.decodeChannelFn = sc.decodeChannel
		sc.decodeRuntimeFenceFn = sc.decodeRuntimeFence
		return sc
	},
}

func (sc *permissionSnapshotScratch) decodeUser(value []byte) error {
	sb, ver, err := decodeUserSendPolicy(value)
	sc.curFact.UserPolicy = SendBanResult{Status: "ok", SendBan: sb, Version: ver}
	return err
}

func (sc *permissionSnapshotScratch) decodeChannel(value []byte) error {
	ch, err := decodeChannelValue(sc.curChannelID, sc.curChannelType, value)
	sc.curFact.Channel = ch
	return err
}

func (sc *permissionSnapshotScratch) decodeRuntimeFence(k, value []byte) error {
	fence, hasWriteFence, err := decodeChannelRuntimeMetaPersonFence(k, value)
	sc.curFence = fence
	sc.curHasWriteFence = hasWriteFence
	return err
}

func (sc *permissionSnapshotScratch) reset() {
	sc.curFact = nil
	sc.curChannelID = ""
	sc.curChannelType = 0
	sc.curFence = PersonDirectoryAppendFence{}
	sc.curHasWriteFence = false
}

// ReadPermissionSnapshot pins one database view after the distributed caller's
// fresh Slot read/apply barrier. The view is never reused across requests.
func (db *DB) ReadPermissionSnapshot(ctx context.Context, reads []PermissionFactRead) ([]PermissionFact, error) {
	return db.ReadPermissionSnapshotInto(ctx, reads, nil)
}

// ReadPermissionSnapshotInto behaves identically to ReadPermissionSnapshot
// while reusing caller-provided dst capacity when large enough.
func (db *DB) ReadPermissionSnapshotInto(ctx context.Context, reads []PermissionFactRead, dst []PermissionFact) ([]PermissionFact, error) {
	if db == nil || db.engine == nil {
		return nil, dberrors.ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if len(reads) > 4096 {
		return nil, ErrInvalidArgument
	}
	if len(reads) == 0 {
		if cap(dst) >= 0 && dst != nil {
			return dst[:0], nil
		}
		return []PermissionFact{}, nil
	}
	// A single-key permission fact (User, Subscriber, HasSubscribers, or non-person
	// Channel) performs exactly one Pebble Get/Iter, which is already atomic at a
	// single MVCC sequence number without acquiring/closing a Pebble Snapshot.
	// Person channels (ChannelType == 1) may read a second runtime-meta row and
	// therefore stay on the pinned multi-key Snapshot path.
	if len(reads) == 1 && canReadSinglePermissionFactDirectly(reads[0]) {
		return db.readSinglePermissionFactInto(ctx, reads[0], dst)
	}

	var out []PermissionFact
	if cap(dst) >= len(reads) {
		out = dst[:len(reads)]
		clear(out)
	} else {
		out = make([]PermissionFact, len(reads))
	}

	sc := permissionSnapshotScratchPool.Get().(*permissionSnapshotScratch)
	defer func() {
		sc.reset()
		permissionSnapshotScratchPool.Put(sc)
	}()

	// Quiescent direct-read fast path: when no physical MetaDB write is in
	// flight before or during the batch, matching QuiescentWriteEpoch samples
	// prove every direct point/iter read observed the exact same immutable
	// MVCC state without creating/closing a Pebble Snapshot (avoiding DB.mu
	// snapshot-list contention and Snapshot.Close compaction-picker scans).
	// Any overlapping physical write falls back seamlessly to a pinned Snapshot.
	if startEpoch, quiescent := db.engine.QuiescentWriteEpoch(); quiescent {
		directErr := db.readPermissionFactsDirectInto(ctx, reads, out, sc)
		endEpoch, stillQuiescent := db.engine.QuiescentWriteEpoch()
		if directErr == nil {
			if stillQuiescent && endEpoch == startEpoch {
				return out, nil
			}
		} else {
			if errors.Is(directErr, context.Canceled) ||
				errors.Is(directErr, context.DeadlineExceeded) ||
				errors.Is(directErr, ErrInvalidArgument) ||
				errors.Is(directErr, dberrors.ErrClosed) ||
				(stillQuiescent && endEpoch == startEpoch) {
				return nil, directErr
			}
		}
		clear(out)
		sc.reset()
	}

	snap, err := db.engine.NewSnapshot()
	if err != nil {
		return nil, err
	}
	defer snap.Close()

	var (
		hasSubIter  *engine.Iter
		boundParity int
	)
	defer func() {
		if hasSubIter != nil {
			_ = hasSubIter.Close()
		}
	}()

	for i, q := range reads {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hs := HashSlot(q.HashSlot)
		curFact := &out[i]
		sc.curFact = curFact
		switch q.Kind {
		case PermissionFactUser:
			if err := validateKeyString(q.UID); err != nil {
				return nil, err
			}
			key := appendUserRowKey(sc.keyBuf[:0], hs, q.UID, userPrimaryFamilyID)
			curFact.UserPolicy = SendBanResult{Status: "ok"}
			curFact.Found, err = snap.View(key, sc.decodeUserFn)
		case PermissionFactChannel:
			if err := validateKeyString(q.ChannelID); err != nil {
				return nil, err
			}
			sc.curChannelID = q.ChannelID
			sc.curChannelType = q.ChannelType
			key := appendChannelRowKey(sc.keyBuf[:0], hs, q.ChannelID, q.ChannelType, channelPrimaryFamilyID)
			curFact.Found, err = snap.View(key, sc.decodeChannelFn)
			if err == nil && curFact.Found && q.ChannelType == 1 && curFact.Channel.DirectoryProjectionState == DirectoryProjectionReady {
				rtKey := appendChannelRuntimeMetaRowKey(sc.keyBuf[:0], hs, q.ChannelID, q.ChannelType, channelRuntimeMetaPrimaryFamilyID)
				sc.curFence = PersonDirectoryAppendFence{}
				sc.curHasWriteFence = false
				var found bool
				found, err = snap.ViewKeyValue(rtKey, sc.decodeRuntimeFenceFn)
				if err == nil && found && !sc.curHasWriteFence && sc.curFence.DirectoryGeneration == curFact.Channel.DirectoryProjectionGeneration && sc.curFence.Valid() {
					curFact.PersonDirectoryFence = sc.curFence
				}
			}
		case PermissionFactSubscriber:
			if err := validateKeyString(q.ChannelID); err != nil {
				return nil, err
			}
			if err := validateKeyString(q.UID); err != nil {
				return nil, err
			}
			key := appendSubscriberRowKey(sc.keyBuf[:0], hs, q.ChannelID, q.ChannelType, q.UID, subscriberPrimaryFamilyID)
			curFact.Value, err = snap.ViewKeyValue(key, validateSubscriberValue)
		case PermissionFactAgentGroupMember:
			curFact.AgentMember, curFact.Found, err = snapshotUpdateRow(snap, agentGroupMemberTable, hs, agentGroupMemberPrimaryKey(q.ChannelID, q.ChannelType, q.UID))
			curFact.Value = curFact.Found
		case PermissionFactHasSubscribers:
			if err := validateKeyString(q.ChannelID); err != nil {
				return nil, err
			}
			if sc.subBounds == nil {
				sc.subBounds = &permissionSubBounds{}
			}
			// Ping-pong between two bound buffers so Pebble's SetBounds can safely
			// compare the incoming bounds against the previous bounds slice.
			start := appendSubscriberRowPrefix(sc.subBounds.startBufs[boundParity][:0], hs, q.ChannelID, q.ChannelType)
			end := appendPrefixEnd(sc.subBounds.endBufs[boundParity][:0], start)
			boundParity ^= 1
			if hasSubIter == nil {
				hasSubIter, err = snap.NewBorrowedIter(start, end)
			} else {
				hasSubIter.SetBounds(start, end)
			}
			if err == nil {
				curFact.Value = hasSubIter.First()
				err = hasSubIter.Error()
			}
		default:
			return nil, ErrInvalidArgument
		}
		if err != nil {
			return nil, err
		}
	}
	if hasSubIter != nil {
		it := hasSubIter
		hasSubIter = nil
		if err := it.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (db *DB) readPermissionFactsDirectInto(ctx context.Context, reads []PermissionFactRead, out []PermissionFact, sc *permissionSnapshotScratch) error {
	var (
		hasSubIter  *engine.Iter
		boundParity int
	)
	defer func() {
		if hasSubIter != nil {
			_ = engine.ReleaseViewIter(hasSubIter)
		}
	}()

	for i, q := range reads {
		if err := ctx.Err(); err != nil {
			return err
		}
		hs := HashSlot(q.HashSlot)
		curFact := &out[i]
		sc.curFact = curFact
		var err error
		switch q.Kind {
		case PermissionFactUser:
			if err = validateKeyString(q.UID); err != nil {
				return err
			}
			key := appendUserRowKey(sc.keyBuf[:0], hs, q.UID, userPrimaryFamilyID)
			curFact.UserPolicy = SendBanResult{Status: "ok"}
			curFact.Found, err = db.engine.View(key, sc.decodeUserFn)
		case PermissionFactChannel:
			if err = validateKeyString(q.ChannelID); err != nil {
				return err
			}
			sc.curChannelID = q.ChannelID
			sc.curChannelType = q.ChannelType
			key := appendChannelRowKey(sc.keyBuf[:0], hs, q.ChannelID, q.ChannelType, channelPrimaryFamilyID)
			curFact.Found, err = db.engine.View(key, sc.decodeChannelFn)
			if err == nil && curFact.Found && q.ChannelType == 1 && curFact.Channel.DirectoryProjectionState == DirectoryProjectionReady {
				rtKey := appendChannelRuntimeMetaRowKey(sc.keyBuf[:0], hs, q.ChannelID, q.ChannelType, channelRuntimeMetaPrimaryFamilyID)
				sc.curFence = PersonDirectoryAppendFence{}
				sc.curHasWriteFence = false
				var found bool
				found, err = db.engine.ViewKeyValue(rtKey, sc.decodeRuntimeFenceFn)
				if err == nil && found && !sc.curHasWriteFence && sc.curFence.DirectoryGeneration == curFact.Channel.DirectoryProjectionGeneration && sc.curFence.Valid() {
					curFact.PersonDirectoryFence = sc.curFence
				}
			}
		case PermissionFactSubscriber:
			if err = validateKeyString(q.ChannelID); err != nil {
				return err
			}
			if err = validateKeyString(q.UID); err != nil {
				return err
			}
			key := appendSubscriberRowKey(sc.keyBuf[:0], hs, q.ChannelID, q.ChannelType, q.UID, subscriberPrimaryFamilyID)
			curFact.Value, err = db.engine.ViewKeyValue(key, validateSubscriberValue)
		case PermissionFactAgentGroupMember:
			curFact.AgentMember, curFact.Found, err = directUpdateRow(db.engine, agentGroupMemberTable, hs, agentGroupMemberPrimaryKey(q.ChannelID, q.ChannelType, q.UID))
			curFact.Value = curFact.Found
		case PermissionFactHasSubscribers:
			if err = validateKeyString(q.ChannelID); err != nil {
				return err
			}
			if sc.subBounds == nil {
				sc.subBounds = &permissionSubBounds{}
			}
			start := appendSubscriberRowPrefix(sc.subBounds.startBufs[boundParity][:0], hs, q.ChannelID, q.ChannelType)
			end := appendPrefixEnd(sc.subBounds.endBufs[boundParity][:0], start)
			boundParity ^= 1
			if hasSubIter == nil {
				hasSubIter, err = db.engine.AcquireViewIter(start, end)
			} else {
				hasSubIter.SetBounds(start, end)
			}
			if err == nil {
				curFact.Value = hasSubIter.First()
				err = hasSubIter.Error()
			}
		default:
			return ErrInvalidArgument
		}
		if err != nil {
			return err
		}
	}
	if hasSubIter != nil {
		it := hasSubIter
		hasSubIter = nil
		if err := engine.ReleaseViewIter(it); err != nil {
			return err
		}
	}
	return nil
}

func directUpdateRow[R any](eng *engine.DB, t Table[R], slot HashSlot, pk KeyParts) (R, bool, error) {
	var zero R
	if err := t.validatePrimaryKey(pk); err != nil {
		return zero, false, err
	}
	var keyBuf [128]byte
	key, err := appendTablePrimaryRowKey(keyBuf[:0], slot, t.spec.ID, pk, t.spec.Primary.FamilyID, t.spec.Primary.OmitFamilySuffix)
	if err != nil {
		return zero, false, err
	}
	var row R
	exists, err := eng.View(key, func(value []byte) error {
		var decErr error
		row, decErr = t.decodeValue(key, pk, value)
		return decErr
	})
	if err != nil || !exists {
		return zero, false, err
	}
	return row, true, nil
}

func canReadSinglePermissionFactDirectly(q PermissionFactRead) bool {
	switch q.Kind {
	case PermissionFactUser, PermissionFactSubscriber, PermissionFactHasSubscribers:
		return true
	case PermissionFactChannel:
		return q.ChannelType != 1
	default:
		return false
	}
}

func (db *DB) readSinglePermissionFactInto(ctx context.Context, q PermissionFactRead, dst []PermissionFact) ([]PermissionFact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var out []PermissionFact
	if cap(dst) >= 1 {
		out = dst[:1]
		out[0] = PermissionFact{}
	} else {
		out = make([]PermissionFact, 1)
	}
	sc := permissionSnapshotScratchPool.Get().(*permissionSnapshotScratch)
	defer func() {
		sc.reset()
		permissionSnapshotScratchPool.Put(sc)
	}()

	hs := HashSlot(q.HashSlot)
	curFact := &out[0]
	sc.curFact = curFact
	var err error
	switch q.Kind {
	case PermissionFactUser:
		if err = validateKeyString(q.UID); err != nil {
			return nil, err
		}
		key := appendUserRowKey(sc.keyBuf[:0], hs, q.UID, userPrimaryFamilyID)
		curFact.UserPolicy = SendBanResult{Status: "ok"}
		curFact.Found, err = db.engine.View(key, sc.decodeUserFn)
	case PermissionFactChannel:
		if err = validateKeyString(q.ChannelID); err != nil {
			return nil, err
		}
		sc.curChannelID = q.ChannelID
		sc.curChannelType = q.ChannelType
		key := appendChannelRowKey(sc.keyBuf[:0], hs, q.ChannelID, q.ChannelType, channelPrimaryFamilyID)
		curFact.Found, err = db.engine.View(key, sc.decodeChannelFn)
	case PermissionFactSubscriber:
		if err = validateKeyString(q.ChannelID); err != nil {
			return nil, err
		}
		if err = validateKeyString(q.UID); err != nil {
			return nil, err
		}
		key := appendSubscriberRowKey(sc.keyBuf[:0], hs, q.ChannelID, q.ChannelType, q.UID, subscriberPrimaryFamilyID)
		curFact.Value, err = db.engine.ViewKeyValue(key, validateSubscriberValue)
	case PermissionFactHasSubscribers:
		if err = validateKeyString(q.ChannelID); err != nil {
			return nil, err
		}
		if sc.subBounds == nil {
			sc.subBounds = &permissionSubBounds{}
		}
		start := appendSubscriberRowPrefix(sc.subBounds.startBufs[0][:0], hs, q.ChannelID, q.ChannelType)
		end := appendPrefixEnd(sc.subBounds.endBufs[0][:0], start)
		err = db.engine.ViewIter(start, end, func(it *engine.Iter) error {
			curFact.Value = it.First()
			return it.Error()
		})
	default:
		return nil, ErrInvalidArgument
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}
