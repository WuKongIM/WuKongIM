package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"net/http"
	"net/textproto"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// HeaderTimestamp carries the Unix timestamp in seconds used when computing HeaderSignature.
	HeaderTimestamp = "X-WK-Timestamp"
	// HeaderSignature carries the HMAC-SHA256 signature formatted as "sha256=<lowercase hex>".
	HeaderSignature = "X-WK-Signature"
)

var (
	canonicalHeaderTimestamp = textproto.CanonicalMIMEHeaderKey(HeaderTimestamp)
	canonicalHeaderSignature = textproto.CanonicalMIMEHeaderKey(HeaderSignature)
)

type pooledHMAC struct {
	mac   hash.Hash
	tsDot [64]byte
	sum   [sha256.Size]byte
}

type cachedSecretHMACPool struct {
	secret string
	pool   sync.Pool
}

var cachedHMACPool atomic.Pointer[cachedSecretHMACPool]

func hmacPoolForSecret(secret string) *cachedSecretHMACPool {
	if cached := cachedHMACPool.Load(); cached != nil && cached.secret == secret {
		return cached
	}
	secretBytes := []byte(secret)
	next := &cachedSecretHMACPool{
		secret: secret,
		pool: sync.Pool{
			New: func() any {
				return &pooledHMAC{mac: hmac.New(sha256.New, secretBytes)}
			},
		},
	}
	cachedHMACPool.Store(next)
	return next
}

// SignPayload returns the webhook HMAC-SHA256 signature header value over
// "<timestamp>.<rawBody>" using secret.
func SignPayload(secret, timestamp string, body []byte) string {
	entry := hmacPoolForSecret(secret)
	h := entry.pool.Get().(*pooledHMAC)
	h.mac.Reset()
	if len(timestamp)+1 <= len(h.tsDot) {
		n := copy(h.tsDot[:], timestamp)
		h.tsDot[n] = '.'
		h.mac.Write(h.tsDot[:n+1])
	} else {
		tsDot := make([]byte, len(timestamp)+1)
		copy(tsDot, timestamp)
		tsDot[len(timestamp)] = '.'
		h.mac.Write(tsDot)
	}
	h.mac.Write(body)
	sum := h.mac.Sum(h.sum[:0])

	var sigBuf [7 + sha256.Size*2]byte
	copy(sigBuf[:7], "sha256=")
	hex.Encode(sigBuf[7:], sum)
	entry.pool.Put(h)
	return string(sigBuf[:])
}

// ApplySignatureHeaders attaches HeaderTimestamp and HeaderSignature to header
// when secret is non-empty. An empty secret leaves header unchanged.
func ApplySignatureHeaders(header http.Header, secret string, body []byte, now time.Time) {
	if header == nil || secret == "" {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	timestamp := strconv.FormatInt(now.Unix(), 10)
	header[canonicalHeaderTimestamp] = []string{timestamp}
	header[canonicalHeaderSignature] = []string{SignPayload(secret, timestamp, body)}
}
