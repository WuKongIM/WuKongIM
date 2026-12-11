package proxy

import (
	"context"
	"fmt"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

const (
	membershipRPCServiceID uint8 = clusternet.RPCSlotUserMembership
	membershipRPCMaxRows         = 4096
)

const (
	membershipRPCListOrdinary = "list_ordinary"
	membershipRPCGetOrdinary  = "get_ordinary"
	membershipRPCListCMD      = "list_cmd"
	membershipRPCGetBatch     = "get_ordinary_batch"
)

var (
	membershipRPCRequestMagic  = [...]byte{'W', 'K', 'M', 'Q', 1}
	membershipRPCResponseMagic = [...]byte{'W', 'K', 'M', 'S', 1}
	// V2 carries list-only import markers; old readers fail closed.
	membershipRPCResponseVisibilityMagic = [...]byte{'W', 'K', 'M', 'S', 2}
)

const (
	membershipRPCListOrdinaryID byte = iota + 1
	membershipRPCGetOrdinaryID
	membershipRPCListCMDID
	membershipRPCGetBatchID
)

type membershipRPCRequest struct {
	Keys           []metadb.ChannelKey
	Op             string
	SlotID         uint64
	UID            string
	ChannelID      string
	ChannelType    int64
	OrdinaryCursor metadb.UserChannelMembershipCursor
	CMDCursor      metadb.UserCMDChannelMembershipCursor
	Limit          int
}

type membershipRPCResponse struct {
	Status         string
	LeaderID       uint64
	Membership     *metadb.UserChannelMembership
	Memberships    []metadb.UserChannelMembership
	OrdinaryCursor metadb.UserChannelMembershipCursor
	CMDMemberships []metadb.UserCMDChannelMembership
	CMDCursor      metadb.UserCMDChannelMembershipCursor
	Done           bool
}

func (r membershipRPCResponse) rpcStatus() string { return r.Status }

func (r membershipRPCResponse) rpcLeaderID() uint64 { return r.LeaderID }

// ListUserChannelMembershipPage reads one UID-owned ordinary directory page
// from the current Slot leader.
func (s *Store) ListUserChannelMembershipPage(ctx context.Context, uid string, after metadb.UserChannelMembershipCursor, limit int) ([]metadb.UserChannelMembership, metadb.UserChannelMembershipCursor, bool, error) {
	slotID := s.cluster.SlotForKey(uid)
	hashSlot := hashSlotForKey(s.cluster, uid)
	if s.shouldServeSlotLocally(slotID) {
		return s.db.MetaDB().HashSlot(metadb.HashSlot(hashSlot)).ListUserChannelMembershipPage(ctx, uid, after, limit)
	}
	resp, err := s.callMembershipRPC(ctx, slotID, membershipRPCRequest{
		Op: membershipRPCListOrdinary, SlotID: uint64(slotID), UID: uid,
		OrdinaryCursor: after, Limit: limit,
	})
	if err != nil {
		return nil, metadb.UserChannelMembershipCursor{}, false, err
	}
	return resp.Memberships, resp.OrdinaryCursor, resp.Done, nil
}

// GetUserChannelMembership reads one UID-owned ordinary membership from the
// current Slot leader.
func (s *Store) GetUserChannelMembership(ctx context.Context, uid, channelID string, channelType int64) (metadb.UserChannelMembership, bool, error) {
	slotID := s.cluster.SlotForKey(uid)
	hashSlot := hashSlotForKey(s.cluster, uid)
	if s.shouldServeSlotLocally(slotID) {
		return s.db.MetaDB().HashSlot(metadb.HashSlot(hashSlot)).GetUserChannelMembership(ctx, uid, channelID, channelType)
	}
	resp, err := s.callMembershipRPC(ctx, slotID, membershipRPCRequest{
		Op: membershipRPCGetOrdinary, SlotID: uint64(slotID), UID: uid,
		ChannelID: channelID, ChannelType: channelType,
	})
	if err != nil {
		return metadb.UserChannelMembership{}, false, err
	}
	if resp.Status == rpcStatusNotFound || resp.Membership == nil {
		return metadb.UserChannelMembership{}, false, nil
	}
	return *resp.Membership, true, nil
}

// ListUserCMDChannelMembershipPage reads one UID-owned CMD directory page
// from the current Slot leader.
func (s *Store) ListUserCMDChannelMembershipPage(ctx context.Context, uid string, after metadb.UserCMDChannelMembershipCursor, limit int) ([]metadb.UserCMDChannelMembership, metadb.UserCMDChannelMembershipCursor, bool, error) {
	slotID := s.cluster.SlotForKey(uid)
	hashSlot := hashSlotForKey(s.cluster, uid)
	if s.shouldServeSlotLocally(slotID) {
		return s.db.MetaDB().HashSlot(metadb.HashSlot(hashSlot)).ListUserCMDChannelMembershipPage(ctx, uid, after, limit)
	}
	resp, err := s.callMembershipRPC(ctx, slotID, membershipRPCRequest{
		Op: membershipRPCListCMD, SlotID: uint64(slotID), UID: uid,
		CMDCursor: after, Limit: limit,
	})
	if err != nil {
		return nil, metadb.UserCMDChannelMembershipCursor{}, false, err
	}
	return resp.CMDMemberships, resp.CMDCursor, resp.Done, nil
}

func (s *Store) callMembershipRPC(ctx context.Context, slotID multiraft.SlotID, req membershipRPCRequest) (membershipRPCResponse, error) {
	lease := readpool.FromContext(ctx)
	return callAuthoritativeRPCOwnedBuffer(ctx, s, slotID, membershipRPCServiceID, func() (transport.OwnedBuffer, error) {
		return encodeMembershipRPCRequestOwned(req)
	}, func(body []byte) (membershipRPCResponse, error) {
		return decodeMembershipRPCResponseWithHintLease(body, req.UID, lease)
	})
}

func (s *Store) handleMembershipRPC(ctx context.Context, body []byte) ([]byte, error) {
	lease, reqCtx := readpool.WithContext(ctx)
	defer lease.Release()
	resp, err := s.executeMembershipRPC(reqCtx, body)
	if err != nil {
		return nil, err
	}
	return encodeMembershipRPCResponse(resp)
}

func (s *Store) handleMembershipRPCOwned(ctx context.Context, body []byte) (transport.EncodedRPCResponse, []byte, error) {
	lease, reqCtx := readpool.WithContext(ctx)
	defer lease.Release()
	resp, err := s.executeMembershipRPC(reqCtx, body)
	if err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	return encodeMembershipRPCResponseOwned(resp)
}

func (s *Store) executeMembershipRPC(ctx context.Context, body []byte) (membershipRPCResponse, error) {
	req, err := decodeMembershipRPCRequestWithLease(body, readpool.FromContext(ctx))
	if err != nil {
		return membershipRPCResponse{}, err
	}
	slotID := multiraft.SlotID(req.SlotID)
	uidSlotID := s.cluster.SlotForKey(req.UID)
	if slotID != uidSlotID {
		return membershipRPCResponse{}, fmt.Errorf("metastore: uid slot mismatch: requested=%d authoritative=%d", slotID, uidSlotID)
	}
	var statusResp membershipRPCResponse
	if _, handled, err := s.handleAuthoritativeRPC(slotID, func(status string, leaderID uint64) ([]byte, error) {
		statusResp = membershipRPCResponse{Status: status, LeaderID: leaderID}
		return nil, nil
	}); err != nil {
		return membershipRPCResponse{}, err
	} else if handled {
		return statusResp, nil
	}
	hashSlot := hashSlotForKey(s.cluster, req.UID)
	switch req.Op {
	case membershipRPCListOrdinary:
		rows, cursor, done, err := s.db.MetaDB().HashSlot(metadb.HashSlot(hashSlot)).ListUserChannelMembershipPage(ctx, req.UID, req.OrdinaryCursor, req.Limit)
		if err != nil {
			return membershipRPCResponse{}, err
		}
		return membershipRPCResponse{
			Status: rpcStatusOK, Memberships: rows, OrdinaryCursor: cursor, Done: done,
		}, nil
	case membershipRPCGetOrdinary:
		row, ok, err := s.db.MetaDB().HashSlot(metadb.HashSlot(hashSlot)).GetUserChannelMembership(ctx, req.UID, req.ChannelID, req.ChannelType)
		if err != nil {
			return membershipRPCResponse{}, err
		}
		if !ok {
			return membershipRPCResponse{Status: rpcStatusNotFound}, nil
		}
		return membershipRPCResponse{Status: rpcStatusOK, Membership: &row}, nil
	case membershipRPCGetBatch:
		rows, err := s.readMembershipBatchLocal(ctx, req.UID, req.Keys)
		if err != nil {
			return membershipRPCResponse{}, err
		}
		return membershipRPCResponse{Status: rpcStatusOK, Memberships: rows}, nil
	case membershipRPCListCMD:
		rows, cursor, done, err := s.db.MetaDB().HashSlot(metadb.HashSlot(hashSlot)).ListUserCMDChannelMembershipPage(ctx, req.UID, req.CMDCursor, req.Limit)
		if err != nil {
			return membershipRPCResponse{}, err
		}
		return membershipRPCResponse{
			Status: rpcStatusOK, CMDMemberships: rows, CMDCursor: cursor, Done: done,
		}, nil
	default:
		return membershipRPCResponse{}, fmt.Errorf("metastore: unknown membership rpc op %q", req.Op)
	}
}

func estimateMembershipRPCRequestSize(req membershipRPCRequest) int {
	est := len(membershipRPCRequestMagic) + len(req.UID) + len(req.ChannelID) + 64
	if req.Op == membershipRPCGetBatch {
		est += len(req.Keys) * 28
	}
	return est
}

func appendMembershipRPCRequest(dst []byte, req membershipRPCRequest) ([]byte, error) {
	op, err := membershipRPCOpID(req.Op)
	if err != nil {
		return nil, err
	}
	dst = append(dst, membershipRPCRequestMagic[:]...)
	dst = append(dst, op)
	dst = runtimeMetaAppendUvarint(dst, req.SlotID)
	dst = runtimeMetaAppendString(dst, req.UID)
	dst = runtimeMetaAppendString(dst, req.ChannelID)
	dst = runtimeMetaAppendVarint(dst, req.ChannelType)
	dst = appendOrdinaryMembershipCursor(dst, req.OrdinaryCursor)
	dst = appendCMDMembershipCursor(dst, req.CMDCursor)
	dst = runtimeMetaAppendVarint(dst, int64(req.Limit))
	if req.Op == membershipRPCGetBatch {
		if err := validateMembershipBatch(req.UID, req.Keys); err != nil {
			return nil, err
		}
		dst = runtimeMetaAppendUvarint(dst, uint64(len(req.Keys)))
		for _, key := range req.Keys {
			dst = runtimeMetaAppendString(dst, key.ChannelID)
			dst = runtimeMetaAppendVarint(dst, key.ChannelType)
		}
	}
	return dst, nil
}

func encodeMembershipRPCRequest(req membershipRPCRequest) ([]byte, error) {
	dst := make([]byte, 0, estimateMembershipRPCRequestSize(req))
	return appendMembershipRPCRequest(dst, req)
}

func encodeMembershipRPCRequestOwned(req membershipRPCRequest) (transport.OwnedBuffer, error) {
	rb, dst := transport.AcquireRPCRequestBuffer(estimateMembershipRPCRequestSize(req))
	encoded, err := appendMembershipRPCRequest(dst, req)
	if err != nil {
		rb.Release()
		return transport.OwnedBuffer{}, err
	}
	return rb.Finalize(encoded), nil
}

func decodeMembershipRPCRequest(body []byte) (membershipRPCRequest, error) {
	return decodeMembershipRPCRequestWithLease(body, nil)
}

func decodeMembershipRPCRequestWithLease(body []byte, lease *readpool.Lease) (membershipRPCRequest, error) {
	if !runtimeMetaHasMagic(body, membershipRPCRequestMagic[:]) {
		return membershipRPCRequest{}, fmt.Errorf("metastore: invalid membership request codec")
	}
	offset := len(membershipRPCRequestMagic)
	if offset >= len(body) {
		return membershipRPCRequest{}, fmt.Errorf("metastore: short membership op")
	}
	op, err := membershipRPCOpFromID(body[offset])
	if err != nil {
		return membershipRPCRequest{}, err
	}
	offset++
	req := membershipRPCRequest{Op: op}
	if req.SlotID, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return membershipRPCRequest{}, err
	}
	if req.UID, offset, err = runtimeMetaReadString(body, offset); err != nil {
		return membershipRPCRequest{}, err
	}
	if req.ChannelID, offset, err = runtimeMetaReadString(body, offset); err != nil {
		return membershipRPCRequest{}, err
	}
	if req.ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return membershipRPCRequest{}, err
	}
	if req.OrdinaryCursor, offset, err = readOrdinaryMembershipCursor(body, offset); err != nil {
		return membershipRPCRequest{}, err
	}
	if req.CMDCursor, offset, err = readCMDMembershipCursor(body, offset); err != nil {
		return membershipRPCRequest{}, err
	}
	if req.Limit, offset, err = runtimeMetaReadInt(body, offset, "membership limit"); err != nil {
		return membershipRPCRequest{}, err
	}
	if req.Op == membershipRPCGetBatch {
		var count uint64
		if count, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
			return membershipRPCRequest{}, err
		}
		if count == 0 || count > MembershipReadBatchMaxKeys {
			return membershipRPCRequest{}, fmt.Errorf("metastore: invalid membership batch count %d", count)
		}
		req.Keys = channelKeySlicePool.MakeLen(lease, int(count))
		var (
			patchStack    [64]wireStringPatch
			patches       = patchStack[:0]
			totalStrBytes int
		)
		for i := range req.Keys {
			matched, start, end, next, err := runtimeMetaReadStringSpan(body, offset, "")
			if err != nil {
				return membershipRPCRequest{}, err
			}
			offset = next
			if start < end {
				patches = append(patches, wireStringPatch{dst: &req.Keys[i].ChannelID, start: start, end: end})
				totalStrBytes += end - start
			} else {
				req.Keys[i].ChannelID = matched
			}
			if req.Keys[i].ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
				return membershipRPCRequest{}, err
			}
		}
		materializeWireStringPatches(body, patches, totalStrBytes)
		if err = validateMembershipBatch(req.UID, req.Keys); err != nil {
			return membershipRPCRequest{}, err
		}
	}
	if offset != len(body) {
		return membershipRPCRequest{}, fmt.Errorf("metastore: trailing membership request bytes")
	}
	return req, nil
}

func estimateMembershipRPCResponseSize(resp membershipRPCResponse) int {
	est := len(membershipRPCResponseMagic) + 128 + len(resp.Status) + len(resp.OrdinaryCursor.ChannelID) + len(resp.CMDCursor.CommandChannelID)
	if resp.Membership != nil {
		est += 96 + len(resp.Membership.UID) + len(resp.Membership.ChannelID)
	}
	for i := range resp.Memberships {
		est += 96 + len(resp.Memberships[i].UID) + len(resp.Memberships[i].ChannelID)
	}
	for i := range resp.CMDMemberships {
		est += 64 + len(resp.CMDMemberships[i].UID) + len(resp.CMDMemberships[i].CommandChannelID)
	}
	return est
}

func appendMembershipRPCResponse(dst []byte, resp membershipRPCResponse) ([]byte, error) {
	if len(resp.Memberships) > membershipRPCMaxRows || len(resp.CMDMemberships) > membershipRPCMaxRows {
		return nil, fmt.Errorf("metastore: membership response exceeds %d rows", membershipRPCMaxRows)
	}
	hasVisibility := resp.Membership != nil && resp.Membership.ConversationHiddenThroughSeq != 0
	for _, row := range resp.Memberships {
		hasVisibility = hasVisibility || row.ConversationHiddenThroughSeq != 0
	}
	if hasVisibility {
		dst = append(dst, membershipRPCResponseVisibilityMagic[:]...)
	} else {
		dst = append(dst, membershipRPCResponseMagic[:]...)
	}
	dst = runtimeMetaAppendString(dst, resp.Status)
	dst = runtimeMetaAppendUvarint(dst, resp.LeaderID)
	dst = appendOrdinaryMembershipPtr(dst, resp.Membership)
	dst = appendOrdinaryMemberships(dst, resp.Memberships)
	dst = appendOrdinaryMembershipCursor(dst, resp.OrdinaryCursor)
	dst = appendCMDMemberships(dst, resp.CMDMemberships)
	dst = appendCMDMembershipCursor(dst, resp.CMDCursor)
	dst = runtimeMetaAppendBool(dst, resp.Done)
	if hasVisibility {
		if resp.Membership != nil {
			dst = runtimeMetaAppendUvarint(dst, resp.Membership.ConversationHiddenThroughSeq)
		}
		for _, row := range resp.Memberships {
			dst = runtimeMetaAppendUvarint(dst, row.ConversationHiddenThroughSeq)
		}
	}
	return dst, nil
}

func encodeMembershipRPCResponse(resp membershipRPCResponse) ([]byte, error) {
	if len(resp.Memberships) > membershipRPCMaxRows || len(resp.CMDMemberships) > membershipRPCMaxRows {
		return nil, fmt.Errorf("metastore: membership response exceeds %d rows", membershipRPCMaxRows)
	}
	dst := make([]byte, 0, estimateMembershipRPCResponseSize(resp))
	return appendMembershipRPCResponse(dst, resp)
}

func encodeMembershipRPCResponseOwned(resp membershipRPCResponse) (transport.EncodedRPCResponse, []byte, error) {
	if len(resp.Memberships) > membershipRPCMaxRows || len(resp.CMDMemberships) > membershipRPCMaxRows {
		return transport.EncodedRPCResponse{}, nil, fmt.Errorf("metastore: membership response exceeds %d rows", membershipRPCMaxRows)
	}
	rb, dst := transport.AcquireRPCResponseBuffer(estimateMembershipRPCResponseSize(resp))
	encoded, err := appendMembershipRPCResponse(dst, resp)
	if err != nil {
		rb.Release()
		return transport.EncodedRPCResponse{}, nil, err
	}
	if enc, ok := rb.TryFinalize(encoded); ok {
		return enc, nil, nil
	}
	return transport.EncodedRPCResponse{}, encoded, nil
}

func decodeMembershipRPCResponse(body []byte) (membershipRPCResponse, error) {
	return decodeMembershipRPCResponseWithHint(body, "")
}

func decodeMembershipRPCResponseWithHint(body []byte, expectedUID string) (membershipRPCResponse, error) {
	return decodeMembershipRPCResponseWithHintLease(body, expectedUID, nil)
}

func decodeMembershipRPCResponseWithHintLease(body []byte, expectedUID string, lease *readpool.Lease) (membershipRPCResponse, error) {
	hasVisibility := runtimeMetaHasMagic(body, membershipRPCResponseVisibilityMagic[:])
	if !hasVisibility && !runtimeMetaHasMagic(body, membershipRPCResponseMagic[:]) {
		return membershipRPCResponse{}, fmt.Errorf("metastore: invalid membership response codec")
	}
	offset := len(membershipRPCResponseMagic)
	var resp membershipRPCResponse
	var err error
	if resp.Status, offset, err = runtimeMetaReadStringMatch(body, offset, rpcStatusOK); err != nil {
		return membershipRPCResponse{}, err
	}
	if resp.LeaderID, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return membershipRPCResponse{}, err
	}
	if resp.Membership, offset, err = readOrdinaryMembershipPtrWithHint(body, offset, expectedUID); err != nil {
		return membershipRPCResponse{}, err
	}
	if resp.Memberships, offset, err = readOrdinaryMembershipsWithHintLease(body, offset, expectedUID, lease); err != nil {
		return membershipRPCResponse{}, err
	}
	var cursorChanHint string
	if len(resp.Memberships) > 0 {
		cursorChanHint = resp.Memberships[len(resp.Memberships)-1].ChannelID
	}
	if resp.OrdinaryCursor, offset, err = readOrdinaryMembershipCursorWithHint(body, offset, cursorChanHint); err != nil {
		return membershipRPCResponse{}, err
	}
	if resp.CMDMemberships, offset, err = readCMDMembershipsWithHint(body, offset, expectedUID); err != nil {
		return membershipRPCResponse{}, err
	}
	var cmdCursorChanHint string
	if len(resp.CMDMemberships) > 0 {
		cmdCursorChanHint = resp.CMDMemberships[len(resp.CMDMemberships)-1].CommandChannelID
	}
	if resp.CMDCursor, offset, err = readCMDMembershipCursorWithHint(body, offset, cmdCursorChanHint); err != nil {
		return membershipRPCResponse{}, err
	}
	if resp.Done, offset, err = runtimeMetaReadBool(body, offset); err != nil {
		return membershipRPCResponse{}, err
	}
	if hasVisibility {
		if resp.Membership != nil {
			if resp.Membership.ConversationHiddenThroughSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
				return membershipRPCResponse{}, err
			}
		}
		for i := range resp.Memberships {
			if resp.Memberships[i].ConversationHiddenThroughSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
				return membershipRPCResponse{}, err
			}
		}
	}
	if offset != len(body) {
		return membershipRPCResponse{}, fmt.Errorf("metastore: trailing membership response bytes")
	}
	return resp, nil
}

func membershipRPCOpID(op string) (byte, error) {
	switch op {
	case membershipRPCListOrdinary:
		return membershipRPCListOrdinaryID, nil
	case membershipRPCGetOrdinary:
		return membershipRPCGetOrdinaryID, nil
	case membershipRPCListCMD:
		return membershipRPCListCMDID, nil
	case membershipRPCGetBatch:
		return membershipRPCGetBatchID, nil
	default:
		return 0, fmt.Errorf("metastore: unknown membership rpc op %q", op)
	}
}

func membershipRPCOpFromID(op byte) (string, error) {
	switch op {
	case membershipRPCListOrdinaryID:
		return membershipRPCListOrdinary, nil
	case membershipRPCGetOrdinaryID:
		return membershipRPCGetOrdinary, nil
	case membershipRPCListCMDID:
		return membershipRPCListCMD, nil
	case membershipRPCGetBatchID:
		return membershipRPCGetBatch, nil
	default:
		return "", fmt.Errorf("metastore: unknown membership rpc op id %d", op)
	}
}

func appendOrdinaryMembershipCursor(dst []byte, cursor metadb.UserChannelMembershipCursor) []byte {
	dst = runtimeMetaAppendVarint(dst, cursor.ActivatedAt)
	dst = runtimeMetaAppendString(dst, cursor.ChannelID)
	return runtimeMetaAppendVarint(dst, cursor.ChannelType)
}

func readOrdinaryMembershipCursor(body []byte, offset int) (metadb.UserChannelMembershipCursor, int, error) {
	return readOrdinaryMembershipCursorWithHint(body, offset, "")
}

func readOrdinaryMembershipCursorWithHint(body []byte, offset int, expectedChannelID string) (metadb.UserChannelMembershipCursor, int, error) {
	var cursor metadb.UserChannelMembershipCursor
	var err error
	if cursor.ActivatedAt, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return metadb.UserChannelMembershipCursor{}, offset, err
	}
	if cursor.ChannelID, offset, err = runtimeMetaReadStringMatch(body, offset, expectedChannelID); err != nil {
		return metadb.UserChannelMembershipCursor{}, offset, err
	}
	if cursor.ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return metadb.UserChannelMembershipCursor{}, offset, err
	}
	return cursor, offset, nil
}

func appendCMDMembershipCursor(dst []byte, cursor metadb.UserCMDChannelMembershipCursor) []byte {
	dst = runtimeMetaAppendString(dst, cursor.CommandChannelID)
	return runtimeMetaAppendVarint(dst, cursor.ChannelType)
}

func readCMDMembershipCursor(body []byte, offset int) (metadb.UserCMDChannelMembershipCursor, int, error) {
	return readCMDMembershipCursorWithHint(body, offset, "")
}

func readCMDMembershipCursorWithHint(body []byte, offset int, expectedChannelID string) (metadb.UserCMDChannelMembershipCursor, int, error) {
	var cursor metadb.UserCMDChannelMembershipCursor
	var err error
	if cursor.CommandChannelID, offset, err = runtimeMetaReadStringMatch(body, offset, expectedChannelID); err != nil {
		return metadb.UserCMDChannelMembershipCursor{}, offset, err
	}
	if cursor.ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return metadb.UserCMDChannelMembershipCursor{}, offset, err
	}
	return cursor, offset, nil
}

func appendOrdinaryMembershipPtr(dst []byte, row *metadb.UserChannelMembership) []byte {
	if row == nil {
		return append(dst, 0)
	}
	dst = append(dst, 1)
	return appendOrdinaryMembership(dst, *row)
}

func readOrdinaryMembershipPtrWithHint(body []byte, offset int, expectedUID string) (*metadb.UserChannelMembership, int, error) {
	marker, next, err := runtimeMetaReadMarker(body, offset, "ordinary membership")
	if err != nil || marker == 0 {
		return nil, next, err
	}
	row, next, err := readOrdinaryMembershipWithHint(body, next, expectedUID)
	return &row, next, err
}

func appendOrdinaryMemberships(dst []byte, rows []metadb.UserChannelMembership) []byte {
	dst = runtimeMetaAppendUvarint(dst, uint64(len(rows)))
	for _, row := range rows {
		dst = appendOrdinaryMembership(dst, row)
	}
	return dst
}

func readOrdinaryMembershipsWithHint(body []byte, offset int, expectedUID string) ([]metadb.UserChannelMembership, int, error) {
	return readOrdinaryMembershipsWithHintLease(body, offset, expectedUID, nil)
}

func readOrdinaryMembershipsWithHintLease(body []byte, offset int, expectedUID string, lease *readpool.Lease) ([]metadb.UserChannelMembership, int, error) {
	count, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	if count > membershipRPCMaxRows {
		return nil, offset, fmt.Errorf("metastore: ordinary membership count %d exceeds limit", count)
	}
	rows := membershipRowSlicePool.MakeLen(lease, int(count))
	offset = next
	uidHint := expectedUID
	var (
		patchStack    [128]wireStringPatch
		patches       = patchStack[:0]
		totalStrBytes int
	)
	for index := range rows {
		row := &rows[index]
		if row.UID, offset, err = runtimeMetaReadStringMatch(body, offset, uidHint); err != nil {
			return nil, offset, err
		}
		if row.UID != "" {
			uidHint = row.UID
		}
		matched, start, end, nextPos, err := runtimeMetaReadStringSpan(body, offset, "")
		if err != nil {
			return nil, offset, err
		}
		offset = nextPos
		if start < end {
			patches = append(patches, wireStringPatch{dst: &row.ChannelID, start: start, end: end})
			totalStrBytes += end - start
		} else {
			row.ChannelID = matched
		}
		if row.ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
			return nil, offset, err
		}
		if row.JoinSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
			return nil, offset, err
		}
		if row.ReadSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
			return nil, offset, err
		}
		if row.DeletedToSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
			return nil, offset, err
		}
		if row.ActivatedAt, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
			return nil, offset, err
		}
		if row.Tombstone, offset, err = runtimeMetaReadBool(body, offset); err != nil {
			return nil, offset, err
		}
		if row.TombstoneAt, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
			return nil, offset, err
		}
		if row.SourceVersion, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
			return nil, offset, err
		}
		if row.UpdatedAt, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
			return nil, offset, err
		}
	}
	materializeWireStringPatches(body, patches, totalStrBytes)
	return rows, offset, nil
}

func appendOrdinaryMembership(dst []byte, row metadb.UserChannelMembership) []byte {
	dst = runtimeMetaAppendString(dst, row.UID)
	dst = runtimeMetaAppendString(dst, row.ChannelID)
	dst = runtimeMetaAppendVarint(dst, row.ChannelType)
	dst = runtimeMetaAppendUvarint(dst, row.JoinSeq)
	dst = runtimeMetaAppendUvarint(dst, row.ReadSeq)
	dst = runtimeMetaAppendUvarint(dst, row.DeletedToSeq)
	dst = runtimeMetaAppendVarint(dst, row.ActivatedAt)
	dst = runtimeMetaAppendBool(dst, row.Tombstone)
	dst = runtimeMetaAppendVarint(dst, row.TombstoneAt)
	dst = runtimeMetaAppendUvarint(dst, row.SourceVersion)
	return runtimeMetaAppendVarint(dst, row.UpdatedAt)
}

func readOrdinaryMembershipWithHint(body []byte, offset int, expectedUID string) (metadb.UserChannelMembership, int, error) {
	var row metadb.UserChannelMembership
	var err error
	if row.UID, offset, err = runtimeMetaReadStringMatch(body, offset, expectedUID); err != nil {
		return row, offset, err
	}
	if row.ChannelID, offset, err = runtimeMetaReadString(body, offset); err != nil {
		return row, offset, err
	}
	if row.ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return row, offset, err
	}
	if row.JoinSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return row, offset, err
	}
	if row.ReadSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return row, offset, err
	}
	if row.DeletedToSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return row, offset, err
	}
	if row.ActivatedAt, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return row, offset, err
	}
	if row.Tombstone, offset, err = runtimeMetaReadBool(body, offset); err != nil {
		return row, offset, err
	}
	if row.TombstoneAt, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return row, offset, err
	}
	if row.SourceVersion, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return row, offset, err
	}
	if row.UpdatedAt, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return row, offset, err
	}
	return row, offset, nil
}

func appendCMDMemberships(dst []byte, rows []metadb.UserCMDChannelMembership) []byte {
	dst = runtimeMetaAppendUvarint(dst, uint64(len(rows)))
	for _, row := range rows {
		dst = runtimeMetaAppendString(dst, row.UID)
		dst = runtimeMetaAppendString(dst, row.CommandChannelID)
		dst = runtimeMetaAppendVarint(dst, row.ChannelType)
		dst = runtimeMetaAppendUvarint(dst, row.StartSeq)
		dst = runtimeMetaAppendUvarint(dst, row.AckSeq)
		dst = runtimeMetaAppendBool(dst, row.Tombstone)
		dst = runtimeMetaAppendVarint(dst, row.TombstoneAt)
		dst = runtimeMetaAppendVarint(dst, row.UpdatedAt)
	}
	return dst
}

func readCMDMembershipsWithHint(body []byte, offset int, expectedUID string) ([]metadb.UserCMDChannelMembership, int, error) {
	count, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	if count > membershipRPCMaxRows {
		return nil, offset, fmt.Errorf("metastore: cmd membership count %d exceeds limit", count)
	}
	rows := make([]metadb.UserCMDChannelMembership, int(count))
	offset = next
	uidHint := expectedUID
	for index := range rows {
		row := &rows[index]
		if row.UID, offset, err = runtimeMetaReadStringMatch(body, offset, uidHint); err != nil {
			return nil, offset, err
		}
		if row.UID != "" {
			uidHint = row.UID
		}
		if row.CommandChannelID, offset, err = runtimeMetaReadString(body, offset); err != nil {
			return nil, offset, err
		}
		if row.ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
			return nil, offset, err
		}
		if row.StartSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
			return nil, offset, err
		}
		if row.AckSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
			return nil, offset, err
		}
		if row.Tombstone, offset, err = runtimeMetaReadBool(body, offset); err != nil {
			return nil, offset, err
		}
		if row.TombstoneAt, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
			return nil, offset, err
		}
		if row.UpdatedAt, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
			return nil, offset, err
		}
	}
	return rows, offset, nil
}
