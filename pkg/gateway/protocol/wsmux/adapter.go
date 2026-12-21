package wsmux

import (
	"bytes"
	"fmt"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/protocol"
	protojsonrpc "github.com/WuKongIM/WuKongIM/pkg/gateway/protocol/jsonrpc"
	protowkproto "github.com/WuKongIM/WuKongIM/pkg/gateway/protocol/wkproto"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

const Name = "wsmux"

type Adapter struct {
	wkproto *protowkproto.Adapter
	jsonrpc *protojsonrpc.Adapter
}

var _ protocol.DecodedFrameOwner = (*Adapter)(nil)
var _ protocol.ConnectAuthenticationPolicy = (*Adapter)(nil)
var _ protocol.ReplyTokenTracker = (*Adapter)(nil)

func New() *Adapter {
	return &Adapter{
		wkproto: protowkproto.New(),
		jsonrpc: protojsonrpc.New(),
	}
}

func (a *Adapter) Name() string {
	if a == nil {
		return ""
	}
	return Name
}

// OwnsDecodedFrames reports whether every nested protocol can safely retain decoded frames.
func (a *Adapter) OwnsDecodedFrames() bool {
	if a == nil {
		return false
	}
	wkOwner, wkOK := any(a.wkproto).(protocol.DecodedFrameOwner)
	jsonOwner, jsonOK := any(a.jsonrpc).(protocol.DecodedFrameOwner)
	return wkOK && wkOwner.OwnsDecodedFrames() && jsonOK && jsonOwner.OwnsDecodedFrames()
}

// ConnectAuthenticationRequired delegates to the protocol selected by Decode.
func (a *Adapter) ConnectAuthenticationRequired(sess session.Session) (bool, bool) {
	adapter, _, _, err := a.resolveAdapter(sess, nil)
	if err != nil || adapter == nil {
		return false, false
	}
	policy, ok := adapter.(protocol.ConnectAuthenticationPolicy)
	if !ok {
		return false, true
	}
	return policy.ConnectAuthenticationRequired(sess)
}

func (a *Adapter) Decode(sess session.Session, in []byte) ([]frame.Frame, int, error) {
	return a.DecodeInto(sess, in, nil)
}

// DecodeIntoWithReleasers selects the nested protocol on the first frame and
// delegates wkproto sessions to DecodeIntoWithReleasers so WebSocket wkproto
// connections recycle pooled SendPacket slabs identically to TCP wkproto.
func (a *Adapter) DecodeIntoWithReleasers(sess session.Session, in []byte, dst []frame.Frame, relDst []gatewaytypes.FrameReleaser) ([]frame.Frame, []gatewaytypes.FrameReleaser, int, error) {
	adapter, protocolName, alreadySelected, err := a.resolveAdapter(sess, in)
	if err != nil || adapter == nil {
		return nil, nil, 0, err
	}
	if !alreadySelected && sess != nil && protocolName != "" {
		sess.SetValue(gatewaytypes.SessionValueProtocolName, protocolName)
	}
	switch protocolName {
	case protowkproto.Name:
		return a.wkproto.DecodeIntoWithReleasers(sess, in, dst, relDst)
	case protojsonrpc.Name:
		frames, consumed, err := a.jsonrpc.DecodeInto(sess, in, dst)
		return frames, nil, consumed, err
	default:
		frames, consumed, err := adapter.Decode(sess, in)
		return frames, nil, consumed, err
	}
}

// DecodeInto selects the nested protocol on the first frame (persisting the selection
// only once per session) and delegates decoding into dst to avoid per-frame slice
// and session-value allocations.
func (a *Adapter) DecodeInto(sess session.Session, in []byte, dst []frame.Frame) ([]frame.Frame, int, error) {
	adapter, protocolName, alreadySelected, err := a.resolveAdapter(sess, in)
	if err != nil || adapter == nil {
		return nil, 0, err
	}
	if !alreadySelected && sess != nil && protocolName != "" {
		sess.SetValue(gatewaytypes.SessionValueProtocolName, protocolName)
	}
	switch protocolName {
	case protowkproto.Name:
		return a.wkproto.DecodeInto(sess, in, dst)
	case protojsonrpc.Name:
		return a.jsonrpc.DecodeInto(sess, in, dst)
	default:
		return adapter.Decode(sess, in)
	}
}

func (a *Adapter) Encode(sess session.Session, f frame.Frame, meta session.OutboundMeta) ([]byte, error) {
	adapter, _, _, err := a.resolveAdapter(sess, nil)
	if err != nil {
		return nil, err
	}
	if adapter == nil {
		return nil, fmt.Errorf("gateway/protocol/wsmux: protocol not selected")
	}
	return adapter.Encode(sess, f, meta)
}

// EncodeOwned delegates pooled buffer encoding to the selected nested adapter.
func (a *Adapter) EncodeOwned(sess session.Session, f frame.Frame, meta session.OutboundMeta) ([]byte, transport.OwnedPayloadReleaser, error) {
	adapter, protocolName, _, err := a.resolveAdapter(sess, nil)
	if err != nil {
		return nil, nil, err
	}
	if adapter == nil {
		return nil, nil, fmt.Errorf("gateway/protocol/wsmux: protocol not selected")
	}
	switch protocolName {
	case protowkproto.Name:
		return a.wkproto.EncodeOwned(sess, f, meta)
	case protojsonrpc.Name:
		return a.jsonrpc.EncodeOwned(sess, f, meta)
	default:
		encoded, err := adapter.Encode(sess, f, meta)
		return encoded, nil, err
	}
}

func (a *Adapter) OnOpen(session.Session) error {
	return nil
}

func (a *Adapter) OnClose(sess session.Session) error {
	adapter, _, _, err := a.resolveAdapter(sess, nil)
	if err != nil || adapter == nil {
		return nil
	}
	return adapter.OnClose(sess)
}

func (a *Adapter) TakeReplyTokens(sess session.Session, count int) []string {
	if count <= 0 {
		return nil
	}
	adapter, protocolName, _, err := a.resolveAdapter(sess, nil)
	if err != nil || protocolName != protojsonrpc.Name {
		return nil
	}
	tracker, ok := adapter.(protocol.ReplyTokenTracker)
	if !ok {
		return nil
	}
	return tracker.TakeReplyTokens(sess, count)
}

func (a *Adapter) resolveAdapter(sess session.Session, in []byte) (protocol.Adapter, string, bool, error) {
	if a == nil {
		return nil, "", false, fmt.Errorf("gateway/protocol/wsmux: nil adapter")
	}

	if protocolName := selectedProtocol(sess); protocolName != "" && protocolName != Name {
		adapter, name, err := a.adapterForProtocol(protocolName)
		return adapter, name, true, err
	}

	trimmed := bytes.TrimLeft(in, " \t\r\n")
	if len(trimmed) == 0 {
		return nil, "", false, nil
	}
	switch trimmed[0] {
	case '{', '[':
		return a.jsonrpc, protojsonrpc.Name, false, nil
	default:
		return a.wkproto, protowkproto.Name, false, nil
	}
}

func (a *Adapter) adapterForProtocol(protocolName string) (protocol.Adapter, string, error) {
	switch protocolName {
	case protojsonrpc.Name:
		return a.jsonrpc, protocolName, nil
	case protowkproto.Name:
		return a.wkproto, protocolName, nil
	default:
		return nil, "", fmt.Errorf("gateway/protocol/wsmux: unsupported protocol %q", protocolName)
	}
}

func selectedProtocol(sess session.Session) string {
	if sess == nil {
		return ""
	}
	value, _ := sess.Value(gatewaytypes.SessionValueProtocolName).(string)
	return value
}
