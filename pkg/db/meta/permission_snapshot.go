package meta

import (
	"context"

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

// ReadPermissionSnapshot pins one database view after the distributed caller's
// fresh Slot read/apply barrier. The view is never reused across requests.
func (db *DB) ReadPermissionSnapshot(ctx context.Context, reads []PermissionFactRead) ([]PermissionFact, error) {
	if db == nil || db.engine == nil {
		return nil, dberrors.ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if len(reads) > 4096 {
		return nil, ErrInvalidArgument
	}
	snap, err := db.engine.NewSnapshot()
	if err != nil {
		return nil, err
	}
	defer snap.Close()

	var (
		hasSubIter     *engine.Iter
		startBufs      [2][128]byte
		endBufs        [2][128]byte
		startSlices    [2][]byte
		endSlices      [2][]byte
		boundParity    int
		keyBuf         [128]byte
		curFact        *PermissionFact
		curChannelID   string
		curChannelType int64
		curRuntime     ChannelRuntimeMeta
		out            = make([]PermissionFact, len(reads))
		decodeUserFn   = func(value []byte) error {
			sb, ver, decErr := decodeUserSendPolicy(value)
			curFact.UserPolicy = SendBanResult{Status: "ok", SendBan: sb, Version: ver}
			return decErr
		}
		decodeChannelFn = func(value []byte) error {
			ch, decErr := decodeChannelValue(curChannelID, curChannelType, value)
			curFact.Channel = ch
			return decErr
		}
		decodeRuntimeFn = func(k, value []byte) error {
			rt, decErr := decodeChannelRuntimeMetaValue(k, value)
			curRuntime = rt
			return decErr
		}
		closeSubIter = func() error {
			if hasSubIter == nil {
				return nil
			}
			it := hasSubIter
			hasSubIter = nil
			return it.Close()
		}
	)
	defer func() {
		_ = closeSubIter()
	}()

	for i, q := range reads {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hs := HashSlot(q.HashSlot)
		curFact = &out[i]
		switch q.Kind {
		case PermissionFactUser:
			if err := validateKeyString(q.UID); err != nil {
				return nil, err
			}
			key := appendUserRowKey(keyBuf[:0], hs, q.UID, userPrimaryFamilyID)
			curFact.UserPolicy = SendBanResult{Status: "ok"}
			curFact.Found, err = snap.View(key, decodeUserFn)
		case PermissionFactChannel:
			if err := validateKeyString(q.ChannelID); err != nil {
				return nil, err
			}
			curChannelID = q.ChannelID
			curChannelType = q.ChannelType
			key := appendChannelRowKey(keyBuf[:0], hs, q.ChannelID, q.ChannelType, channelPrimaryFamilyID)
			curFact.Found, err = snap.View(key, decodeChannelFn)
			if err == nil && curFact.Found && q.ChannelType == 1 && curFact.Channel.DirectoryProjectionState == DirectoryProjectionReady {
				rtKey := appendChannelRuntimeMetaRowKey(keyBuf[:0], hs, q.ChannelID, q.ChannelType, channelRuntimeMetaPrimaryFamilyID)
				curRuntime = ChannelRuntimeMeta{}
				var found bool
				found, err = snap.ViewKeyValue(rtKey, decodeRuntimeFn)
				if err == nil && found && curRuntime.DirectoryGeneration == curFact.Channel.DirectoryProjectionGeneration && curRuntime.WriteFenceToken == "" {
					proof := PersonDirectoryAppendFence{ChannelEpoch: curRuntime.ChannelEpoch, LeaderEpoch: curRuntime.LeaderEpoch, RouteGeneration: curRuntime.RouteGeneration, DirectoryGeneration: curRuntime.DirectoryGeneration}
					if proof.Valid() {
						curFact.PersonDirectoryFence = proof
					}
				}
			}
		case PermissionFactSubscriber:
			if err := validateKeyString(q.ChannelID); err != nil {
				return nil, err
			}
			if err := validateKeyString(q.UID); err != nil {
				return nil, err
			}
			key := appendSubscriberRowKey(keyBuf[:0], hs, q.ChannelID, q.ChannelType, q.UID, subscriberPrimaryFamilyID)
			curFact.Value, err = snap.ViewKeyValue(key, validateSubscriberValue)
		case PermissionFactAgentGroupMember:
			curFact.AgentMember, curFact.Found, err = snapshotUpdateRow(snap, agentGroupMemberTable, hs, agentGroupMemberPrimaryKey(q.ChannelID, q.ChannelType, q.UID))
			curFact.Value = curFact.Found
		case PermissionFactHasSubscribers:
			if err := validateKeyString(q.ChannelID); err != nil {
				return nil, err
			}
			// Ping-pong between two bound buffers so Pebble's SetBounds can safely
			// compare the incoming bounds against the previous bounds slice.
			start := appendSubscriberRowPrefix(startBufs[boundParity][:0], hs, q.ChannelID, q.ChannelType)
			end := appendPrefixEnd(endBufs[boundParity][:0], start)
			startSlices[boundParity] = start
			endSlices[boundParity] = end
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
	if err := closeSubIter(); err != nil {
		return nil, err
	}
	return out, nil
}
