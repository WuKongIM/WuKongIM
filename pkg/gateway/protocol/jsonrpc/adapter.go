package jsonrpc

import (
	"errors"
	"io"
	"sync"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/protocol"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	pkgjsonrpc "github.com/WuKongIM/WuKongIM/pkg/protocol/jsonrpc"
)

const Name = "jsonrpc"

const replyTokenQueueSessionValue = "gateway.jsonrpc.reply_tokens"

const maxPooledEncodeBufferCap = 64 << 10

type pooledEncodeBuffer struct {
	buf []byte
}

var encodeBufferPool = sync.Pool{
	New: func() any {
		return &pooledEncodeBuffer{}
	},
}

func (b *pooledEncodeBuffer) ReleasePayload() {
	if b == nil {
		return
	}
	if cap(b.buf) > maxPooledEncodeBufferCap {
		return
	}
	b.buf = b.buf[:0]
	encodeBufferPool.Put(b)
}

type Adapter struct{}

type replyTokenQueue struct {
	mu     sync.Mutex
	tokens []string
}

var _ protocol.DecodedFrameOwner = (*Adapter)(nil)
var _ protocol.ConnectAuthenticationPolicy = (*Adapter)(nil)
var _ protocol.ReplyTokenTracker = (*Adapter)(nil)

func New() *Adapter {
	return &Adapter{}
}

func (a *Adapter) Name() string {
	if a == nil {
		return ""
	}
	return Name
}

// OwnsDecodedFrames reports that JSON-RPC Decode returns frames backed by decoder-owned values.
func (a *Adapter) OwnsDecodedFrames() bool {
	return a != nil
}

// ConnectAuthenticationRequired reports that JSON-RPC starts with CONNECT.
func (a *Adapter) ConnectAuthenticationRequired(session.Session) (bool, bool) {
	return a != nil, a != nil
}

func (a *Adapter) Decode(sess session.Session, in []byte) ([]frame.Frame, int, error) {
	return a.DecodeInto(sess, in, nil)
}

// DecodeInto decodes one JSON-RPC message from in into dst, avoiding a per-call
// slice allocation when the caller supplies a reusable or stack-backed buffer.
func (a *Adapter) DecodeInto(sess session.Session, in []byte, dst []frame.Frame) ([]frame.Frame, int, error) {
	if a == nil || len(in) == 0 {
		return nil, 0, nil
	}

	f, replyToken, consumed, err := pkgjsonrpc.DecodeFrameBytes(in)
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	if replyToken != "" {
		a.pushReplyToken(sess, replyToken)
	}
	frames := dst[:0]
	if cap(frames) == 0 {
		frames = make([]frame.Frame, 0, 1)
	}
	return append(frames, f), consumed, nil
}

func (a *Adapter) Encode(_ session.Session, f frame.Frame, meta session.OutboundMeta) ([]byte, error) {
	if a == nil {
		return nil, nil
	}
	return pkgjsonrpc.AppendEncodedFrame(
		make([]byte, 0, pkgjsonrpc.EstimateEncodedFrameSize(f, meta.ReplyToken)),
		meta.ReplyToken,
		f,
	)
}

// EncodeOwned encodes f into a pooled buffer whose ownership transfers to an
// OwnedWriter transport until ReleasePayload is invoked after write completion.
func (a *Adapter) EncodeOwned(_ session.Session, f frame.Frame, meta session.OutboundMeta) ([]byte, transport.OwnedPayloadReleaser, error) {
	if a == nil {
		return nil, nil, nil
	}
	entry := encodeBufferPool.Get().(*pooledEncodeBuffer)
	encoded, err := pkgjsonrpc.AppendEncodedFrame(entry.buf[:0], meta.ReplyToken, f)
	if err != nil {
		entry.ReleasePayload()
		return nil, nil, err
	}
	entry.buf = encoded
	return encoded, entry, nil
}

func (a *Adapter) OnOpen(sess session.Session) error {
	if sess != nil {
		sess.SetValue(replyTokenQueueSessionValue, &replyTokenQueue{})
	}
	return nil
}

func (a *Adapter) OnClose(sess session.Session) error {
	replyTokenQueueForSession(sess, false).clear()
	return nil
}

func (a *Adapter) TakeReplyTokens(sess session.Session, count int) []string {
	if a == nil || sess == nil || count <= 0 {
		return nil
	}

	return replyTokenQueueForSession(sess, false).take(count)
}

func (a *Adapter) pushReplyToken(sess session.Session, token string) {
	if a == nil || sess == nil || token == "" {
		return
	}

	replyTokenQueueForSession(sess, true).push(token)
}

type valueLoadOrStorer interface {
	LoadOrStoreValue(key string, value any) (actual any, loaded bool)
}

func replyTokenQueueForSession(sess session.Session, create bool) *replyTokenQueue {
	if sess == nil {
		return nil
	}
	if queue, _ := sess.Value(replyTokenQueueSessionValue).(*replyTokenQueue); queue != nil {
		return queue
	}
	if !create {
		return nil
	}

	queue := &replyTokenQueue{}
	if loader, ok := sess.(valueLoadOrStorer); ok {
		actual, _ := loader.LoadOrStoreValue(replyTokenQueueSessionValue, queue)
		if existing, _ := actual.(*replyTokenQueue); existing != nil {
			return existing
		}
	}
	sess.SetValue(replyTokenQueueSessionValue, queue)
	return queue
}

func (q *replyTokenQueue) push(token string) {
	if q == nil || token == "" {
		return
	}

	q.mu.Lock()
	q.tokens = append(q.tokens, token)
	q.mu.Unlock()
}

func (q *replyTokenQueue) take(count int) []string {
	if q == nil || count <= 0 {
		return nil
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	if len(q.tokens) == 0 {
		return nil
	}
	if count > len(q.tokens) {
		count = len(q.tokens)
	}

	tokens := q.tokens[:count:count]
	if count == len(q.tokens) {
		q.tokens = nil
	} else {
		q.tokens = q.tokens[count:]
	}
	return tokens
}

func (q *replyTokenQueue) clear() {
	if q == nil {
		return
	}

	q.mu.Lock()
	q.tokens = nil
	q.mu.Unlock()
}
