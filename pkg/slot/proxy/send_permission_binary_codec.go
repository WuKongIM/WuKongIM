package proxy

import (
	"encoding/binary"
	"math"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const sendPermissionBinaryRPCServiceID = clusternet.RPCNodeSendPermissionsBinary

var (
	sendPermissionReqBinaryMagic   = [4]byte{'W', 'S', 'P', '1'}
	sendPermissionReplyBinaryMagic = [4]byte{'W', 'S', 'p', '1'}

	// sendPermissionBusyReplyBinary is the pre-encoded WSp1 wire reply for
	// sendPermissionReply{Format: 1, Error: "busy", Groups: []sendPermissionGroupReply{}}.
	sendPermissionBusyReplyBinary = []byte{
		'W', 'S', 'p', '1',
		0x02, // varint(Format = 1)
		0x03, // flags: hasError(0x01) | groupsNonNil(0x02)
		0x04, // len("busy")
		'b', 'u', 's', 'y',
		0x00, // len(Groups) = 0
	}
)

const (
	spReqFlagGroupsNonNil uint8 = 1 << 0

	spGroupFlagReadsNonNil uint8 = 1 << 0

	spReadFlagChannelID     uint8 = 1 << 0
	spReadFlagChannelType   uint8 = 1 << 1
	spReadFlagUID           uint8 = 1 << 2
	spReadFlagSameChannelID uint8 = 1 << 3
	spReadFlagSameUID       uint8 = 1 << 4
	spReadFlagValidMask           = spReadFlagChannelID | spReadFlagChannelType | spReadFlagUID |
		spReadFlagSameChannelID | spReadFlagSameUID

	spReplyFlagHasError     uint8 = 1 << 0
	spReplyFlagGroupsNonNil uint8 = 1 << 1
	spReplyFlagValidMask          = spReplyFlagHasError | spReplyFlagGroupsNonNil

	spReplyGroupFlagResultsNonNil uint8 = 1 << 0

	spStatusEmpty       uint8 = 0
	spStatusOK          uint8 = 1
	spStatusStaleRoute  uint8 = 2
	spStatusUnavailable uint8 = 3
	spStatusBusy        uint8 = 4
	spStatusCustom      uint8 = 255

	spFactFlagFound       uint8 = 1 << 0
	spFactFlagValue       uint8 = 1 << 1
	spFactFlagChannel     uint8 = 1 << 2
	spFactFlagUserPolicy  uint8 = 1 << 3
	spFactFlagPersonFence uint8 = 1 << 4
	spFactFlagAgentMember uint8 = 1 << 5
	spFactFlagValidMask         = spFactFlagFound | spFactFlagValue | spFactFlagChannel |
		spFactFlagUserPolicy | spFactFlagPersonFence | spFactFlagAgentMember

	spChMaskChannelID      uint64 = 1 << 0
	spChMaskChannelType    uint64 = 1 << 1
	spChMaskBan            uint64 = 1 << 2
	spChMaskDisband        uint64 = 1 << 3
	spChMaskSendBan        uint64 = 1 << 4
	spChMaskSendBanVersion uint64 = 1 << 5
	spChMaskAllowStranger  uint64 = 1 << 6
	spChMaskLarge          uint64 = 1 << 7
	spChMaskSubMutVersion  uint64 = 1 << 8
	spChMaskSubCount       uint64 = 1 << 9
	spChMaskDirProjState   uint64 = 1 << 10
	spChMaskDirProjGen     uint64 = 1 << 11
	spChMaskValidAll       uint64 = (1 << 12) - 1

	spUPMaskStatusOK     uint8 = 1 << 0
	spUPMaskStatusCustom uint8 = 1 << 1
	spUPMaskSendBan      uint8 = 1 << 2
	spUPMaskVersion      uint8 = 1 << 3
	spUPMaskPrevious     uint8 = 1 << 4
	spUPMaskValidAll           = spUPMaskStatusOK | spUPMaskStatusCustom | spUPMaskSendBan | spUPMaskVersion | spUPMaskPrevious

	spPrevMaskSendBan  uint8 = 1 << 0
	spPrevMaskVersion  uint8 = 1 << 1
	spPrevMaskValidAll       = spPrevMaskSendBan | spPrevMaskVersion

	spPFMaskChannelEpoch uint8 = 1 << 0
	spPFMaskLeaderEpoch  uint8 = 1 << 1
	spPFMaskRouteGen     uint8 = 1 << 2
	spPFMaskDirGen       uint8 = 1 << 3
	spPFMaskValidAll           = spPFMaskChannelEpoch | spPFMaskLeaderEpoch | spPFMaskRouteGen | spPFMaskDirGen

	spAMMaskChannelID   uint8 = 1 << 0
	spAMMaskChannelType uint8 = 1 << 1
	spAMMaskUID         uint8 = 1 << 2
	spAMMaskActorKind   uint8 = 1 << 3
	spAMMaskWakeMode    uint8 = 1 << 4
	spAMMaskReadOnly    uint8 = 1 << 5
	spAMMaskAttrVersion uint8 = 1 << 6
	spAMMaskUpdatedAt   uint8 = 1 << 7
)

func estimateSendPermissionRequestBinaryBytes(q sendPermissionRequest) int {
	est := 16 + len(q.Groups)*24
	for i := range q.Groups {
		for j := range q.Groups[i].Reads {
			r := &q.Groups[i].Reads[j]
			est += 12 + len(r.Read.ChannelID) + len(r.Read.UID)
		}
	}
	if est > sendPermissionMaxBytes+64 {
		est = sendPermissionMaxBytes + 64
	}
	return est
}

func encodeSendPermissionRequestBinary(q sendPermissionRequest) ([]byte, error) {
	return appendSendPermissionRequestBinary(make([]byte, 0, estimateSendPermissionRequestBinaryBytes(q)), q)
}

func appendSendPermissionRequestBinary(dst []byte, q sendPermissionRequest) ([]byte, error) {
	start := len(dst)
	dst = append(dst, sendPermissionReqBinaryMagic[:]...)
	dst = binary.AppendVarint(dst, int64(q.Format))
	if q.Groups == nil {
		dst = append(dst, 0)
	} else {
		dst = append(dst, spReqFlagGroupsNonNil)
		dst = binary.AppendUvarint(dst, uint64(len(q.Groups)))
		for i := range q.Groups {
			g := &q.Groups[i]
			dst = appendSendPermissionFenceBinary(dst, g.Fence)
			if g.Reads == nil {
				dst = append(dst, 0)
			} else {
				dst = append(dst, spGroupFlagReadsNonNil)
				dst = binary.AppendUvarint(dst, uint64(len(g.Reads)))
				var prevChannelID, prevUID string
				for j := range g.Reads {
					r := &g.Reads[j]
					dst = binary.AppendVarint(dst, int64(r.Index))
					dst = binary.AppendUvarint(dst, uint64(r.HashSlot))
					dst = append(dst, uint8(r.Read.Kind))
					var flags uint8
					if r.Read.ChannelID != "" {
						if r.Read.ChannelID == prevChannelID {
							flags |= spReadFlagSameChannelID
						} else {
							flags |= spReadFlagChannelID
							prevChannelID = r.Read.ChannelID
						}
					}
					if r.Read.ChannelType != 0 {
						flags |= spReadFlagChannelType
					}
					if r.Read.UID != "" {
						if r.Read.UID == prevUID {
							flags |= spReadFlagSameUID
						} else {
							flags |= spReadFlagUID
							prevUID = r.Read.UID
						}
					}
					dst = append(dst, flags)
					if flags&spReadFlagChannelID != 0 {
						dst = appendBinaryString(dst, r.Read.ChannelID)
					}
					if flags&spReadFlagChannelType != 0 {
						dst = binary.AppendVarint(dst, r.Read.ChannelType)
					}
					if flags&spReadFlagUID != 0 {
						dst = appendBinaryString(dst, r.Read.UID)
					}
				}
			}
		}
	}
	if len(dst)-start > sendPermissionMaxBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return dst, nil
}

func decodeSendPermissionRequestBinary(raw []byte, out *sendPermissionRequest) error {
	_, _, err := decodeSendPermissionRequestBinaryInto(raw, out, nil, nil)
	return err
}

func decodeSendPermissionRequestBinaryInto(
	raw []byte,
	out *sendPermissionRequest,
	groupsBuf []sendPermissionGroup,
	readsBuf []sendPermissionRead,
) ([]sendPermissionGroup, []sendPermissionRead, error) {
	if out == nil || len(raw) > sendPermissionMaxBytes || len(raw) < 6 {
		return groupsBuf, readsBuf, metadb.ErrInvalidArgument
	}
	if raw[0] != sendPermissionReqBinaryMagic[0] ||
		raw[1] != sendPermissionReqBinaryMagic[1] ||
		raw[2] != sendPermissionReqBinaryMagic[2] ||
		raw[3] != sendPermissionReqBinaryMagic[3] {
		return groupsBuf, readsBuf, metadb.ErrInvalidArgument
	}
	*out = sendPermissionRequest{}
	pos := 4

	format, n := binary.Varint(raw[pos:])
	if n <= 0 || format < math.MinInt || format > math.MaxInt {
		return groupsBuf, readsBuf, metadb.ErrInvalidArgument
	}
	out.Format = int(format)
	pos += n

	if pos >= len(raw) {
		return groupsBuf, readsBuf, metadb.ErrInvalidArgument
	}
	reqFlags := raw[pos]
	pos++
	if reqFlags&^spReqFlagGroupsNonNil != 0 {
		return groupsBuf, readsBuf, metadb.ErrInvalidArgument
	}
	if reqFlags&spReqFlagGroupsNonNil != 0 {
		groupCount, n := binary.Uvarint(raw[pos:])
		if n <= 0 || groupCount > permissionBatchMaxReads {
			return groupsBuf, readsBuf, metadb.ErrInvalidArgument
		}
		pos += n
		if groupCount == 0 {
			out.Groups = []sendPermissionGroup{}
		} else {
			gc := int(groupCount)
			if cap(groupsBuf) >= gc {
				groupsBuf = groupsBuf[:gc]
				clear(groupsBuf)
			} else {
				groupsBuf = make([]sendPermissionGroup, gc)
			}
			readsBuf = readsBuf[:0]
			totalReads := 0
			for gi := 0; gi < gc; gi++ {
				var fence SendPermissionFence
				var err error
				fence, pos, err = decodeSendPermissionFenceBinary(raw, pos)
				if err != nil {
					return groupsBuf, readsBuf, err
				}
				groupsBuf[gi].Fence = fence
				if pos >= len(raw) {
					return groupsBuf, readsBuf, metadb.ErrInvalidArgument
				}
				gFlags := raw[pos]
				pos++
				if gFlags&^spGroupFlagReadsNonNil != 0 {
					return groupsBuf, readsBuf, metadb.ErrInvalidArgument
				}
				if gFlags&spGroupFlagReadsNonNil == 0 {
					groupsBuf[gi].Reads = nil
					continue
				}
				readCount, n := binary.Uvarint(raw[pos:])
				if n <= 0 || readCount > permissionBatchMaxReads {
					return groupsBuf, readsBuf, metadb.ErrInvalidArgument
				}
				pos += n
				rc := int(readCount)
				if totalReads+rc > permissionBatchMaxReads {
					return groupsBuf, readsBuf, metadb.ErrInvalidArgument
				}
				totalReads += rc
				if rc == 0 {
					groupsBuf[gi].Reads = []sendPermissionRead{}
					continue
				}
				start := len(readsBuf)
				var prevChannelID, prevUID string
				for ri := 0; ri < rc; ri++ {
					var r sendPermissionRead
					idx, n := binary.Varint(raw[pos:])
					if n <= 0 || idx < math.MinInt || idx > math.MaxInt {
						return groupsBuf, readsBuf, metadb.ErrInvalidArgument
					}
					r.Index = int(idx)
					pos += n

					hs, n := binary.Uvarint(raw[pos:])
					if n <= 0 || hs > math.MaxUint16 {
						return groupsBuf, readsBuf, metadb.ErrInvalidArgument
					}
					r.HashSlot = uint16(hs)
					pos += n

					if pos+2 > len(raw) {
						return groupsBuf, readsBuf, metadb.ErrInvalidArgument
					}
					r.Read.Kind = PermissionMetadataReadKind(raw[pos])
					rFlags := raw[pos+1]
					pos += 2
					if rFlags&^spReadFlagValidMask != 0 {
						return groupsBuf, readsBuf, metadb.ErrInvalidArgument
					}
					if (rFlags&spReadFlagChannelID != 0 && rFlags&spReadFlagSameChannelID != 0) ||
						(rFlags&spReadFlagUID != 0 && rFlags&spReadFlagSameUID != 0) {
						return groupsBuf, readsBuf, metadb.ErrInvalidArgument
					}
					if rFlags&spReadFlagSameChannelID != 0 {
						if prevChannelID == "" {
							return groupsBuf, readsBuf, metadb.ErrInvalidArgument
						}
						r.Read.ChannelID = prevChannelID
					} else if rFlags&spReadFlagChannelID != 0 {
						r.Read.ChannelID, pos, err = decodeBinaryInternedString(raw, pos)
						if err != nil {
							return groupsBuf, readsBuf, err
						}
						prevChannelID = r.Read.ChannelID
					}
					if rFlags&spReadFlagChannelType != 0 {
						ct, n := binary.Varint(raw[pos:])
						if n <= 0 {
							return groupsBuf, readsBuf, metadb.ErrInvalidArgument
						}
						r.Read.ChannelType = ct
						pos += n
					}
					if rFlags&spReadFlagSameUID != 0 {
						if prevUID == "" {
							return groupsBuf, readsBuf, metadb.ErrInvalidArgument
						}
						r.Read.UID = prevUID
					} else if rFlags&spReadFlagUID != 0 {
						r.Read.UID, pos, err = decodeBinaryInternedString(raw, pos)
						if err != nil {
							return groupsBuf, readsBuf, err
						}
						prevUID = r.Read.UID
					}
					readsBuf = append(readsBuf, r)
				}
				groupsBuf[gi].Reads = readsBuf[start : start+rc : start+rc]
			}
			out.Groups = groupsBuf
		}
	}
	if pos != len(raw) {
		return groupsBuf, readsBuf, metadb.ErrInvalidArgument
	}
	return groupsBuf, readsBuf, nil
}

func estimateSendPermissionReplyBinaryBytes(r sendPermissionReply) int {
	est := 16 + len(r.Error) + len(r.Groups)*24
	for i := range r.Groups {
		g := &r.Groups[i]
		est += len(g.Status)
		for j := range g.Results {
			f := &g.Results[j].Fact
			est += 8
			if f.Channel != (metadb.Channel{}) {
				est += 24 + len(f.Channel.ChannelID)
			}
			if f.UserPolicy != (metadb.SendBanResult{}) {
				est += 8 + len(f.UserPolicy.Status)
				if f.UserPolicy.Previous != nil {
					est += 12
				}
			}
			if f.PersonDirectoryFence != (metadb.PersonDirectoryAppendFence{}) {
				est += 20
			}
			if f.AgentMember != (metadb.AgentGroupMember{}) {
				est += 24 + len(f.AgentMember.ChannelID) + len(f.AgentMember.UID)
			}
		}
	}
	if est > sendPermissionMaxBytes+64 {
		est = sendPermissionMaxBytes + 64
	}
	return est
}

func encodeSendPermissionReplyBinary(r sendPermissionReply) ([]byte, error) {
	return appendSendPermissionReplyBinary(make([]byte, 0, estimateSendPermissionReplyBinaryBytes(r)), r)
}

func appendSendPermissionReplyBinary(dst []byte, r sendPermissionReply) ([]byte, error) {
	start := len(dst)
	dst = append(dst, sendPermissionReplyBinaryMagic[:]...)
	dst = binary.AppendVarint(dst, int64(r.Format))
	var flags uint8
	if r.Error != "" {
		flags |= spReplyFlagHasError
	}
	if r.Groups != nil {
		flags |= spReplyFlagGroupsNonNil
	}
	dst = append(dst, flags)
	if flags&spReplyFlagHasError != 0 {
		dst = appendBinaryString(dst, r.Error)
	}
	if flags&spReplyFlagGroupsNonNil != 0 {
		dst = binary.AppendUvarint(dst, uint64(len(r.Groups)))
		for i := range r.Groups {
			g := &r.Groups[i]
			dst = appendSendPermissionFenceBinary(dst, g.Fence)
			switch g.Status {
			case "":
				dst = append(dst, spStatusEmpty)
			case "ok":
				dst = append(dst, spStatusOK)
			case "stale_route":
				dst = append(dst, spStatusStaleRoute)
			case "unavailable":
				dst = append(dst, spStatusUnavailable)
			case "busy":
				dst = append(dst, spStatusBusy)
			default:
				dst = append(dst, spStatusCustom)
				dst = appendBinaryString(dst, g.Status)
			}
			if g.Results == nil {
				dst = append(dst, 0)
			} else {
				dst = append(dst, spReplyGroupFlagResultsNonNil)
				dst = binary.AppendUvarint(dst, uint64(len(g.Results)))
				for j := range g.Results {
					v := &g.Results[j]
					dst = append(dst, uint8(v.Kind))
					dst = binary.AppendVarint(dst, int64(v.Index))
					dst = appendPermissionFactBinary(dst, &v.Fact)
				}
			}
		}
	}
	if len(dst)-start > sendPermissionMaxBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return dst, nil
}

func appendPermissionFactBinary(dst []byte, f *metadb.PermissionFact) []byte {
	var flags uint8
	if f.Found {
		flags |= spFactFlagFound
	}
	if f.Value {
		flags |= spFactFlagValue
	}
	if f.Channel != (metadb.Channel{}) {
		flags |= spFactFlagChannel
	}
	if f.UserPolicy != (metadb.SendBanResult{}) {
		flags |= spFactFlagUserPolicy
	}
	if f.PersonDirectoryFence != (metadb.PersonDirectoryAppendFence{}) {
		flags |= spFactFlagPersonFence
	}
	if f.AgentMember != (metadb.AgentGroupMember{}) {
		flags |= spFactFlagAgentMember
	}
	dst = append(dst, flags)

	if flags&spFactFlagChannel != 0 {
		ch := &f.Channel
		var mask uint64
		if ch.ChannelID != "" {
			mask |= spChMaskChannelID
		}
		if ch.ChannelType != 0 {
			mask |= spChMaskChannelType
		}
		if ch.Ban != 0 {
			mask |= spChMaskBan
		}
		if ch.Disband != 0 {
			mask |= spChMaskDisband
		}
		if ch.SendBan != 0 {
			mask |= spChMaskSendBan
		}
		if ch.SendBanVersion != 0 {
			mask |= spChMaskSendBanVersion
		}
		if ch.AllowStranger != 0 {
			mask |= spChMaskAllowStranger
		}
		if ch.Large != 0 {
			mask |= spChMaskLarge
		}
		if ch.SubscriberMutationVersion != 0 {
			mask |= spChMaskSubMutVersion
		}
		if ch.SubscriberCount != 0 {
			mask |= spChMaskSubCount
		}
		if ch.DirectoryProjectionState != 0 {
			mask |= spChMaskDirProjState
		}
		if ch.DirectoryProjectionGeneration != 0 {
			mask |= spChMaskDirProjGen
		}
		dst = binary.AppendUvarint(dst, mask)
		if mask&spChMaskChannelID != 0 {
			dst = appendBinaryString(dst, ch.ChannelID)
		}
		if mask&spChMaskChannelType != 0 {
			dst = binary.AppendVarint(dst, ch.ChannelType)
		}
		if mask&spChMaskBan != 0 {
			dst = binary.AppendVarint(dst, ch.Ban)
		}
		if mask&spChMaskDisband != 0 {
			dst = binary.AppendVarint(dst, ch.Disband)
		}
		if mask&spChMaskSendBan != 0 {
			dst = binary.AppendVarint(dst, ch.SendBan)
		}
		if mask&spChMaskSendBanVersion != 0 {
			dst = binary.AppendUvarint(dst, ch.SendBanVersion)
		}
		if mask&spChMaskAllowStranger != 0 {
			dst = binary.AppendVarint(dst, ch.AllowStranger)
		}
		if mask&spChMaskLarge != 0 {
			dst = binary.AppendVarint(dst, ch.Large)
		}
		if mask&spChMaskSubMutVersion != 0 {
			dst = binary.AppendUvarint(dst, ch.SubscriberMutationVersion)
		}
		if mask&spChMaskSubCount != 0 {
			dst = binary.AppendUvarint(dst, ch.SubscriberCount)
		}
		if mask&spChMaskDirProjState != 0 {
			dst = binary.AppendUvarint(dst, uint64(ch.DirectoryProjectionState))
		}
		if mask&spChMaskDirProjGen != 0 {
			dst = binary.AppendUvarint(dst, ch.DirectoryProjectionGeneration)
		}
	}

	if flags&spFactFlagUserPolicy != 0 {
		up := &f.UserPolicy
		var mask uint8
		if up.Status == "ok" {
			mask |= spUPMaskStatusOK
		} else if up.Status != "" {
			mask |= spUPMaskStatusCustom
		}
		if up.SendBan != 0 {
			mask |= spUPMaskSendBan
		}
		if up.Version != 0 {
			mask |= spUPMaskVersion
		}
		if up.Previous != nil {
			mask |= spUPMaskPrevious
		}
		dst = append(dst, mask)
		if mask&spUPMaskStatusCustom != 0 {
			dst = appendBinaryString(dst, up.Status)
		}
		if mask&spUPMaskSendBan != 0 {
			dst = binary.AppendVarint(dst, up.SendBan)
		}
		if mask&spUPMaskVersion != 0 {
			dst = binary.AppendUvarint(dst, up.Version)
		}
		if mask&spUPMaskPrevious != 0 {
			var pMask uint8
			if up.Previous.SendBan != 0 {
				pMask |= spPrevMaskSendBan
			}
			if up.Previous.Version != 0 {
				pMask |= spPrevMaskVersion
			}
			dst = append(dst, pMask)
			if pMask&spPrevMaskSendBan != 0 {
				dst = binary.AppendVarint(dst, up.Previous.SendBan)
			}
			if pMask&spPrevMaskVersion != 0 {
				dst = binary.AppendUvarint(dst, up.Previous.Version)
			}
		}
	}

	if flags&spFactFlagPersonFence != 0 {
		pf := &f.PersonDirectoryFence
		var mask uint8
		if pf.ChannelEpoch != 0 {
			mask |= spPFMaskChannelEpoch
		}
		if pf.LeaderEpoch != 0 {
			mask |= spPFMaskLeaderEpoch
		}
		if pf.RouteGeneration != 0 {
			mask |= spPFMaskRouteGen
		}
		if pf.DirectoryGeneration != 0 {
			mask |= spPFMaskDirGen
		}
		dst = append(dst, mask)
		if mask&spPFMaskChannelEpoch != 0 {
			dst = binary.AppendUvarint(dst, pf.ChannelEpoch)
		}
		if mask&spPFMaskLeaderEpoch != 0 {
			dst = binary.AppendUvarint(dst, pf.LeaderEpoch)
		}
		if mask&spPFMaskRouteGen != 0 {
			dst = binary.AppendUvarint(dst, pf.RouteGeneration)
		}
		if mask&spPFMaskDirGen != 0 {
			dst = binary.AppendUvarint(dst, pf.DirectoryGeneration)
		}
	}

	if flags&spFactFlagAgentMember != 0 {
		am := &f.AgentMember
		var mask uint8
		if am.ChannelID != "" {
			mask |= spAMMaskChannelID
		}
		if am.ChannelType != 0 {
			mask |= spAMMaskChannelType
		}
		if am.UID != "" {
			mask |= spAMMaskUID
		}
		if am.ActorKind != 0 {
			mask |= spAMMaskActorKind
		}
		if am.WakeMode != 0 {
			mask |= spAMMaskWakeMode
		}
		if am.ReadOnly {
			mask |= spAMMaskReadOnly
		}
		if am.AttrVersion != 0 {
			mask |= spAMMaskAttrVersion
		}
		if am.UpdatedAt != 0 {
			mask |= spAMMaskUpdatedAt
		}
		dst = append(dst, mask)
		if mask&spAMMaskChannelID != 0 {
			dst = appendBinaryString(dst, am.ChannelID)
		}
		if mask&spAMMaskChannelType != 0 {
			dst = binary.AppendVarint(dst, am.ChannelType)
		}
		if mask&spAMMaskUID != 0 {
			dst = appendBinaryString(dst, am.UID)
		}
		if mask&spAMMaskActorKind != 0 {
			dst = append(dst, am.ActorKind)
		}
		if mask&spAMMaskWakeMode != 0 {
			dst = append(dst, am.WakeMode)
		}
		if mask&spAMMaskAttrVersion != 0 {
			dst = binary.AppendUvarint(dst, am.AttrVersion)
		}
		if mask&spAMMaskUpdatedAt != 0 {
			dst = binary.AppendVarint(dst, am.UpdatedAt)
		}
	}
	return dst
}

func decodeSendPermissionReplyBinary(raw []byte, out *sendPermissionReply) error {
	_, _, err := decodeSendPermissionReplyBinaryInto(raw, out, nil, nil)
	return err
}

func decodeSendPermissionReplyBinaryInto(
	raw []byte,
	out *sendPermissionReply,
	groupsBuf []sendPermissionGroupReply,
	valuesBuf []sendPermissionValue,
) ([]sendPermissionGroupReply, []sendPermissionValue, error) {
	if out == nil || len(raw) > sendPermissionMaxBytes || len(raw) < 6 {
		return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
	}
	if raw[0] != sendPermissionReplyBinaryMagic[0] ||
		raw[1] != sendPermissionReplyBinaryMagic[1] ||
		raw[2] != sendPermissionReplyBinaryMagic[2] ||
		raw[3] != sendPermissionReplyBinaryMagic[3] {
		return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
	}
	*out = sendPermissionReply{}
	pos := 4

	format, n := binary.Varint(raw[pos:])
	if n <= 0 || format < math.MinInt || format > math.MaxInt {
		return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
	}
	out.Format = int(format)
	pos += n

	if pos >= len(raw) {
		return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
	}
	flags := raw[pos]
	pos++
	if flags&^spReplyFlagValidMask != 0 {
		return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
	}
	var err error
	if flags&spReplyFlagHasError != 0 {
		out.Error, pos, err = decodeBinaryString(raw, pos)
		if err != nil {
			return groupsBuf, valuesBuf, err
		}
	}
	if flags&spReplyFlagGroupsNonNil != 0 {
		groupCount, n := binary.Uvarint(raw[pos:])
		if n <= 0 || groupCount > permissionBatchMaxReads {
			return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
		}
		pos += n
		if groupCount == 0 {
			out.Groups = []sendPermissionGroupReply{}
		} else {
			gc := int(groupCount)
			if cap(groupsBuf) >= gc {
				groupsBuf = groupsBuf[:gc]
				clear(groupsBuf)
			} else {
				groupsBuf = make([]sendPermissionGroupReply, gc, sendPermPow2Cap(gc, 8, sendPermScratchMaxCap))
			}
			valuesBuf = valuesBuf[:0]
			totalValues := 0
			for gi := 0; gi < gc; gi++ {
				var fence SendPermissionFence
				fence, pos, err = decodeSendPermissionFenceBinary(raw, pos)
				if err != nil {
					return groupsBuf, valuesBuf, err
				}
				groupsBuf[gi].Fence = fence
				if pos >= len(raw) {
					return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
				}
				statusCode := raw[pos]
				pos++
				switch statusCode {
				case spStatusEmpty:
					groupsBuf[gi].Status = ""
				case spStatusOK:
					groupsBuf[gi].Status = "ok"
				case spStatusStaleRoute:
					groupsBuf[gi].Status = "stale_route"
				case spStatusUnavailable:
					groupsBuf[gi].Status = "unavailable"
				case spStatusBusy:
					groupsBuf[gi].Status = "busy"
				case spStatusCustom:
					groupsBuf[gi].Status, pos, err = decodeBinaryString(raw, pos)
					if err != nil {
						return groupsBuf, valuesBuf, err
					}
				default:
					return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
				}

				if pos >= len(raw) {
					return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
				}
				gFlags := raw[pos]
				pos++
				if gFlags&^spReplyGroupFlagResultsNonNil != 0 {
					return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
				}
				if gFlags&spReplyGroupFlagResultsNonNil == 0 {
					groupsBuf[gi].Results = nil
					continue
				}
				valCount, n := binary.Uvarint(raw[pos:])
				if n <= 0 || valCount > permissionBatchMaxReads {
					return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
				}
				pos += n
				vc := int(valCount)
				if totalValues+vc > permissionBatchMaxReads {
					return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
				}
				totalValues += vc
				if vc == 0 {
					groupsBuf[gi].Results = []sendPermissionValue{}
					continue
				}
				start := len(valuesBuf)
				need := start + vc
				if cap(valuesBuf) < need {
					grown := make([]sendPermissionValue, need, sendPermPow2Cap(need, 32, sendPermScratchMaxCap))
					copy(grown, valuesBuf)
					offset := 0
					for prev := 0; prev < gi; prev++ {
						prevLen := len(groupsBuf[prev].Results)
						if prevLen > 0 {
							groupsBuf[prev].Results = grown[offset : offset+prevLen : offset+prevLen]
							offset += prevLen
						}
					}
					valuesBuf = grown
				} else {
					valuesBuf = valuesBuf[:need]
					clear(valuesBuf[start:need])
				}
				for vi := 0; vi < vc; vi++ {
					if pos >= len(raw) {
						return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
					}
					dstVal := &valuesBuf[start+vi]
					dstVal.Kind = PermissionMetadataReadKind(raw[pos])
					pos++

					idx, n := binary.Varint(raw[pos:])
					if n <= 0 || idx < math.MinInt || idx > math.MaxInt {
						return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
					}
					dstVal.Index = int(idx)
					pos += n

					pos, err = decodePermissionFactBinary(raw, pos, &dstVal.Fact)
					if err != nil {
						return groupsBuf, valuesBuf, err
					}
				}
				groupsBuf[gi].Results = valuesBuf[start:need:need]
			}
			out.Groups = groupsBuf
		}
	}
	if pos != len(raw) {
		return groupsBuf, valuesBuf, metadb.ErrInvalidArgument
	}
	return groupsBuf, valuesBuf, nil
}

func decodePermissionFactBinary(raw []byte, pos int, f *metadb.PermissionFact) (int, error) {
	if pos >= len(raw) {
		return pos, metadb.ErrInvalidArgument
	}
	flags := raw[pos]
	pos++
	if flags&^spFactFlagValidMask != 0 {
		return pos, metadb.ErrInvalidArgument
	}
	f.Found = flags&spFactFlagFound != 0
	f.Value = flags&spFactFlagValue != 0
	var err error

	if flags&spFactFlagChannel != 0 {
		mask, n := binary.Uvarint(raw[pos:])
		if n <= 0 || mask&^spChMaskValidAll != 0 {
			return pos, metadb.ErrInvalidArgument
		}
		pos += n
		ch := &f.Channel
		if mask&spChMaskChannelID != 0 {
			ch.ChannelID, pos, err = decodeBinaryInternedString(raw, pos)
			if err != nil {
				return pos, err
			}
		}
		if mask&spChMaskChannelType != 0 {
			v, n := binary.Varint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			ch.ChannelType = v
			pos += n
		}
		if mask&spChMaskBan != 0 {
			v, n := binary.Varint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			ch.Ban = v
			pos += n
		}
		if mask&spChMaskDisband != 0 {
			v, n := binary.Varint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			ch.Disband = v
			pos += n
		}
		if mask&spChMaskSendBan != 0 {
			v, n := binary.Varint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			ch.SendBan = v
			pos += n
		}
		if mask&spChMaskSendBanVersion != 0 {
			v, n := binary.Uvarint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			ch.SendBanVersion = v
			pos += n
		}
		if mask&spChMaskAllowStranger != 0 {
			v, n := binary.Varint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			ch.AllowStranger = v
			pos += n
		}
		if mask&spChMaskLarge != 0 {
			v, n := binary.Varint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			ch.Large = v
			pos += n
		}
		if mask&spChMaskSubMutVersion != 0 {
			v, n := binary.Uvarint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			ch.SubscriberMutationVersion = v
			pos += n
		}
		if mask&spChMaskSubCount != 0 {
			v, n := binary.Uvarint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			ch.SubscriberCount = v
			pos += n
		}
		if mask&spChMaskDirProjState != 0 {
			v, n := binary.Uvarint(raw[pos:])
			if n <= 0 || v > math.MaxUint8 {
				return pos, metadb.ErrInvalidArgument
			}
			ch.DirectoryProjectionState = metadb.DirectoryProjectionState(v)
			pos += n
		}
		if mask&spChMaskDirProjGen != 0 {
			v, n := binary.Uvarint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			ch.DirectoryProjectionGeneration = v
			pos += n
		}
	}

	if flags&spFactFlagUserPolicy != 0 {
		if pos >= len(raw) {
			return pos, metadb.ErrInvalidArgument
		}
		mask := raw[pos]
		pos++
		if mask&^spUPMaskValidAll != 0 || (mask&spUPMaskStatusOK != 0 && mask&spUPMaskStatusCustom != 0) {
			return pos, metadb.ErrInvalidArgument
		}
		up := &f.UserPolicy
		if mask&spUPMaskStatusOK != 0 {
			up.Status = "ok"
		} else if mask&spUPMaskStatusCustom != 0 {
			up.Status, pos, err = decodeBinaryString(raw, pos)
			if err != nil {
				return pos, err
			}
		}
		if mask&spUPMaskSendBan != 0 {
			v, n := binary.Varint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			up.SendBan = v
			pos += n
		}
		if mask&spUPMaskVersion != 0 {
			v, n := binary.Uvarint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			up.Version = v
			pos += n
		}
		if mask&spUPMaskPrevious != 0 {
			if pos >= len(raw) {
				return pos, metadb.ErrInvalidArgument
			}
			pMask := raw[pos]
			pos++
			if pMask&^spPrevMaskValidAll != 0 {
				return pos, metadb.ErrInvalidArgument
			}
			prev := &metadb.SendBanPolicy{}
			if pMask&spPrevMaskSendBan != 0 {
				v, n := binary.Varint(raw[pos:])
				if n <= 0 {
					return pos, metadb.ErrInvalidArgument
				}
				prev.SendBan = v
				pos += n
			}
			if pMask&spPrevMaskVersion != 0 {
				v, n := binary.Uvarint(raw[pos:])
				if n <= 0 {
					return pos, metadb.ErrInvalidArgument
				}
				prev.Version = v
				pos += n
			}
			up.Previous = prev
		}
	}

	if flags&spFactFlagPersonFence != 0 {
		if pos >= len(raw) {
			return pos, metadb.ErrInvalidArgument
		}
		mask := raw[pos]
		pos++
		if mask&^spPFMaskValidAll != 0 {
			return pos, metadb.ErrInvalidArgument
		}
		pf := &f.PersonDirectoryFence
		if mask&spPFMaskChannelEpoch != 0 {
			v, n := binary.Uvarint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			pf.ChannelEpoch = v
			pos += n
		}
		if mask&spPFMaskLeaderEpoch != 0 {
			v, n := binary.Uvarint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			pf.LeaderEpoch = v
			pos += n
		}
		if mask&spPFMaskRouteGen != 0 {
			v, n := binary.Uvarint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			pf.RouteGeneration = v
			pos += n
		}
		if mask&spPFMaskDirGen != 0 {
			v, n := binary.Uvarint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			pf.DirectoryGeneration = v
			pos += n
		}
	}

	if flags&spFactFlagAgentMember != 0 {
		if pos >= len(raw) {
			return pos, metadb.ErrInvalidArgument
		}
		mask := raw[pos]
		pos++
		am := &f.AgentMember
		am.ReadOnly = mask&spAMMaskReadOnly != 0
		if mask&spAMMaskChannelID != 0 {
			am.ChannelID, pos, err = decodeBinaryInternedString(raw, pos)
			if err != nil {
				return pos, err
			}
		}
		if mask&spAMMaskChannelType != 0 {
			v, n := binary.Varint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			am.ChannelType = v
			pos += n
		}
		if mask&spAMMaskUID != 0 {
			am.UID, pos, err = decodeBinaryInternedString(raw, pos)
			if err != nil {
				return pos, err
			}
		}
		if mask&spAMMaskActorKind != 0 {
			if pos >= len(raw) {
				return pos, metadb.ErrInvalidArgument
			}
			am.ActorKind = raw[pos]
			pos++
		}
		if mask&spAMMaskWakeMode != 0 {
			if pos >= len(raw) {
				return pos, metadb.ErrInvalidArgument
			}
			am.WakeMode = raw[pos]
			pos++
		}
		if mask&spAMMaskAttrVersion != 0 {
			v, n := binary.Uvarint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			am.AttrVersion = v
			pos += n
		}
		if mask&spAMMaskUpdatedAt != 0 {
			v, n := binary.Varint(raw[pos:])
			if n <= 0 {
				return pos, metadb.ErrInvalidArgument
			}
			am.UpdatedAt = v
			pos += n
		}
	}
	return pos, nil
}

func appendSendPermissionFenceBinary(dst []byte, f SendPermissionFence) []byte {
	dst = binary.AppendUvarint(dst, f.SlotID)
	dst = binary.AppendUvarint(dst, f.LeaderNodeID)
	dst = binary.AppendUvarint(dst, f.LeaderTerm)
	dst = binary.AppendUvarint(dst, f.ConfigEpoch)
	return binary.AppendUvarint(dst, f.RouteRevision)
}

func decodeSendPermissionFenceBinary(raw []byte, pos int) (SendPermissionFence, int, error) {
	var f SendPermissionFence
	v, n := binary.Uvarint(raw[pos:])
	if n <= 0 {
		return f, pos, metadb.ErrInvalidArgument
	}
	f.SlotID = v
	pos += n
	v, n = binary.Uvarint(raw[pos:])
	if n <= 0 {
		return f, pos, metadb.ErrInvalidArgument
	}
	f.LeaderNodeID = v
	pos += n
	v, n = binary.Uvarint(raw[pos:])
	if n <= 0 {
		return f, pos, metadb.ErrInvalidArgument
	}
	f.LeaderTerm = v
	pos += n
	v, n = binary.Uvarint(raw[pos:])
	if n <= 0 {
		return f, pos, metadb.ErrInvalidArgument
	}
	f.ConfigEpoch = v
	pos += n
	v, n = binary.Uvarint(raw[pos:])
	if n <= 0 {
		return f, pos, metadb.ErrInvalidArgument
	}
	f.RouteRevision = v
	pos += n
	return f, pos, nil
}

func appendBinaryString(dst []byte, s string) []byte {
	dst = binary.AppendUvarint(dst, uint64(len(s)))
	return append(dst, s...)
}

func decodeBinaryString(raw []byte, pos int) (string, int, error) {
	slen, n := binary.Uvarint(raw[pos:])
	if n <= 0 {
		return "", pos, metadb.ErrInvalidArgument
	}
	pos += n
	if slen > uint64(len(raw)-pos) {
		return "", pos, metadb.ErrInvalidArgument
	}
	end := pos + int(slen)
	return string(raw[pos:end]), end, nil
}

func decodeBinaryInternedString(raw []byte, pos int) (string, int, error) {
	slen, n := binary.Uvarint(raw[pos:])
	if n <= 0 {
		return "", pos, metadb.ErrInvalidArgument
	}
	pos += n
	if slen > uint64(len(raw)-pos) {
		return "", pos, metadb.ErrInvalidArgument
	}
	end := pos + int(slen)
	if s, ok := internPermissionReadBytes(raw[pos:end]); ok {
		return s, end, nil
	}
	return string(raw[pos:end]), end, nil
}
