package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"time"
)

const (
	// HeaderTimestamp carries the Unix timestamp in seconds used when computing HeaderSignature.
	HeaderTimestamp = "X-WK-Timestamp"
	// HeaderSignature carries the HMAC-SHA256 signature formatted as "sha256=<lowercase hex>".
	HeaderSignature = "X-WK-Signature"
)

// SignPayload returns the webhook HMAC-SHA256 signature header value over
// "<timestamp>.<rawBody>" using secret.
func SignPayload(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte{'.'})
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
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
	header.Set(HeaderTimestamp, timestamp)
	header.Set(HeaderSignature, SignPayload(secret, timestamp, body))
}
