package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const maxAPIResponseBytes = 4 << 20

// APIError captures a non-2xx Product HTTP API response with structured fields.
type APIError struct {
	StatusCode int
	Body       string
	Retryable  bool
}

func (e *APIError) Error() string {
	return fmt.Sprintf("wukongim api HTTP %d: %s", e.StatusCode, strings.TrimSpace(e.Body))
}

// ProductAPIClient calls the WuKongIM Product HTTP API for AgentGroup operations.
type ProductAPIClient struct {
	baseURL  string
	apiToken string
	client   *http.Client
}

// NewProductAPIClient constructs a bounded Product HTTP API client.
func NewProductAPIClient(baseURL, apiToken string, timeout time.Duration) *ProductAPIClient {
	return &ProductAPIClient{
		baseURL:  strings.TrimRight(baseURL, "/"),
		apiToken: strings.TrimSpace(apiToken),
		client:   &http.Client{Timeout: timeout},
	}
}

type routeResponse struct {
	TCPAddr string `json:"tcp_addr"`
	WSAddr  string `json:"ws_addr"`
	WSSAddr string `json:"wss_addr"`
}

// DiscoverWSURL resolves the gateway WebSocket endpoint via GET /route.
func (c *ProductAPIClient) DiscoverWSURL(ctx context.Context) (string, error) {
	var resp routeResponse
	if err := c.doJSON(ctx, http.MethodGet, "/route", nil, &resp); err != nil {
		return "", err
	}
	if strings.TrimSpace(resp.WSAddr) != "" {
		return normalizeWSAddr(resp.WSAddr, false), nil
	}
	if strings.TrimSpace(resp.WSSAddr) != "" {
		return normalizeWSAddr(resp.WSSAddr, true), nil
	}
	return "", errors.New("wukongim /route returned neither ws_addr nor wss_addr")
}

func normalizeWSAddr(raw string, secure bool) string {
	addr := strings.TrimSpace(raw)
	if strings.HasPrefix(addr, "ws://") || strings.HasPrefix(addr, "wss://") {
		return addr
	}
	if secure {
		return "wss://" + addr
	}
	return "ws://" + addr
}

// RegisterUserToken provisions a gateway token for UID via POST /user/token.
func (c *ProductAPIClient) RegisterUserToken(ctx context.Context, uid, token, deviceID string, deviceFlag int) error {
	req := map[string]any{
		"uid":          uid,
		"token":        token,
		"device_flag":  deviceFlag,
		"device_level": 1,
	}
	if deviceID != "" {
		req["device_id"] = deviceID
	}
	return c.doJSON(ctx, http.MethodPost, "/user/token", req, nil)
}

func (c *ProductAPIClient) doJSON(ctx context.Context, method, path string, reqBody any, respOut any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal request %s %s: %w", method, path, err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("build request %s %s: %w", method, path, err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.apiToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiToken)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("call %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read response %s %s: %w", method, path, err)
	}
	if len(data) > maxAPIResponseBytes {
		return fmt.Errorf("response %s %s exceeded %d bytes", method, path, maxAPIResponseBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{
			StatusCode: resp.StatusCode,
			Body:       string(data),
			Retryable:  resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusTooManyRequests,
		}
	}
	if respOut != nil && len(bytes.TrimSpace(data)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if err := dec.Decode(respOut); err != nil {
			return fmt.Errorf("decode response %s %s: %w (body=%s)", method, path, err, strings.TrimSpace(string(data)))
		}
	}
	return nil
}

// PostJSON sends a JSON POST request to path and decodes the response object with json.Number precision.
func (c *ProductAPIClient) PostJSON(ctx context.Context, path string, req map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodPost, path, req, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetMembers queries GET /channel/members for an AgentGroup (12).
func (c *ProductAPIClient) GetMembers(ctx context.Context, channelID, afterUID string, limit int) (map[string]any, error) {
	q := url.Values{}
	q.Set("channel_id", channelID)
	q.Set("channel_type", strconv.Itoa(12))
	if afterUID != "" {
		q.Set("after_uid", afterUID)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodGet, "/channel/members?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// encodeMessagePayload converts either plain text or raw JSON payload string into UTF-8 JSON bytes.
func encodeMessagePayload(text, payloadJSON string) ([]byte, error) {
	if strings.TrimSpace(payloadJSON) != "" {
		raw := []byte(strings.TrimSpace(payloadJSON))
		if !json.Valid(raw) {
			return nil, errors.New("payload_json must be valid JSON")
		}
		return raw, nil
	}
	if text == "" {
		return nil, errors.New("either text or payload_json is required")
	}
	return json.Marshal(map[string]any{
		"type":    1,
		"content": text,
	})
}

// decodePayloadBytes extracts text/JSON representation from raw UTF-8 payload bytes.
func decodePayloadBytes(raw []byte) (string, any) {
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&obj) == nil {
		if s, ok := obj["content"].(string); ok {
			return s, obj
		}
		return string(raw), obj
	}
	return string(raw), string(raw)
}

// decodeBase64Payload attempts to decode WuKongIM HTTP base64 payload into text/JSON representation.
func decodeBase64Payload(b64 string) (decodedText string, decodedJSON any) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return b64, nil
	}
	text, parsed := decodePayloadBytes(raw)
	if _, isMap := parsed.(map[string]any); isMap {
		return text, parsed
	}
	return text, nil
}

func jsonInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	case float64:
		return int64(x), true
	case int64:
		return x, true
	case int:
		return int64(x), true
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func jsonUint64(v any) (uint64, bool) {
	switch x := v.(type) {
	case json.Number:
		n, err := strconv.ParseUint(x.String(), 10, 64)
		return n, err == nil
	case float64:
		if x < 0 {
			return 0, false
		}
		return uint64(x), true
	case uint64:
		return x, true
	case int64:
		if x < 0 {
			return 0, false
		}
		return uint64(x), true
	case string:
		n, err := strconv.ParseUint(strings.TrimSpace(x), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func jsonDecimalString(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	case int64:
		return strconv.FormatInt(x, 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	case float64:
		return strconv.FormatInt(int64(x), 10)
	default:
		return ""
	}
}
