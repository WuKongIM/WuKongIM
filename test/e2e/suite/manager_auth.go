//go:build e2e

package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

const (
	e2eDefaultManagerUsername  = "e2e-admin"
	e2eDefaultManagerPassword  = "e2e-secret"
	e2eDefaultManagerJWTSecret = "wukongim-e2e-manager-jwt-secret"
	e2eDefaultManagerJWTIssuer = "wukongim-e2e-manager"
	e2eDefaultManagerUsersJSON = `[{"username":"e2e-admin","password":"e2e-secret","permissions":[{"resource":"*","actions":["*"]}]}]`
)

var defaultManagerAuthRegistry = struct {
	mu     sync.RWMutex
	tokens map[string]string
}{
	tokens: make(map[string]string),
}

// defaultManagerAuthConfigLines returns default authenticated Manager settings
// for e2e nodes that enable Manager HTTP without supplying explicit auth overrides.
func defaultManagerAuthConfigLines(overrides map[string]string) []configLine {
	if hasExplicitManagerAuthOverrides(overrides) {
		return nil
	}
	return []configLine{
		{key: "WK_MANAGER_AUTH_ON", value: "true"},
		{key: "WK_MANAGER_JWT_SECRET", value: e2eDefaultManagerJWTSecret},
		{key: "WK_MANAGER_JWT_ISSUER", value: e2eDefaultManagerJWTIssuer},
		{key: "WK_MANAGER_USERS", value: e2eDefaultManagerUsersJSON},
	}
}

func hasExplicitManagerAuthOverrides(overrides map[string]string) bool {
	if len(overrides) == 0 {
		return false
	}
	for _, key := range []string{"WK_MANAGER_AUTH_ON", "WK_MANAGER_USERS", "WK_MANAGER_JWT_SECRET"} {
		if _, ok := overrides[key]; ok {
			return true
		}
	}
	return false
}

func usesDefaultManagerAuth(spec NodeSpec) bool {
	return strings.TrimSpace(spec.ManagerAddr) != "" && !hasExplicitManagerAuthOverrides(spec.ConfigOverrides)
}

func registerDefaultManagerAuthHost(t testing.TB, addr string) {
	host := strings.TrimSpace(addr)
	if host == "" {
		return
	}
	defaultManagerAuthRegistry.mu.Lock()
	defaultManagerAuthRegistry.tokens[host] = ""
	defaultManagerAuthRegistry.mu.Unlock()
	if t != nil {
		t.Cleanup(func() {
			defaultManagerAuthRegistry.mu.Lock()
			delete(defaultManagerAuthRegistry.tokens, host)
			defaultManagerAuthRegistry.mu.Unlock()
		})
	}
}

// DefaultManagerToken logs in to an e2e node running with default Manager auth
// and caches the bearer token for subsequent helper requests to the same host.
func DefaultManagerToken(ctx context.Context, managerAddr string) (string, error) {
	host := strings.TrimSpace(managerAddr)
	if host == "" {
		return "", fmt.Errorf("manager address is empty")
	}
	defaultManagerAuthRegistry.mu.RLock()
	cached := defaultManagerAuthRegistry.tokens[host]
	defaultManagerAuthRegistry.mu.RUnlock()
	if cached != "" {
		return cached, nil
	}

	payload, err := json.Marshal(map[string]string{
		"username": e2eDefaultManagerUsername,
		"password": e2eDefaultManagerPassword,
	})
	if err != nil {
		return "", err
	}
	loginURL := "http://" + host + "/manager/login"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, loginURL, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode/100 != 2 {
		return "", &HTTPStatusError{
			Method:     http.MethodPost,
			URL:        loginURL,
			StatusCode: resp.StatusCode,
			Body:       string(respBody),
		}
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return "", fmt.Errorf("decode POST %s: %w body=%s", loginURL, err, strings.TrimSpace(string(respBody)))
	}
	if strings.TrimSpace(out.AccessToken) == "" {
		return "", fmt.Errorf("POST %s returned empty access_token", loginURL)
	}

	defaultManagerAuthRegistry.mu.Lock()
	if _, registered := defaultManagerAuthRegistry.tokens[host]; registered {
		defaultManagerAuthRegistry.tokens[host] = out.AccessToken
	}
	defaultManagerAuthRegistry.mu.Unlock()
	return out.AccessToken, nil
}

// AttachDefaultManagerAuth adds a default e2e Manager bearer token to protected
// /manager/* requests targeting nodes started with WithManagerHTTP default auth.
func AttachDefaultManagerAuth(ctx context.Context, req *http.Request) error {
	if req == nil || req.URL == nil {
		return nil
	}
	if req.Header.Get("Authorization") != "" {
		return nil
	}
	path := req.URL.Path
	if path != "/manager" && !strings.HasPrefix(path, "/manager/") {
		return nil
	}
	if path == "/manager/login" || path == "/manager/auth-status" {
		return nil
	}
	host := strings.TrimSpace(req.URL.Host)
	defaultManagerAuthRegistry.mu.RLock()
	cached, registered := defaultManagerAuthRegistry.tokens[host]
	defaultManagerAuthRegistry.mu.RUnlock()
	if !registered {
		return nil
	}
	if cached != "" {
		req.Header.Set("Authorization", "Bearer "+cached)
		return nil
	}
	token, err := DefaultManagerToken(ctx, host)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}
