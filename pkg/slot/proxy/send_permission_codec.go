package proxy

import (
	"bytes"
	"math"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const hexLowerDigits = "0123456789abcdef"

func estimateSendPermissionRequestJSONBytes(q sendPermissionRequest) int {
	est := 32 + len(q.Groups)*140
	for i := range q.Groups {
		for j := range q.Groups[i].Reads {
			est += estimateSendPermissionReadJSONBytes(q.Groups[i].Reads[j]) + 2
		}
	}
	if est > sendPermissionMaxBytes+64 {
		est = sendPermissionMaxBytes + 64
	}
	return est
}

// encodeSendPermissionRequestJSON encodes q into strict encoding/json-compatible
// wire bytes without reflection.
func encodeSendPermissionRequestJSON(q sendPermissionRequest) ([]byte, error) {
	return appendSendPermissionRequestJSON(make([]byte, 0, estimateSendPermissionRequestJSONBytes(q)), q)
}

// appendSendPermissionRequestJSON appends the strict encoding/json-compatible
// wire representation of q to dst without reflection.
func appendSendPermissionRequestJSON(b []byte, q sendPermissionRequest) ([]byte, error) {
	start := len(b)
	b = append(b, `{"format":`...)
	b = strconv.AppendInt(b, int64(q.Format), 10)
	b = append(b, `,"groups":`...)
	if q.Groups == nil {
		b = append(b, "null"...)
	} else {
		b = append(b, '[')
		for i := range q.Groups {
			if i > 0 {
				b = append(b, ',')
			}
			g := &q.Groups[i]
			b = append(b, `{"Fence":`...)
			b = appendSendPermissionFenceJSON(b, g.Fence)
			b = append(b, `,"Reads":`...)
			if g.Reads == nil {
				b = append(b, "null"...)
			} else {
				b = append(b, '[')
				for j := range g.Reads {
					if j > 0 {
						b = append(b, ',')
					}
					r := &g.Reads[j]
					b = append(b, `{"Index":`...)
					b = strconv.AppendInt(b, int64(r.Index), 10)
					b = append(b, `,"HashSlot":`...)
					b = strconv.AppendUint(b, uint64(r.HashSlot), 10)
					b = append(b, `,"Read":{"Kind":`...)
					b = strconv.AppendUint(b, uint64(r.Read.Kind), 10)
					if r.Read.ChannelID != "" {
						b = append(b, `,"ChannelID":`...)
						b = appendJSONStringHTMLSafe(b, r.Read.ChannelID)
					}
					if r.Read.ChannelType != 0 {
						b = append(b, `,"ChannelType":`...)
						b = strconv.AppendInt(b, r.Read.ChannelType, 10)
					}
					if r.Read.UID != "" {
						b = append(b, `,"UID":`...)
						b = appendJSONStringHTMLSafe(b, r.Read.UID)
					}
					b = append(b, "}}"...)
				}
				b = append(b, ']')
			}
			b = append(b, '}')
		}
		b = append(b, ']')
	}
	b = append(b, '}')
	if len(b)-start > sendPermissionMaxBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return b, nil
}

func estimateSendPermissionReplyJSONBytes(r sendPermissionReply) int {
	est := 48 + len(r.Error) + len(r.Groups)*160
	for i := range r.Groups {
		g := &r.Groups[i]
		est += len(g.Status)
		for j := range g.Results {
			f := &g.Results[j].Fact
			est += 48
			if f.Found {
				est += 13
			}
			if f.Value {
				est += 13
			}
			if f.Channel != (metadb.Channel{}) {
				est += 192 + len(f.Channel.ChannelID)
			}
			if f.UserPolicy != (metadb.SendBanResult{}) {
				est += 64 + len(f.UserPolicy.Status)
				if f.UserPolicy.Previous != nil {
					est += 72
				}
			}
			if f.PersonDirectoryFence != (metadb.PersonDirectoryAppendFence{}) {
				est += 140
			}
			if f.AgentMember != (metadb.AgentGroupMember{}) {
				est += 180 + len(f.AgentMember.ChannelID) + len(f.AgentMember.UID)
			}
		}
	}
	if est > sendPermissionMaxBytes+64 {
		est = sendPermissionMaxBytes + 64
	}
	return est
}

// encodeSendPermissionReplyJSON encodes r into strict encoding/json-compatible
// wire bytes without reflection.
func encodeSendPermissionReplyJSON(r sendPermissionReply) ([]byte, error) {
	return appendSendPermissionReplyJSON(make([]byte, 0, estimateSendPermissionReplyJSONBytes(r)), r)
}

// appendSendPermissionReplyJSON appends the strict encoding/json-compatible
// wire representation of r to dst without reflection.
func appendSendPermissionReplyJSON(b []byte, r sendPermissionReply) ([]byte, error) {
	start := len(b)
	b = append(b, '{')
	if r.Error != "" {
		b = append(b, `"error":`...)
		b = appendJSONStringHTMLSafe(b, r.Error)
		b = append(b, ',')
	}
	b = append(b, `"format":`...)
	b = strconv.AppendInt(b, int64(r.Format), 10)
	b = append(b, `,"groups":`...)
	if r.Groups == nil {
		b = append(b, "null"...)
	} else {
		b = append(b, '[')
		for i := range r.Groups {
			if i > 0 {
				b = append(b, ',')
			}
			g := &r.Groups[i]
			b = append(b, `{"Fence":`...)
			b = appendSendPermissionFenceJSON(b, g.Fence)
			b = append(b, `,"Status":`...)
			b = appendJSONStringHTMLSafe(b, g.Status)
			b = append(b, `,"Results":`...)
			if g.Results == nil {
				b = append(b, "null"...)
			} else {
				b = append(b, '[')
				for j := range g.Results {
					if j > 0 {
						b = append(b, ',')
					}
					v := &g.Results[j]
					b = append(b, `{"Kind":`...)
					b = strconv.AppendUint(b, uint64(v.Kind), 10)
					b = append(b, `,"Index":`...)
					b = strconv.AppendInt(b, int64(v.Index), 10)
					b = append(b, `,"Fact":`...)
					b = appendPermissionFactJSON(b, &v.Fact)
					b = append(b, '}')
				}
				b = append(b, ']')
			}
			b = append(b, '}')
		}
		b = append(b, ']')
	}
	b = append(b, '}')
	if len(b)-start > sendPermissionMaxBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return b, nil
}

func appendSendPermissionFenceJSON(b []byte, f SendPermissionFence) []byte {
	b = append(b, `{"SlotID":`...)
	b = strconv.AppendUint(b, f.SlotID, 10)
	b = append(b, `,"LeaderNodeID":`...)
	b = strconv.AppendUint(b, f.LeaderNodeID, 10)
	b = append(b, `,"LeaderTerm":`...)
	b = strconv.AppendUint(b, f.LeaderTerm, 10)
	b = append(b, `,"ConfigEpoch":`...)
	b = strconv.AppendUint(b, f.ConfigEpoch, 10)
	b = append(b, `,"RouteRevision":`...)
	b = strconv.AppendUint(b, f.RouteRevision, 10)
	return append(b, '}')
}

func appendPermissionFactJSON(b []byte, f *metadb.PermissionFact) []byte {
	b = append(b, '{')
	wrote := false
	if f.PersonDirectoryFence != (metadb.PersonDirectoryAppendFence{}) {
		pf := f.PersonDirectoryFence
		b = append(b, `"PersonDirectoryFence":{`...)
		pfWrote := false
		if pf.ChannelEpoch != 0 {
			b = append(b, `"ChannelEpoch":`...)
			b = strconv.AppendUint(b, pf.ChannelEpoch, 10)
			pfWrote = true
		}
		if pf.LeaderEpoch != 0 {
			if pfWrote {
				b = append(b, ',')
			}
			b = append(b, `"LeaderEpoch":`...)
			b = strconv.AppendUint(b, pf.LeaderEpoch, 10)
			pfWrote = true
		}
		if pf.RouteGeneration != 0 {
			if pfWrote {
				b = append(b, ',')
			}
			b = append(b, `"RouteGeneration":`...)
			b = strconv.AppendUint(b, pf.RouteGeneration, 10)
			pfWrote = true
		}
		if pf.DirectoryGeneration != 0 {
			if pfWrote {
				b = append(b, ',')
			}
			b = append(b, `"DirectoryGeneration":`...)
			b = strconv.AppendUint(b, pf.DirectoryGeneration, 10)
		}
		b = append(b, '}')
		wrote = true
	}
	if f.Channel != (metadb.Channel{}) {
		if wrote {
			b = append(b, ',')
		}
		ch := &f.Channel
		b = append(b, `"Channel":{`...)
		chWrote := false
		if ch.ChannelID != "" {
			b = append(b, `"ChannelID":`...)
			b = appendJSONStringHTMLSafe(b, ch.ChannelID)
			chWrote = true
		}
		if ch.ChannelType != 0 {
			if chWrote {
				b = append(b, ',')
			}
			b = append(b, `"ChannelType":`...)
			b = strconv.AppendInt(b, ch.ChannelType, 10)
			chWrote = true
		}
		if ch.Ban != 0 {
			if chWrote {
				b = append(b, ',')
			}
			b = append(b, `"Ban":`...)
			b = strconv.AppendInt(b, ch.Ban, 10)
			chWrote = true
		}
		if ch.Disband != 0 {
			if chWrote {
				b = append(b, ',')
			}
			b = append(b, `"Disband":`...)
			b = strconv.AppendInt(b, ch.Disband, 10)
			chWrote = true
		}
		if ch.SendBan != 0 {
			if chWrote {
				b = append(b, ',')
			}
			b = append(b, `"SendBan":`...)
			b = strconv.AppendInt(b, ch.SendBan, 10)
			chWrote = true
		}
		if ch.SendBanVersion != 0 {
			if chWrote {
				b = append(b, ',')
			}
			b = append(b, `"SendBanVersion":`...)
			b = strconv.AppendUint(b, ch.SendBanVersion, 10)
			chWrote = true
		}
		if ch.AllowStranger != 0 {
			if chWrote {
				b = append(b, ',')
			}
			b = append(b, `"AllowStranger":`...)
			b = strconv.AppendInt(b, ch.AllowStranger, 10)
			chWrote = true
		}
		if ch.Large != 0 {
			if chWrote {
				b = append(b, ',')
			}
			b = append(b, `"Large":`...)
			b = strconv.AppendInt(b, ch.Large, 10)
			chWrote = true
		}
		if ch.SubscriberMutationVersion != 0 {
			if chWrote {
				b = append(b, ',')
			}
			b = append(b, `"SubscriberMutationVersion":`...)
			b = strconv.AppendUint(b, ch.SubscriberMutationVersion, 10)
			chWrote = true
		}
		if ch.SubscriberCount != 0 {
			if chWrote {
				b = append(b, ',')
			}
			b = append(b, `"SubscriberCount":`...)
			b = strconv.AppendUint(b, ch.SubscriberCount, 10)
			chWrote = true
		}
		if ch.DirectoryProjectionState != 0 {
			if chWrote {
				b = append(b, ',')
			}
			b = append(b, `"DirectoryProjectionState":`...)
			b = strconv.AppendUint(b, uint64(ch.DirectoryProjectionState), 10)
			chWrote = true
		}
		if ch.DirectoryProjectionGeneration != 0 {
			if chWrote {
				b = append(b, ',')
			}
			b = append(b, `"DirectoryProjectionGeneration":`...)
			b = strconv.AppendUint(b, ch.DirectoryProjectionGeneration, 10)
		}
		b = append(b, '}')
		wrote = true
	}
	if f.UserPolicy != (metadb.SendBanResult{}) {
		if wrote {
			b = append(b, ',')
		}
		up := &f.UserPolicy
		b = append(b, `"UserPolicy":{`...)
		upWrote := false
		if up.Status != "" {
			b = append(b, `"status":`...)
			b = appendJSONStringHTMLSafe(b, up.Status)
			upWrote = true
		}
		if up.SendBan != 0 {
			if upWrote {
				b = append(b, ',')
			}
			b = append(b, `"send_ban":`...)
			b = strconv.AppendInt(b, up.SendBan, 10)
			upWrote = true
		}
		if up.Version != 0 {
			if upWrote {
				b = append(b, ',')
			}
			b = append(b, `"send_ban_version":`...)
			b = strconv.AppendUint(b, up.Version, 10)
			upWrote = true
		}
		if up.Previous != nil {
			if upWrote {
				b = append(b, ',')
			}
			b = append(b, `"previous_policy":{`...)
			prevWrote := false
			if up.Previous.SendBan != 0 {
				b = append(b, `"send_ban":`...)
				b = strconv.AppendInt(b, up.Previous.SendBan, 10)
				prevWrote = true
			}
			if up.Previous.Version != 0 {
				if prevWrote {
					b = append(b, ',')
				}
				b = append(b, `"send_ban_version":`...)
				b = strconv.AppendUint(b, up.Previous.Version, 10)
			}
			b = append(b, '}')
		}
		b = append(b, '}')
		wrote = true
	}
	if f.AgentMember != (metadb.AgentGroupMember{}) {
		if wrote {
			b = append(b, ',')
		}
		am := &f.AgentMember
		b = append(b, `"AgentMember":{`...)
		amWrote := false
		if am.ChannelID != "" {
			b = append(b, `"channel_id":`...)
			b = appendJSONStringHTMLSafe(b, am.ChannelID)
			amWrote = true
		}
		if am.ChannelType != 0 {
			if amWrote {
				b = append(b, ',')
			}
			b = append(b, `"channel_type":`...)
			b = strconv.AppendInt(b, am.ChannelType, 10)
			amWrote = true
		}
		if am.UID != "" {
			if amWrote {
				b = append(b, ',')
			}
			b = append(b, `"uid":`...)
			b = appendJSONStringHTMLSafe(b, am.UID)
			amWrote = true
		}
		if am.ActorKind != 0 {
			if amWrote {
				b = append(b, ',')
			}
			b = append(b, `"actor_kind":`...)
			b = strconv.AppendUint(b, uint64(am.ActorKind), 10)
			amWrote = true
		}
		if am.WakeMode != 0 {
			if amWrote {
				b = append(b, ',')
			}
			b = append(b, `"wake_mode":`...)
			b = strconv.AppendUint(b, uint64(am.WakeMode), 10)
			amWrote = true
		}
		if am.ReadOnly {
			if amWrote {
				b = append(b, ',')
			}
			b = append(b, `"read_only":true`...)
			amWrote = true
		}
		if am.AttrVersion != 0 {
			if amWrote {
				b = append(b, ',')
			}
			b = append(b, `"attr_version":`...)
			b = strconv.AppendUint(b, am.AttrVersion, 10)
			amWrote = true
		}
		if am.UpdatedAt != 0 {
			if amWrote {
				b = append(b, ',')
			}
			b = append(b, `"updated_at":`...)
			b = strconv.AppendInt(b, am.UpdatedAt, 10)
		}
		b = append(b, '}')
		wrote = true
	}
	if f.Found {
		if wrote {
			b = append(b, ',')
		}
		b = append(b, `"Found":true`...)
		wrote = true
	}
	if f.Value {
		if wrote {
			b = append(b, ',')
		}
		b = append(b, `"Value":true`...)
	}
	return append(b, '}')
}

// appendJSONStringHTMLSafe matches encoding/json.Marshal's HTML-safe string
// encoding (including <, >, &, U+2028, U+2029, and invalid UTF-8 -> U+FFFD).
func appendJSONStringHTMLSafe(b []byte, s string) []byte {
	b = append(b, '"')
	start := 0
	for i := 0; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			if c >= 0x20 && c != '"' && c != '\\' && c != '<' && c != '>' && c != '&' {
				i++
				continue
			}
			if start < i {
				b = append(b, s[start:i]...)
			}
			switch c {
			case '"', '\\':
				b = append(b, '\\', c)
			case '\n':
				b = append(b, '\\', 'n')
			case '\r':
				b = append(b, '\\', 'r')
			case '\t':
				b = append(b, '\\', 't')
			default:
				b = append(b, '\\', 'u', '0', '0', hexLowerDigits[c>>4], hexLowerDigits[c&0x0f])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			if start < i {
				b = append(b, s[start:i]...)
			}
			b = append(b, `\ufffd`...)
			i++
			start = i
			continue
		}
		if r == '\u2028' || r == '\u2029' {
			if start < i {
				b = append(b, s[start:i]...)
			}
			b = append(b, `\u202`...)
			b = append(b, hexLowerDigits[r&0x0f])
			i += size
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		b = append(b, s[start:]...)
	}
	return append(b, '"')
}

// --- Strict single-pass RFC-8259 JSON decoder with pure-Go string arena ---

type spStringField uint8

const (
	spFieldReqChannelID spStringField = iota + 1
	spFieldReqUID
	spFieldReplyError
	spFieldReplyGroupStatus
	spFieldReplyChannelID
	spFieldReplyUserPolicyStatus
	spFieldReplyAgentChannelID
	spFieldReplyAgentUID
)

type spStringPatch struct {
	groupIdx int
	itemIdx  int
	field    spStringField
	start    int
	end      int
}

const (
	spDecoderPoolMaxStrBuf  = 64 << 10
	spDecoderPoolMaxPatches = 256
	spDecoderPoolMaxSpans   = 64
	spDecoderMaxDedup       = 16
)

type spDedupSpan struct {
	start int
	end   int
}

type spJSONDecoder struct {
	raw        []byte
	pos        int
	strBuf     []byte
	patches    []spStringPatch
	groupSpans []spSliceSpan
	dedup      [spDecoderMaxDedup]spDedupSpan
	dedupLen   int
	keyScratch [64]byte
}

const maxPooledSPJSONDecoders = 64

var (
	spJSONDecoderMu   sync.Mutex
	spJSONDecoderFree []*spJSONDecoder
)

func borrowSPJSONDecoder(raw []byte) *spJSONDecoder {
	spJSONDecoderMu.Lock()
	var d *spJSONDecoder
	if n := len(spJSONDecoderFree); n > 0 {
		d = spJSONDecoderFree[n-1]
		spJSONDecoderFree[n-1] = nil
		spJSONDecoderFree = spJSONDecoderFree[:n-1]
	}
	spJSONDecoderMu.Unlock()
	if d == nil {
		d = &spJSONDecoder{
			strBuf:     make([]byte, 0, 512),
			patches:    make([]spStringPatch, 0, 32),
			groupSpans: make([]spSliceSpan, 0, 8),
		}
	}
	d.raw = raw
	d.pos = 0
	d.strBuf = d.strBuf[:0]
	d.patches = d.patches[:0]
	d.groupSpans = d.groupSpans[:0]
	d.dedupLen = 0
	return d
}

func releaseSPJSONDecoder(d *spJSONDecoder) {
	d.raw = nil
	d.pos = 0
	if cap(d.strBuf) > spDecoderPoolMaxStrBuf {
		d.strBuf = nil
	} else {
		d.strBuf = d.strBuf[:0]
	}
	if cap(d.patches) > spDecoderPoolMaxPatches {
		d.patches = nil
	} else {
		d.patches = d.patches[:0]
	}
	if cap(d.groupSpans) > spDecoderPoolMaxSpans {
		d.groupSpans = nil
	} else {
		d.groupSpans = d.groupSpans[:0]
	}
	spJSONDecoderMu.Lock()
	if len(spJSONDecoderFree) < maxPooledSPJSONDecoders {
		spJSONDecoderFree = append(spJSONDecoderFree, d)
	}
	spJSONDecoderMu.Unlock()
}

func (d *spJSONDecoder) skipWS() {
	for d.pos < len(d.raw) {
		switch d.raw[d.pos] {
		case ' ', '\t', '\r', '\n':
			d.pos++
		default:
			return
		}
	}
}

func (d *spJSONDecoder) consumeNull() bool {
	if d.pos+4 <= len(d.raw) && d.raw[d.pos] == 'n' && d.raw[d.pos+1] == 'u' && d.raw[d.pos+2] == 'l' && d.raw[d.pos+3] == 'l' {
		d.pos += 4
		return true
	}
	return false
}

func (d *spJSONDecoder) expectByte(c byte) error {
	d.skipWS()
	if d.pos >= len(d.raw) || d.raw[d.pos] != c {
		return metadb.ErrInvalidArgument
	}
	d.pos++
	return nil
}

// readKeySlice reads a JSON object key and returns its decoded bytes.
// For unescaped keys (the fast path), this borrows directly from d.raw with 0 allocs.
func (d *spJSONDecoder) readKeySlice() ([]byte, error) {
	d.skipWS()
	if d.pos >= len(d.raw) || d.raw[d.pos] != '"' {
		return nil, metadb.ErrInvalidArgument
	}
	d.pos++
	start := d.pos
	for d.pos < len(d.raw) {
		c := d.raw[d.pos]
		if c == '"' {
			out := d.raw[start:d.pos]
			d.pos++
			return out, nil
		}
		if c == '\\' {
			buf, err := d.decodeEscapedStringTo(d.keyScratch[:0], start)
			return buf, err
		}
		if c < 0x20 {
			return nil, metadb.ErrInvalidArgument
		}
		d.pos++
	}
	return nil, metadb.ErrInvalidArgument
}

func (d *spJSONDecoder) internArenaBytes(val []byte) (int, int) {
	for i := 0; i < d.dedupLen; i++ {
		sp := d.dedup[i]
		if sp.end-sp.start == len(val) && bytes.Equal(d.strBuf[sp.start:sp.end], val) {
			return sp.start, sp.end
		}
	}
	off := len(d.strBuf)
	d.strBuf = append(d.strBuf, val...)
	end := len(d.strBuf)
	if d.dedupLen < len(d.dedup) {
		d.dedup[d.dedupLen] = spDedupSpan{start: off, end: end}
		d.dedupLen++
	}
	return off, end
}

// readArenaString decodes a JSON string into d.strBuf and records a patch,
// or assigns an interned constant directly when matched.
func (d *spJSONDecoder) readArenaString(groupIdx, itemIdx int, field spStringField, interned *string) error {
	return d.readArenaStringWithIntern(groupIdx, itemIdx, field, interned, false)
}

// readInternedReadString decodes a ChannelID/UID JSON string by consulting the
// bounded sendPermStringInternTable before falling back to d.strBuf/d.patches,
// avoiding per-request string arena allocation on warm repeated identities.
func (d *spJSONDecoder) readInternedReadString(groupIdx, itemIdx int, field spStringField, dst *string) error {
	return d.readArenaStringWithIntern(groupIdx, itemIdx, field, dst, true)
}

func (d *spJSONDecoder) readArenaStringWithIntern(groupIdx, itemIdx int, field spStringField, interned *string, useReadIntern bool) error {
	d.skipWS()
	if d.consumeNull() {
		return nil
	}
	if d.pos >= len(d.raw) || d.raw[d.pos] != '"' {
		return metadb.ErrInvalidArgument
	}
	d.pos++
	start := d.pos
	for d.pos < len(d.raw) {
		c := d.raw[d.pos]
		if c == '"' {
			val := d.raw[start:d.pos]
			d.pos++
			if len(val) == 0 {
				return nil
			}
			if interned != nil {
				if useReadIntern {
					if s, ok := internPermissionReadBytes(val); ok {
						*interned = s
						return nil
					}
				} else if s, ok := internSendPermissionString(val); ok {
					*interned = s
					return nil
				}
			}
			off, end := d.internArenaBytes(val)
			d.patches = append(d.patches, spStringPatch{
				groupIdx: groupIdx,
				itemIdx:  itemIdx,
				field:    field,
				start:    off,
				end:      end,
			})
			return nil
		}
		if c == '\\' {
			off := len(d.strBuf)
			buf, err := d.decodeEscapedStringTo(d.strBuf, start)
			if err != nil {
				return err
			}
			d.strBuf = buf
			if len(d.strBuf) > off {
				val := d.strBuf[off:]
				if interned != nil && useReadIntern {
					if s, ok := internPermissionReadBytes(val); ok {
						d.strBuf = d.strBuf[:off]
						*interned = s
						return nil
					}
				}
				matched := false
				var mStart, mEnd int
				for i := 0; i < d.dedupLen; i++ {
					sp := d.dedup[i]
					if sp.end-sp.start == len(val) && bytes.Equal(d.strBuf[sp.start:sp.end], val) {
						matched = true
						mStart, mEnd = sp.start, sp.end
						break
					}
				}
				if matched {
					d.strBuf = d.strBuf[:off]
				} else {
					mStart, mEnd = off, len(d.strBuf)
					if d.dedupLen < len(d.dedup) {
						d.dedup[d.dedupLen] = spDedupSpan{start: mStart, end: mEnd}
						d.dedupLen++
					}
				}
				d.patches = append(d.patches, spStringPatch{
					groupIdx: groupIdx,
					itemIdx:  itemIdx,
					field:    field,
					start:    mStart,
					end:      mEnd,
				})
			}
			return nil
		}
		if c < 0x20 {
			return metadb.ErrInvalidArgument
		}
		d.pos++
	}
	return metadb.ErrInvalidArgument
}

func internSendPermissionString(b []byte) (string, bool) {
	switch string(b) {
	case "ok":
		return "ok", true
	case "stale_route":
		return "stale_route", true
	case "unavailable":
		return "unavailable", true
	case "busy":
		return "busy", true
	default:
		return "", false
	}
}

func (d *spJSONDecoder) decodeEscapedStringTo(dst []byte, start int) ([]byte, error) {
	if d.pos > start {
		dst = append(dst, d.raw[start:d.pos]...)
	}
	for d.pos < len(d.raw) {
		c := d.raw[d.pos]
		if c == '"' {
			d.pos++
			return dst, nil
		}
		if c < 0x20 {
			return nil, metadb.ErrInvalidArgument
		}
		if c != '\\' {
			segStart := d.pos
			d.pos++
			for d.pos < len(d.raw) && d.raw[d.pos] != '"' && d.raw[d.pos] != '\\' && d.raw[d.pos] >= 0x20 {
				d.pos++
			}
			dst = append(dst, d.raw[segStart:d.pos]...)
			continue
		}
		d.pos++
		if d.pos >= len(d.raw) {
			return nil, metadb.ErrInvalidArgument
		}
		esc := d.raw[d.pos]
		d.pos++
		switch esc {
		case '"', '\\', '/':
			dst = append(dst, esc)
		case 'b':
			dst = append(dst, '\b')
		case 'f':
			dst = append(dst, '\f')
		case 'n':
			dst = append(dst, '\n')
		case 'r':
			dst = append(dst, '\r')
		case 't':
			dst = append(dst, '\t')
		case 'u':
			r1, err := d.readHex4()
			if err != nil {
				return nil, err
			}
			if utf16.IsSurrogate(r1) {
				if d.pos+6 <= len(d.raw) && d.raw[d.pos] == '\\' && d.raw[d.pos+1] == 'u' {
					d.pos += 2
					r2, err := d.readHex4()
					if err != nil {
						return nil, err
					}
					dec := utf16.DecodeRune(r1, r2)
					if dec != utf8.RuneError {
						dst = utf8.AppendRune(dst, dec)
						continue
					}
					dst = utf8.AppendRune(dst, utf8.RuneError)
					dst = utf8.AppendRune(dst, utf8.RuneError)
					continue
				}
				dst = utf8.AppendRune(dst, utf8.RuneError)
				continue
			}
			dst = utf8.AppendRune(dst, r1)
		default:
			return nil, metadb.ErrInvalidArgument
		}
	}
	return nil, metadb.ErrInvalidArgument
}

func (d *spJSONDecoder) readHex4() (rune, error) {
	if d.pos+4 > len(d.raw) {
		return 0, metadb.ErrInvalidArgument
	}
	var v rune
	for i := 0; i < 4; i++ {
		c := d.raw[d.pos+i]
		var nib rune
		switch {
		case c >= '0' && c <= '9':
			nib = rune(c - '0')
		case c >= 'a' && c <= 'f':
			nib = rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			nib = rune(c-'A') + 10
		default:
			return 0, metadb.ErrInvalidArgument
		}
		v = (v << 4) | nib
	}
	d.pos += 4
	return v, nil
}

func (d *spJSONDecoder) readBool(dst *bool) error {
	d.skipWS()
	if d.consumeNull() {
		return nil
	}
	if d.pos+4 <= len(d.raw) && d.raw[d.pos] == 't' && d.raw[d.pos+1] == 'r' && d.raw[d.pos+2] == 'u' && d.raw[d.pos+3] == 'e' {
		d.pos += 4
		*dst = true
		return nil
	}
	if d.pos+5 <= len(d.raw) && d.raw[d.pos] == 'f' && d.raw[d.pos+1] == 'a' && d.raw[d.pos+2] == 'l' && d.raw[d.pos+3] == 's' && d.raw[d.pos+4] == 'e' {
		d.pos += 5
		*dst = false
		return nil
	}
	return metadb.ErrInvalidArgument
}

func (d *spJSONDecoder) readUint64(dst *uint64) error {
	d.skipWS()
	if d.consumeNull() {
		return nil
	}
	if d.pos >= len(d.raw) {
		return metadb.ErrInvalidArgument
	}
	c := d.raw[d.pos]
	if c < '0' || c > '9' {
		return metadb.ErrInvalidArgument
	}
	if c == '0' {
		d.pos++
		if d.pos < len(d.raw) && (d.raw[d.pos] >= '0' && d.raw[d.pos] <= '9' || d.raw[d.pos] == '.' || d.raw[d.pos] == 'e' || d.raw[d.pos] == 'E') {
			return metadb.ErrInvalidArgument
		}
		*dst = 0
		return nil
	}
	var v uint64
	for d.pos < len(d.raw) {
		c = d.raw[d.pos]
		if c < '0' || c > '9' {
			if c == '.' || c == 'e' || c == 'E' {
				return metadb.ErrInvalidArgument
			}
			break
		}
		digit := uint64(c - '0')
		if v > (math.MaxUint64-digit)/10 {
			return metadb.ErrInvalidArgument
		}
		v = v*10 + digit
		d.pos++
	}
	*dst = v
	return nil
}

func (d *spJSONDecoder) readInt64(dst *int64) error {
	d.skipWS()
	if d.consumeNull() {
		return nil
	}
	if d.pos >= len(d.raw) {
		return metadb.ErrInvalidArgument
	}
	neg := false
	if d.raw[d.pos] == '-' {
		neg = true
		d.pos++
		if d.pos >= len(d.raw) {
			return metadb.ErrInvalidArgument
		}
	}
	c := d.raw[d.pos]
	if c < '0' || c > '9' {
		return metadb.ErrInvalidArgument
	}
	if c == '0' {
		d.pos++
		if d.pos < len(d.raw) && (d.raw[d.pos] >= '0' && d.raw[d.pos] <= '9' || d.raw[d.pos] == '.' || d.raw[d.pos] == 'e' || d.raw[d.pos] == 'E') {
			return metadb.ErrInvalidArgument
		}
		*dst = 0
		return nil
	}
	limit := uint64(math.MaxInt64)
	if neg {
		limit = uint64(math.MaxInt64) + 1
	}
	var v uint64
	for d.pos < len(d.raw) {
		c = d.raw[d.pos]
		if c < '0' || c > '9' {
			if c == '.' || c == 'e' || c == 'E' {
				return metadb.ErrInvalidArgument
			}
			break
		}
		digit := uint64(c - '0')
		if v > (limit-digit)/10 {
			return metadb.ErrInvalidArgument
		}
		v = v*10 + digit
		d.pos++
	}
	if neg {
		if v == uint64(math.MaxInt64)+1 {
			*dst = math.MinInt64
		} else {
			*dst = -int64(v)
		}
	} else {
		*dst = int64(v)
	}
	return nil
}

func (d *spJSONDecoder) readInt(dst *int) error {
	var v int64
	if err := d.readInt64(&v); err != nil {
		return err
	}
	if v < math.MinInt || v > math.MaxInt {
		return metadb.ErrInvalidArgument
	}
	*dst = int(v)
	return nil
}

func (d *spJSONDecoder) readUint16(dst *uint16) error {
	var v uint64
	if err := d.readUint64(&v); err != nil {
		return err
	}
	if v > math.MaxUint16 {
		return metadb.ErrInvalidArgument
	}
	*dst = uint16(v)
	return nil
}

func (d *spJSONDecoder) readUint8(dst *uint8) error {
	var v uint64
	if err := d.readUint64(&v); err != nil {
		return err
	}
	if v > math.MaxUint8 {
		return metadb.ErrInvalidArgument
	}
	*dst = uint8(v)
	return nil
}

func (d *spJSONDecoder) readObjectStart() (empty bool, err error) {
	d.skipWS()
	if d.consumeNull() {
		return true, nil
	}
	if err := d.expectByte('{'); err != nil {
		return false, err
	}
	d.skipWS()
	if d.pos < len(d.raw) && d.raw[d.pos] == '}' {
		d.pos++
		return true, nil
	}
	return false, nil
}

func (d *spJSONDecoder) readObjectNext() (more bool, err error) {
	d.skipWS()
	if d.pos >= len(d.raw) {
		return false, metadb.ErrInvalidArgument
	}
	if d.raw[d.pos] == ',' {
		d.pos++
		return true, nil
	}
	if d.raw[d.pos] == '}' {
		d.pos++
		return false, nil
	}
	return false, metadb.ErrInvalidArgument
}

func (d *spJSONDecoder) readFence(f *SendPermissionFence) error {
	empty, err := d.readObjectStart()
	if err != nil || empty {
		return err
	}
	for {
		key, err := d.readKeySlice()
		if err != nil {
			return err
		}
		if err := d.expectByte(':'); err != nil {
			return err
		}
		switch string(key) {
		case "SlotID":
			err = d.readUint64(&f.SlotID)
		case "LeaderNodeID":
			err = d.readUint64(&f.LeaderNodeID)
		case "LeaderTerm":
			err = d.readUint64(&f.LeaderTerm)
		case "ConfigEpoch":
			err = d.readUint64(&f.ConfigEpoch)
		case "RouteRevision":
			err = d.readUint64(&f.RouteRevision)
		default:
			switch {
			case strings.EqualFold(string(key), "SlotID"):
				err = d.readUint64(&f.SlotID)
			case strings.EqualFold(string(key), "LeaderNodeID"):
				err = d.readUint64(&f.LeaderNodeID)
			case strings.EqualFold(string(key), "LeaderTerm"):
				err = d.readUint64(&f.LeaderTerm)
			case strings.EqualFold(string(key), "ConfigEpoch"):
				err = d.readUint64(&f.ConfigEpoch)
			case strings.EqualFold(string(key), "RouteRevision"):
				err = d.readUint64(&f.RouteRevision)
			default:
				return metadb.ErrInvalidArgument
			}
		}
		if err != nil {
			return err
		}
		more, err := d.readObjectNext()
		if err != nil || !more {
			return err
		}
	}
}

type spSliceSpan struct {
	start int
	end   int
	isNil bool
}

type sendPermReqDecodeScratch struct {
	groups []sendPermissionGroup
	reads  []sendPermissionRead
}

type sendPermReplyDecodeScratch struct {
	groups []sendPermissionGroupReply
	values []sendPermissionValue
}

var (
	sendPermReqDecodeScratchPool = sync.Pool{
		New: func() any {
			return &sendPermReqDecodeScratch{
				groups: make([]sendPermissionGroup, 0, 4),
				reads:  make([]sendPermissionRead, 0, 16),
			}
		},
	}
	sendPermReplyDecodeScratchPool = sync.Pool{
		New: func() any {
			return &sendPermReplyDecodeScratch{
				groups: make([]sendPermissionGroupReply, 0, 4),
				values: make([]sendPermissionValue, 0, 16),
			}
		},
	}
)

var (
	sendPermReqDecodeScratchFreelist struct {
		mu    sync.Mutex
		items [sendPermScratchFreelistSlots]*sendPermReqDecodeScratch
		count int
	}
	sendPermReplyDecodeScratchFreelist struct {
		mu    sync.Mutex
		items [sendPermScratchFreelistSlots]*sendPermReplyDecodeScratch
		count int
	}
)

func borrowSendPermReqDecodeScratch() *sendPermReqDecodeScratch {
	sendPermReqDecodeScratchFreelist.mu.Lock()
	if sendPermReqDecodeScratchFreelist.count > 0 {
		sendPermReqDecodeScratchFreelist.count--
		sc := sendPermReqDecodeScratchFreelist.items[sendPermReqDecodeScratchFreelist.count]
		sendPermReqDecodeScratchFreelist.items[sendPermReqDecodeScratchFreelist.count] = nil
		sendPermReqDecodeScratchFreelist.mu.Unlock()
		return sc
	}
	sendPermReqDecodeScratchFreelist.mu.Unlock()
	return sendPermReqDecodeScratchPool.Get().(*sendPermReqDecodeScratch)
}

func releaseSendPermReqDecodeScratch(sc *sendPermReqDecodeScratch) {
	if sc == nil {
		return
	}
	clear(sc.groups[:cap(sc.groups)])
	if cap(sc.groups) > sendPermScratchMaxCap {
		sc.groups = nil
	} else {
		sc.groups = sc.groups[:0]
	}
	clear(sc.reads[:cap(sc.reads)])
	if cap(sc.reads) > sendPermScratchMaxCap {
		sc.reads = nil
	} else {
		sc.reads = sc.reads[:0]
	}
	sendPermReqDecodeScratchFreelist.mu.Lock()
	if sendPermReqDecodeScratchFreelist.count < sendPermScratchFreelistSlots {
		sendPermReqDecodeScratchFreelist.items[sendPermReqDecodeScratchFreelist.count] = sc
		sendPermReqDecodeScratchFreelist.count++
		sendPermReqDecodeScratchFreelist.mu.Unlock()
		return
	}
	sendPermReqDecodeScratchFreelist.mu.Unlock()
	sendPermReqDecodeScratchPool.Put(sc)
}

func borrowSendPermReplyDecodeScratch() *sendPermReplyDecodeScratch {
	sendPermReplyDecodeScratchFreelist.mu.Lock()
	if sendPermReplyDecodeScratchFreelist.count > 0 {
		sendPermReplyDecodeScratchFreelist.count--
		sc := sendPermReplyDecodeScratchFreelist.items[sendPermReplyDecodeScratchFreelist.count]
		sendPermReplyDecodeScratchFreelist.items[sendPermReplyDecodeScratchFreelist.count] = nil
		sendPermReplyDecodeScratchFreelist.mu.Unlock()
		return sc
	}
	sendPermReplyDecodeScratchFreelist.mu.Unlock()
	return sendPermReplyDecodeScratchPool.Get().(*sendPermReplyDecodeScratch)
}

func releaseSendPermReplyDecodeScratch(sc *sendPermReplyDecodeScratch) {
	if sc == nil {
		return
	}
	clear(sc.groups[:cap(sc.groups)])
	if cap(sc.groups) > sendPermScratchMaxCap {
		sc.groups = nil
	} else {
		sc.groups = sc.groups[:0]
	}
	clear(sc.values[:cap(sc.values)])
	if cap(sc.values) > sendPermScratchMaxCap {
		sc.values = nil
	} else {
		sc.values = sc.values[:0]
	}
	sendPermReplyDecodeScratchFreelist.mu.Lock()
	if sendPermReplyDecodeScratchFreelist.count < sendPermScratchFreelistSlots {
		sendPermReplyDecodeScratchFreelist.items[sendPermReplyDecodeScratchFreelist.count] = sc
		sendPermReplyDecodeScratchFreelist.count++
		sendPermReplyDecodeScratchFreelist.mu.Unlock()
		return
	}
	sendPermReplyDecodeScratchFreelist.mu.Unlock()
	sendPermReplyDecodeScratchPool.Put(sc)
}

func decodeSendPermissionRequestJSON(raw []byte, out *sendPermissionRequest) error {
	_, _, err := decodeSendPermissionRequestJSONInto(raw, out, nil, nil)
	return err
}

func decodeSendPermissionRequestJSONInto(raw []byte, out *sendPermissionRequest, groupsDst []sendPermissionGroup, readsDst []sendPermissionRead) ([]sendPermissionGroup, []sendPermissionRead, error) {
	if len(raw) > sendPermissionMaxBytes {
		*out = sendPermissionRequest{}
		return groupsDst, readsDst, metadb.ErrInvalidArgument
	}
	d := borrowSPJSONDecoder(raw)
	defer releaseSPJSONDecoder(d)
	return decodeSendPermissionRequestJSONIntoWithDecoder(d, raw, out, groupsDst, readsDst)
}

func decodeSendPermissionRequestJSONIntoWithDecoder(d *spJSONDecoder, raw []byte, out *sendPermissionRequest, groupsDst []sendPermissionGroup, readsDst []sendPermissionRead) ([]sendPermissionGroup, []sendPermissionRead, error) {
	*out = sendPermissionRequest{}
	if len(raw) > sendPermissionMaxBytes {
		return groupsDst, readsDst, metadb.ErrInvalidArgument
	}
	allReads := readsDst[:0]
	if groupsDst != nil {
		out.Groups = groupsDst[:0]
	}
	groupsStart := false
	empty, err := d.readObjectStart()
	if err != nil {
		return groupsDst, allReads, err
	}
	if !empty {
		for {
			key, err := d.readKeySlice()
			if err != nil {
				return groupsDst, allReads, err
			}
			if err := d.expectByte(':'); err != nil {
				return groupsDst, allReads, err
			}
			switch string(key) {
			case "format":
				err = d.readInt(&out.Format)
			case "groups":
				err = d.readRequestGroups(&out.Groups, &allReads, &d.groupSpans, &groupsStart)
			default:
				if strings.EqualFold(string(key), "format") {
					err = d.readInt(&out.Format)
				} else if strings.EqualFold(string(key), "groups") {
					err = d.readRequestGroups(&out.Groups, &allReads, &d.groupSpans, &groupsStart)
				} else {
					return groupsDst, allReads, metadb.ErrInvalidArgument
				}
			}
			if err != nil {
				return groupsDst, allReads, err
			}
			more, err := d.readObjectNext()
			if err != nil {
				return groupsDst, allReads, err
			}
			if !more {
				break
			}
		}
	}
	d.skipWS()
	if d.pos != len(raw) {
		return groupsDst, allReads, metadb.ErrInvalidArgument
	}
	if !groupsStart && out.Groups != nil && len(out.Groups) == 0 {
		out.Groups = nil
	}
	if cap(out.Groups) > cap(groupsDst) {
		groupsDst = out.Groups
	}
	// Apply single-arena string patches after all slice growth is complete.
	if len(d.patches) > 0 {
		arena := string(d.strBuf)
		for _, p := range d.patches {
			s := arena[p.start:p.end]
			switch p.field {
			case spFieldReqChannelID:
				allReads[p.itemIdx].Read.ChannelID = s
			case spFieldReqUID:
				allReads[p.itemIdx].Read.UID = s
			}
		}
	}
	if groupsStart {
		for i, sp := range d.groupSpans {
			if sp.isNil {
				out.Groups[i].Reads = nil
			} else if sp.start == sp.end {
				out.Groups[i].Reads = []sendPermissionRead{}
			} else {
				out.Groups[i].Reads = allReads[sp.start:sp.end:sp.end]
			}
		}
	}
	return groupsDst, allReads, nil
}

func (d *spJSONDecoder) readRequestGroups(groups *[]sendPermissionGroup, allReads *[]sendPermissionRead, spans *[]spSliceSpan, hasGroups *bool) error {
	d.skipWS()
	if d.consumeNull() {
		*groups = nil
		*hasGroups = false
		return nil
	}
	if err := d.expectByte('['); err != nil {
		return err
	}
	*hasGroups = true
	d.skipWS()
	if d.pos < len(d.raw) && d.raw[d.pos] == ']' {
		d.pos++
		*groups = []sendPermissionGroup{}
		return nil
	}
	if cap(*groups) == 0 {
		*groups = make([]sendPermissionGroup, 0, 4)
	} else {
		*groups = (*groups)[:0]
	}
	if cap(*allReads) == 0 {
		est := len(d.raw) / 96
		if est < 4 {
			est = 4
		}
		if est > permissionBatchMaxReads {
			est = permissionBatchMaxReads
		}
		*allReads = make([]sendPermissionRead, 0, est)
	} else {
		*allReads = (*allReads)[:0]
	}
	for {
		groupIdx := len(*groups)
		*groups = append(*groups, sendPermissionGroup{})
		sp := spSliceSpan{isNil: true}
		empty, err := d.readObjectStart()
		if err != nil {
			return err
		}
		if !empty {
			for {
				key, err := d.readKeySlice()
				if err != nil {
					return err
				}
				if err := d.expectByte(':'); err != nil {
					return err
				}
				switch string(key) {
				case "Fence":
					err = d.readFence(&(*groups)[groupIdx].Fence)
				case "Reads":
					err = d.readRequestReads(groupIdx, allReads, &sp)
				default:
					if strings.EqualFold(string(key), "Fence") {
						err = d.readFence(&(*groups)[groupIdx].Fence)
					} else if strings.EqualFold(string(key), "Reads") {
						err = d.readRequestReads(groupIdx, allReads, &sp)
					} else {
						return metadb.ErrInvalidArgument
					}
				}
				if err != nil {
					return err
				}
				more, err := d.readObjectNext()
				if err != nil {
					return err
				}
				if !more {
					break
				}
			}
		}
		*spans = append(*spans, sp)
		d.skipWS()
		if d.pos >= len(d.raw) {
			return metadb.ErrInvalidArgument
		}
		if d.raw[d.pos] == ',' {
			d.pos++
			continue
		}
		if d.raw[d.pos] == ']' {
			d.pos++
			return nil
		}
		return metadb.ErrInvalidArgument
	}
}

func (d *spJSONDecoder) readRequestReads(groupIdx int, allReads *[]sendPermissionRead, sp *spSliceSpan) error {
	d.skipWS()
	if d.consumeNull() {
		sp.isNil = true
		return nil
	}
	if err := d.expectByte('['); err != nil {
		return err
	}
	sp.isNil = false
	sp.start = len(*allReads)
	d.skipWS()
	if d.pos < len(d.raw) && d.raw[d.pos] == ']' {
		d.pos++
		sp.end = sp.start
		return nil
	}
	for {
		itemIdx := len(*allReads)
		*allReads = append(*allReads, sendPermissionRead{})
		empty, err := d.readObjectStart()
		if err != nil {
			return err
		}
		if !empty {
			r := &(*allReads)[itemIdx]
			for {
				key, err := d.readKeySlice()
				if err != nil {
					return err
				}
				if err := d.expectByte(':'); err != nil {
					return err
				}
				switch string(key) {
				case "Index":
					err = d.readInt(&r.Index)
				case "HashSlot":
					err = d.readUint16(&r.HashSlot)
				case "Read":
					err = d.readMetadataRead(groupIdx, itemIdx, &r.Read)
				default:
					if strings.EqualFold(string(key), "Index") {
						err = d.readInt(&r.Index)
					} else if strings.EqualFold(string(key), "HashSlot") {
						err = d.readUint16(&r.HashSlot)
					} else if strings.EqualFold(string(key), "Read") {
						err = d.readMetadataRead(groupIdx, itemIdx, &r.Read)
					} else {
						return metadb.ErrInvalidArgument
					}
				}
				if err != nil {
					return err
				}
				more, err := d.readObjectNext()
				if err != nil {
					return err
				}
				if !more {
					break
				}
			}
		}
		d.skipWS()
		if d.pos >= len(d.raw) {
			return metadb.ErrInvalidArgument
		}
		if d.raw[d.pos] == ',' {
			d.pos++
			continue
		}
		if d.raw[d.pos] == ']' {
			d.pos++
			sp.end = len(*allReads)
			return nil
		}
		return metadb.ErrInvalidArgument
	}
}

func (d *spJSONDecoder) readMetadataRead(groupIdx, itemIdx int, m *PermissionMetadataRead) error {
	empty, err := d.readObjectStart()
	if err != nil || empty {
		return err
	}
	for {
		key, err := d.readKeySlice()
		if err != nil {
			return err
		}
		if err := d.expectByte(':'); err != nil {
			return err
		}
		switch string(key) {
		case "Kind":
			var v uint8
			err = d.readUint8(&v)
			if err == nil {
				m.Kind = PermissionMetadataReadKind(v)
			}
		case "ChannelID":
			err = d.readInternedReadString(groupIdx, itemIdx, spFieldReqChannelID, &m.ChannelID)
		case "ChannelType":
			err = d.readInt64(&m.ChannelType)
		case "UID":
			err = d.readInternedReadString(groupIdx, itemIdx, spFieldReqUID, &m.UID)
		default:
			switch {
			case strings.EqualFold(string(key), "Kind"):
				var v uint8
				err = d.readUint8(&v)
				if err == nil {
					m.Kind = PermissionMetadataReadKind(v)
				}
			case strings.EqualFold(string(key), "ChannelID"):
				err = d.readInternedReadString(groupIdx, itemIdx, spFieldReqChannelID, &m.ChannelID)
			case strings.EqualFold(string(key), "ChannelType"):
				err = d.readInt64(&m.ChannelType)
			case strings.EqualFold(string(key), "UID"):
				err = d.readInternedReadString(groupIdx, itemIdx, spFieldReqUID, &m.UID)
			default:
				return metadb.ErrInvalidArgument
			}
		}
		if err != nil {
			return err
		}
		more, err := d.readObjectNext()
		if err != nil || !more {
			return err
		}
	}
}

func decodeSendPermissionReplyJSON(raw []byte, out *sendPermissionReply) error {
	_, _, err := decodeSendPermissionReplyJSONInto(raw, out, nil, nil)
	return err
}

func decodeSendPermissionReplyJSONInto(raw []byte, out *sendPermissionReply, groupsDst []sendPermissionGroupReply, valuesDst []sendPermissionValue) ([]sendPermissionGroupReply, []sendPermissionValue, error) {
	*out = sendPermissionReply{}
	if len(raw) > sendPermissionMaxBytes {
		return groupsDst, valuesDst, metadb.ErrInvalidArgument
	}
	d := borrowSPJSONDecoder(raw)
	defer releaseSPJSONDecoder(d)
	allResults := valuesDst[:0]
	if groupsDst != nil {
		out.Groups = groupsDst[:0]
	}
	groupsStart := false
	empty, err := d.readObjectStart()
	if err != nil {
		return groupsDst, allResults, err
	}
	if !empty {
		for {
			key, err := d.readKeySlice()
			if err != nil {
				return groupsDst, allResults, err
			}
			if err := d.expectByte(':'); err != nil {
				return groupsDst, allResults, err
			}
			switch string(key) {
			case "error":
				err = d.readArenaString(-1, -1, spFieldReplyError, &out.Error)
			case "format":
				err = d.readInt(&out.Format)
			case "groups":
				err = d.readReplyGroups(&out.Groups, &allResults, &d.groupSpans, &groupsStart)
			default:
				if strings.EqualFold(string(key), "error") {
					err = d.readArenaString(-1, -1, spFieldReplyError, &out.Error)
				} else if strings.EqualFold(string(key), "format") {
					err = d.readInt(&out.Format)
				} else if strings.EqualFold(string(key), "groups") {
					err = d.readReplyGroups(&out.Groups, &allResults, &d.groupSpans, &groupsStart)
				} else {
					return groupsDst, allResults, metadb.ErrInvalidArgument
				}
			}
			if err != nil {
				return groupsDst, allResults, err
			}
			more, err := d.readObjectNext()
			if err != nil {
				return groupsDst, allResults, err
			}
			if !more {
				break
			}
		}
	}
	d.skipWS()
	if d.pos != len(raw) {
		return groupsDst, allResults, metadb.ErrInvalidArgument
	}
	if !groupsStart && out.Groups != nil && len(out.Groups) == 0 {
		out.Groups = nil
	}
	if cap(out.Groups) > cap(groupsDst) {
		groupsDst = out.Groups
	}
	if len(d.patches) > 0 {
		arena := string(d.strBuf)
		for _, p := range d.patches {
			s := arena[p.start:p.end]
			switch p.field {
			case spFieldReplyError:
				out.Error = s
			case spFieldReplyGroupStatus:
				out.Groups[p.groupIdx].Status = s
			case spFieldReplyChannelID:
				allResults[p.itemIdx].Fact.Channel.ChannelID = s
			case spFieldReplyUserPolicyStatus:
				allResults[p.itemIdx].Fact.UserPolicy.Status = s
			case spFieldReplyAgentChannelID:
				allResults[p.itemIdx].Fact.AgentMember.ChannelID = s
			case spFieldReplyAgentUID:
				allResults[p.itemIdx].Fact.AgentMember.UID = s
			}
		}
	}
	if groupsStart {
		for i, sp := range d.groupSpans {
			if sp.isNil {
				out.Groups[i].Results = nil
			} else if sp.start == sp.end {
				out.Groups[i].Results = []sendPermissionValue{}
			} else {
				out.Groups[i].Results = allResults[sp.start:sp.end:sp.end]
			}
		}
	}
	return groupsDst, allResults, nil
}

func (d *spJSONDecoder) readReplyGroups(groups *[]sendPermissionGroupReply, allResults *[]sendPermissionValue, spans *[]spSliceSpan, hasGroups *bool) error {
	d.skipWS()
	if d.consumeNull() {
		*groups = nil
		*hasGroups = false
		return nil
	}
	if err := d.expectByte('['); err != nil {
		return err
	}
	*hasGroups = true
	d.skipWS()
	if d.pos < len(d.raw) && d.raw[d.pos] == ']' {
		d.pos++
		*groups = []sendPermissionGroupReply{}
		return nil
	}
	if cap(*groups) == 0 {
		*groups = make([]sendPermissionGroupReply, 0, 4)
	} else {
		*groups = (*groups)[:0]
	}
	if cap(*allResults) == 0 {
		est := len(d.raw) / 64
		if est < 4 {
			est = 4
		}
		if est > permissionBatchMaxReads {
			est = permissionBatchMaxReads
		}
		*allResults = make([]sendPermissionValue, 0, est)
	} else {
		*allResults = (*allResults)[:0]
	}
	for {
		groupIdx := len(*groups)
		*groups = append(*groups, sendPermissionGroupReply{})
		sp := spSliceSpan{isNil: true}
		empty, err := d.readObjectStart()
		if err != nil {
			return err
		}
		if !empty {
			g := &(*groups)[groupIdx]
			for {
				key, err := d.readKeySlice()
				if err != nil {
					return err
				}
				if err := d.expectByte(':'); err != nil {
					return err
				}
				switch string(key) {
				case "Fence":
					err = d.readFence(&g.Fence)
				case "Status":
					err = d.readArenaString(groupIdx, -1, spFieldReplyGroupStatus, &g.Status)
				case "Results":
					err = d.readReplyResults(groupIdx, allResults, &sp)
				default:
					if strings.EqualFold(string(key), "Fence") {
						err = d.readFence(&g.Fence)
					} else if strings.EqualFold(string(key), "Status") {
						err = d.readArenaString(groupIdx, -1, spFieldReplyGroupStatus, &g.Status)
					} else if strings.EqualFold(string(key), "Results") {
						err = d.readReplyResults(groupIdx, allResults, &sp)
					} else {
						return metadb.ErrInvalidArgument
					}
				}
				if err != nil {
					return err
				}
				more, err := d.readObjectNext()
				if err != nil {
					return err
				}
				if !more {
					break
				}
			}
		}
		*spans = append(*spans, sp)
		d.skipWS()
		if d.pos >= len(d.raw) {
			return metadb.ErrInvalidArgument
		}
		if d.raw[d.pos] == ',' {
			d.pos++
			continue
		}
		if d.raw[d.pos] == ']' {
			d.pos++
			return nil
		}
		return metadb.ErrInvalidArgument
	}
}

func (d *spJSONDecoder) readReplyResults(groupIdx int, allResults *[]sendPermissionValue, sp *spSliceSpan) error {
	d.skipWS()
	if d.consumeNull() {
		sp.isNil = true
		return nil
	}
	if err := d.expectByte('['); err != nil {
		return err
	}
	sp.isNil = false
	sp.start = len(*allResults)
	d.skipWS()
	if d.pos < len(d.raw) && d.raw[d.pos] == ']' {
		d.pos++
		sp.end = sp.start
		return nil
	}
	for {
		itemIdx := len(*allResults)
		if itemIdx == cap(*allResults) && itemIdx+1 <= sendPermScratchMaxCap {
			nextCap := sendPermPow2Cap(itemIdx+1, 16, sendPermScratchMaxCap)
			grown := make([]sendPermissionValue, itemIdx, nextCap)
			copy(grown, *allResults)
			*allResults = grown
		}
		*allResults = append(*allResults, sendPermissionValue{})
		empty, err := d.readObjectStart()
		if err != nil {
			return err
		}
		if !empty {
			v := &(*allResults)[itemIdx]
			for {
				key, err := d.readKeySlice()
				if err != nil {
					return err
				}
				if err := d.expectByte(':'); err != nil {
					return err
				}
				switch string(key) {
				case "Kind":
					var k uint8
					err = d.readUint8(&k)
					if err == nil {
						v.Kind = PermissionMetadataReadKind(k)
					}
				case "Index":
					err = d.readInt(&v.Index)
				case "Fact":
					err = d.readPermissionFact(groupIdx, itemIdx, &v.Fact)
				default:
					if strings.EqualFold(string(key), "Kind") {
						var k uint8
						err = d.readUint8(&k)
						if err == nil {
							v.Kind = PermissionMetadataReadKind(k)
						}
					} else if strings.EqualFold(string(key), "Index") {
						err = d.readInt(&v.Index)
					} else if strings.EqualFold(string(key), "Fact") {
						err = d.readPermissionFact(groupIdx, itemIdx, &v.Fact)
					} else {
						return metadb.ErrInvalidArgument
					}
				}
				if err != nil {
					return err
				}
				more, err := d.readObjectNext()
				if err != nil {
					return err
				}
				if !more {
					break
				}
			}
		}
		d.skipWS()
		if d.pos >= len(d.raw) {
			return metadb.ErrInvalidArgument
		}
		if d.raw[d.pos] == ',' {
			d.pos++
			continue
		}
		if d.raw[d.pos] == ']' {
			d.pos++
			sp.end = len(*allResults)
			return nil
		}
		return metadb.ErrInvalidArgument
	}
}

func (d *spJSONDecoder) readPermissionFact(groupIdx, itemIdx int, f *metadb.PermissionFact) error {
	empty, err := d.readObjectStart()
	if err != nil || empty {
		return err
	}
	for {
		key, err := d.readKeySlice()
		if err != nil {
			return err
		}
		if err := d.expectByte(':'); err != nil {
			return err
		}
		switch string(key) {
		case "PersonDirectoryFence":
			err = d.readPersonDirectoryFence(&f.PersonDirectoryFence)
		case "Channel":
			err = d.readMetaChannel(groupIdx, itemIdx, &f.Channel)
		case "UserPolicy":
			err = d.readSendBanResult(groupIdx, itemIdx, &f.UserPolicy)
		case "AgentMember":
			err = d.readAgentGroupMember(groupIdx, itemIdx, &f.AgentMember)
		case "Found":
			err = d.readBool(&f.Found)
		case "Value":
			err = d.readBool(&f.Value)
		default:
			switch {
			case strings.EqualFold(string(key), "PersonDirectoryFence"):
				err = d.readPersonDirectoryFence(&f.PersonDirectoryFence)
			case strings.EqualFold(string(key), "Channel"):
				err = d.readMetaChannel(groupIdx, itemIdx, &f.Channel)
			case strings.EqualFold(string(key), "UserPolicy"):
				err = d.readSendBanResult(groupIdx, itemIdx, &f.UserPolicy)
			case strings.EqualFold(string(key), "AgentMember"):
				err = d.readAgentGroupMember(groupIdx, itemIdx, &f.AgentMember)
			case strings.EqualFold(string(key), "Found"):
				err = d.readBool(&f.Found)
			case strings.EqualFold(string(key), "Value"):
				err = d.readBool(&f.Value)
			default:
				return metadb.ErrInvalidArgument
			}
		}
		if err != nil {
			return err
		}
		more, err := d.readObjectNext()
		if err != nil || !more {
			return err
		}
	}
}

func (d *spJSONDecoder) readPersonDirectoryFence(pf *metadb.PersonDirectoryAppendFence) error {
	empty, err := d.readObjectStart()
	if err != nil || empty {
		return err
	}
	for {
		key, err := d.readKeySlice()
		if err != nil {
			return err
		}
		if err := d.expectByte(':'); err != nil {
			return err
		}
		switch string(key) {
		case "ChannelEpoch":
			err = d.readUint64(&pf.ChannelEpoch)
		case "LeaderEpoch":
			err = d.readUint64(&pf.LeaderEpoch)
		case "RouteGeneration":
			err = d.readUint64(&pf.RouteGeneration)
		case "DirectoryGeneration":
			err = d.readUint64(&pf.DirectoryGeneration)
		default:
			switch {
			case strings.EqualFold(string(key), "ChannelEpoch"):
				err = d.readUint64(&pf.ChannelEpoch)
			case strings.EqualFold(string(key), "LeaderEpoch"):
				err = d.readUint64(&pf.LeaderEpoch)
			case strings.EqualFold(string(key), "RouteGeneration"):
				err = d.readUint64(&pf.RouteGeneration)
			case strings.EqualFold(string(key), "DirectoryGeneration"):
				err = d.readUint64(&pf.DirectoryGeneration)
			default:
				return metadb.ErrInvalidArgument
			}
		}
		if err != nil {
			return err
		}
		more, err := d.readObjectNext()
		if err != nil || !more {
			return err
		}
	}
}

func (d *spJSONDecoder) readMetaChannel(groupIdx, itemIdx int, ch *metadb.Channel) error {
	empty, err := d.readObjectStart()
	if err != nil || empty {
		return err
	}
	for {
		key, err := d.readKeySlice()
		if err != nil {
			return err
		}
		if err := d.expectByte(':'); err != nil {
			return err
		}
		switch string(key) {
		case "ChannelID":
			err = d.readInternedReadString(groupIdx, itemIdx, spFieldReplyChannelID, &ch.ChannelID)
		case "ChannelType":
			err = d.readInt64(&ch.ChannelType)
		case "Ban":
			err = d.readInt64(&ch.Ban)
		case "Disband":
			err = d.readInt64(&ch.Disband)
		case "SendBan":
			err = d.readInt64(&ch.SendBan)
		case "SendBanVersion":
			err = d.readUint64(&ch.SendBanVersion)
		case "AllowStranger":
			err = d.readInt64(&ch.AllowStranger)
		case "Large":
			err = d.readInt64(&ch.Large)
		case "SubscriberMutationVersion":
			err = d.readUint64(&ch.SubscriberMutationVersion)
		case "SubscriberCount":
			err = d.readUint64(&ch.SubscriberCount)
		case "DirectoryProjectionState":
			var v uint8
			err = d.readUint8(&v)
			if err == nil {
				ch.DirectoryProjectionState = metadb.DirectoryProjectionState(v)
			}
		case "DirectoryProjectionGeneration":
			err = d.readUint64(&ch.DirectoryProjectionGeneration)
		default:
			switch {
			case strings.EqualFold(string(key), "ChannelID"):
				err = d.readInternedReadString(groupIdx, itemIdx, spFieldReplyChannelID, &ch.ChannelID)
			case strings.EqualFold(string(key), "ChannelType"):
				err = d.readInt64(&ch.ChannelType)
			case strings.EqualFold(string(key), "Ban"):
				err = d.readInt64(&ch.Ban)
			case strings.EqualFold(string(key), "Disband"):
				err = d.readInt64(&ch.Disband)
			case strings.EqualFold(string(key), "SendBan"):
				err = d.readInt64(&ch.SendBan)
			case strings.EqualFold(string(key), "SendBanVersion"):
				err = d.readUint64(&ch.SendBanVersion)
			case strings.EqualFold(string(key), "AllowStranger"):
				err = d.readInt64(&ch.AllowStranger)
			case strings.EqualFold(string(key), "Large"):
				err = d.readInt64(&ch.Large)
			case strings.EqualFold(string(key), "SubscriberMutationVersion"):
				err = d.readUint64(&ch.SubscriberMutationVersion)
			case strings.EqualFold(string(key), "SubscriberCount"):
				err = d.readUint64(&ch.SubscriberCount)
			case strings.EqualFold(string(key), "DirectoryProjectionState"):
				var v uint8
				err = d.readUint8(&v)
				if err == nil {
					ch.DirectoryProjectionState = metadb.DirectoryProjectionState(v)
				}
			case strings.EqualFold(string(key), "DirectoryProjectionGeneration"):
				err = d.readUint64(&ch.DirectoryProjectionGeneration)
			default:
				return metadb.ErrInvalidArgument
			}
		}
		if err != nil {
			return err
		}
		more, err := d.readObjectNext()
		if err != nil || !more {
			return err
		}
	}
}

func (d *spJSONDecoder) readSendBanResult(groupIdx, itemIdx int, res *metadb.SendBanResult) error {
	empty, err := d.readObjectStart()
	if err != nil || empty {
		return err
	}
	for {
		key, err := d.readKeySlice()
		if err != nil {
			return err
		}
		if err := d.expectByte(':'); err != nil {
			return err
		}
		switch string(key) {
		case "status":
			err = d.readArenaString(groupIdx, itemIdx, spFieldReplyUserPolicyStatus, &res.Status)
		case "send_ban":
			err = d.readInt64(&res.SendBan)
		case "send_ban_version":
			err = d.readUint64(&res.Version)
		case "previous_policy":
			err = d.readSendBanPolicyPtr(&res.Previous)
		default:
			switch {
			case strings.EqualFold(string(key), "status"):
				err = d.readArenaString(groupIdx, itemIdx, spFieldReplyUserPolicyStatus, &res.Status)
			case strings.EqualFold(string(key), "send_ban"):
				err = d.readInt64(&res.SendBan)
			case strings.EqualFold(string(key), "send_ban_version"):
				err = d.readUint64(&res.Version)
			case strings.EqualFold(string(key), "previous_policy"):
				err = d.readSendBanPolicyPtr(&res.Previous)
			default:
				return metadb.ErrInvalidArgument
			}
		}
		if err != nil {
			return err
		}
		more, err := d.readObjectNext()
		if err != nil || !more {
			return err
		}
	}
}

func (d *spJSONDecoder) readSendBanPolicyPtr(dst **metadb.SendBanPolicy) error {
	d.skipWS()
	if d.consumeNull() {
		*dst = nil
		return nil
	}
	var p metadb.SendBanPolicy
	empty, err := d.readObjectStart()
	if err != nil {
		return err
	}
	if !empty {
		for {
			key, err := d.readKeySlice()
			if err != nil {
				return err
			}
			if err := d.expectByte(':'); err != nil {
				return err
			}
			switch string(key) {
			case "send_ban":
				err = d.readInt64(&p.SendBan)
			case "send_ban_version":
				err = d.readUint64(&p.Version)
			default:
				if strings.EqualFold(string(key), "send_ban") {
					err = d.readInt64(&p.SendBan)
				} else if strings.EqualFold(string(key), "send_ban_version") {
					err = d.readUint64(&p.Version)
				} else {
					return metadb.ErrInvalidArgument
				}
			}
			if err != nil {
				return err
			}
			more, err := d.readObjectNext()
			if err != nil {
				return err
			}
			if !more {
				break
			}
		}
	}
	*dst = &p
	return nil
}

func (d *spJSONDecoder) readAgentGroupMember(groupIdx, itemIdx int, m *metadb.AgentGroupMember) error {
	empty, err := d.readObjectStart()
	if err != nil || empty {
		return err
	}
	for {
		key, err := d.readKeySlice()
		if err != nil {
			return err
		}
		if err := d.expectByte(':'); err != nil {
			return err
		}
		switch string(key) {
		case "channel_id":
			err = d.readInternedReadString(groupIdx, itemIdx, spFieldReplyAgentChannelID, &m.ChannelID)
		case "channel_type":
			err = d.readInt64(&m.ChannelType)
		case "uid":
			err = d.readInternedReadString(groupIdx, itemIdx, spFieldReplyAgentUID, &m.UID)
		case "actor_kind":
			err = d.readUint8(&m.ActorKind)
		case "wake_mode":
			err = d.readUint8(&m.WakeMode)
		case "read_only":
			err = d.readBool(&m.ReadOnly)
		case "attr_version":
			err = d.readUint64(&m.AttrVersion)
		case "updated_at":
			err = d.readInt64(&m.UpdatedAt)
		default:
			switch {
			case strings.EqualFold(string(key), "channel_id"):
				err = d.readInternedReadString(groupIdx, itemIdx, spFieldReplyAgentChannelID, &m.ChannelID)
			case strings.EqualFold(string(key), "channel_type"):
				err = d.readInt64(&m.ChannelType)
			case strings.EqualFold(string(key), "uid"):
				err = d.readInternedReadString(groupIdx, itemIdx, spFieldReplyAgentUID, &m.UID)
			case strings.EqualFold(string(key), "actor_kind"):
				err = d.readUint8(&m.ActorKind)
			case strings.EqualFold(string(key), "wake_mode"):
				err = d.readUint8(&m.WakeMode)
			case strings.EqualFold(string(key), "read_only"):
				err = d.readBool(&m.ReadOnly)
			case strings.EqualFold(string(key), "attr_version"):
				err = d.readUint64(&m.AttrVersion)
			case strings.EqualFold(string(key), "updated_at"):
				err = d.readInt64(&m.UpdatedAt)
			default:
				return metadb.ErrInvalidArgument
			}
		}
		if err != nil {
			return err
		}
		more, err := d.readObjectNext()
		if err != nil || !more {
			return err
		}
	}
}
