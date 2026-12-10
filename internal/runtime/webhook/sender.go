package webhook

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

const maxCachedEventURLs = 64

// HTTPSenderOptions configures outbound HTTP webhook delivery.
type HTTPSenderOptions struct {
	// Addr is the base webhook URL. The event query parameter is added per request.
	Addr string
	// Secret optionally enables HMAC-SHA256 signing via X-WK-Timestamp and X-WK-Signature headers.
	Secret string
	// Timeout bounds one outbound HTTP request attempt.
	Timeout time.Duration
	// Client optionally supplies a shared HTTP client for tests or custom transports.
	Client *http.Client
	// Now optionally supplies the clock used for signature timestamps in tests.
	Now func() time.Time
}

// HTTPSender posts JSON webhook requests to one configured endpoint.
type HTTPSender struct {
	addr    string
	secret  string
	timeout time.Duration
	client  *http.Client
	now     func() time.Time

	urlMu     sync.RWMutex
	eventURLs map[string]*url.URL
}

// NewHTTPSender creates an HTTP webhook sender.
func NewHTTPSender(opts HTTPSenderOptions) *HTTPSender {
	client := opts.Client
	if client == nil {
		client = &http.Client{}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &HTTPSender{
		addr:      opts.Addr,
		secret:    opts.Secret,
		timeout:   opts.Timeout,
		client:    client,
		now:       nowFn,
		eventURLs: make(map[string]*url.URL, 8),
	}
}

func (s *HTTPSender) resolveEventURL(req SendRequest) (*url.URL, error) {
	s.urlMu.RLock()
	cached := s.eventURLs[req.Event]
	s.urlMu.RUnlock()
	if cached != nil {
		return cached, nil
	}

	target, err := url.Parse(s.addr)
	if err != nil {
		return nil, err
	}
	query := target.Query()
	query.Set("event", req.Event)
	target.RawQuery = query.Encode()

	s.urlMu.Lock()
	if existing := s.eventURLs[req.Event]; existing != nil {
		s.urlMu.Unlock()
		return existing, nil
	}
	if len(s.eventURLs) < maxCachedEventURLs {
		s.eventURLs[req.Event] = target
	}
	s.urlMu.Unlock()
	return target, nil
}

// Send posts the encoded webhook body as JSON. Only HTTP 200 is classified as success.
func (s *HTTPSender) Send(ctx context.Context, req SendRequest) error {
	if s == nil || s.addr == "" {
		return fmt.Errorf("webhook: http addr is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if s.timeout > 0 {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > s.timeout {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, s.timeout)
			defer cancel()
		}
	}
	target, err := s.resolveEventURL(req)
	if err != nil {
		return err
	}
	urlCopy := *target
	bodyBytes := req.Body
	bodyReader := bytes.NewReader(bodyBytes)
	baseReq := http.Request{
		Method:        http.MethodPost,
		URL:           &urlCopy,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        make(http.Header, 3),
		Body:          io.NopCloser(bodyReader),
		ContentLength: int64(len(bodyBytes)),
		Host:          urlCopy.Host,
		GetBody: func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(bodyBytes)), nil
		},
	}
	httpReq := baseReq.WithContext(ctx)
	httpReq.Header.Set("Content-Type", "application/json")
	ApplySignatureHeaders(httpReq.Header, s.secret, req.Body, s.now())
	resp, err := s.client.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("webhook: http status %s", strconv.Itoa(resp.StatusCode))
	}
	return nil
}
