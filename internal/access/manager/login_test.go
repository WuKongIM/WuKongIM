package manager

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

func TestManagerLoginInfo(t *testing.T) {
	for _, tc := range []struct {
		name    string
		users   []UserConfig
		authOff bool
		want    string
	}{
		{name: "configured guest", users: []UserConfig{{Username: "admin", Password: "private"}, {Username: "guest", Password: "custom-guest-password"}}, want: `{"guest":{"username":"guest","password":"custom-guest-password"}}`},
		{name: "no guest", users: []UserConfig{{Username: "admin", Password: "private"}}, want: `{}`},
		{name: "exact username only", users: []UserConfig{{Username: "Guest", Password: "private"}, {Username: "guest-admin", Password: "private"}}, want: `{}`},
		{name: "empty password", users: []UserConfig{{Username: "guest", Password: ""}}, want: `{"guest":{"username":"guest","password":""}}`},
		{name: "authentication disabled", users: []UserConfig{{Username: "guest", Password: "private"}}, authOff: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auth := testAuthConfig(tc.users)
			auth.On = !tc.authOff
			srv := New(Options{Auth: auth})
			rec := httptest.NewRecorder()
			srv.Engine().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manager/login", nil))
			if tc.authOff {
				if rec.Code != http.StatusForbidden || bytes.Contains(rec.Body.Bytes(), []byte("private")) {
					t.Fatalf("disabled login info = %d %s", rec.Code, rec.Body.String())
				}
				return
			}
			if rec.Code != http.StatusOK || !jsonEqual(rec.Body.String(), tc.want) {
				t.Fatalf("login info = %d %s, want 200 %s", rec.Code, rec.Body.String(), tc.want)
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("login info must not be cached")
			}
			if len(tc.users) > 0 && tc.users[len(tc.users)-1].Username == "guest" {
				login := httptest.NewRecorder()
				guest := tc.users[len(tc.users)-1]
				srv.Engine().ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/manager/login", bytes.NewBufferString(`{"username":"guest","password":"`+guest.Password+`"}`)))
				if login.Code != http.StatusOK {
					t.Fatalf("advertised guest credentials cannot log in: %d", login.Code)
				}
			}
		})
	}
}

func TestManagerAuthStatus(t *testing.T) {
	for _, tc := range []struct {
		on   bool
		want string
	}{{false, `{"auth_enabled":false}`}, {true, `{"auth_enabled":true}`}} {
		auth := testAuthConfig([]UserConfig{{Username: "admin", Password: "private"}})
		auth.On = tc.on
		srv := New(Options{Auth: auth})
		rec := httptest.NewRecorder()
		srv.Engine().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manager/auth-status", nil))
		if rec.Code != http.StatusOK || !jsonEqual(rec.Body.String(), tc.want) || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("auth status: status=%d body=%s cache=%s", rec.Code, rec.Body.String(), rec.Header().Get("Cache-Control"))
		}
	}
}

// TestDisabledManagerExposesOnlyAuthStatus checks the actual registered route
// surface, including routes that normally use an independent MCP credential.
func TestDisabledManagerExposesOnlyAuthStatus(t *testing.T) {
	srv := New(Options{OpsMCPHandler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("disabled Manager dispatched MCP")
	})})
	routes := srv.Engine().Routes()
	if len(routes) != 1 || routes[0].Method != http.MethodGet || routes[0].Path != "/manager/auth-status" {
		t.Fatalf("unexpected disabled Manager route inventory: %d entries", len(routes))
	}
	for _, request := range []struct{ method, path string }{
		{"GET", "/manager/permissions"}, {"GET", "/manager/realtime-monitor"},
		{"GET", "/manager/backups"}, {"POST", "/manager/login"},
		{"POST", "/manager/channels"}, {"PUT", "/manager/backups/plan"},
		{"DELETE", "/manager/mcp/tokens/1"}, {"POST", "/mcp"},
		{"GET", "/mcp"}, {"HEAD", "/manager/auth-status"}, {"GET", "/manager/unregistered"},
	} {
		req := httptest.NewRequest(request.method, request.path, nil)
		req.Header.Set("Authorization", "Bearer old-session")
		rec := httptest.NewRecorder()
		srv.Engine().ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !bytes.Contains(rec.Body.Bytes(), []byte("manager_auth_disabled")) {
			t.Errorf("%s %s: got %d %s", request.method, request.path, rec.Code, rec.Body)
		}
	}
}

type recordingWarnLogger struct {
	warnings []recordedWarning
}

type recordedWarning struct {
	msg    string
	fields []wklog.Field
}

func (l *recordingWarnLogger) Debug(string, ...wklog.Field) {}
func (l *recordingWarnLogger) Info(string, ...wklog.Field)  {}
func (l *recordingWarnLogger) Warn(msg string, fields ...wklog.Field) {
	l.warnings = append(l.warnings, recordedWarning{
		msg:    msg,
		fields: append([]wklog.Field(nil), fields...),
	})
}
func (l *recordingWarnLogger) Error(string, ...wklog.Field)       {}
func (l *recordingWarnLogger) Fatal(string, ...wklog.Field)       {}
func (l *recordingWarnLogger) Named(string) wklog.Logger          { return l }
func (l *recordingWarnLogger) With(...wklog.Field) wklog.Logger   { return l }
func (l *recordingWarnLogger) Sync() error                        { return nil }

func TestManagerServerWarnsOnKnownExampleJWTSecret(t *testing.T) {
	for _, tc := range []struct {
		name      string
		authOn    bool
		secret    string
		wantWarn  bool
	}{
		{name: "v3 example dev secret", authOn: true, secret: "wukongim-dev-manager-secret", wantWarn: true},
		{name: "v2 legacy hardcoded secret", authOn: true, secret: "secret_wukongim", wantWarn: true},
		{name: "padded known secret", authOn: true, secret: "  wukongim-dev-manager-secret  ", wantWarn: true},
		{name: "custom secret", authOn: true, secret: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", wantWarn: false},
		{name: "auth disabled skips warning", authOn: false, secret: "wukongim-dev-manager-secret", wantWarn: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logger := &recordingWarnLogger{}
			auth := testAuthConfig([]UserConfig{{Username: "admin", Password: "private"}})
			auth.On = tc.authOn
			auth.JWTSecret = tc.secret

			_ = New(Options{Auth: auth, Logger: logger})

			if !tc.wantWarn {
				if len(logger.warnings) != 0 {
					t.Fatalf("warnings = %d, want 0", len(logger.warnings))
				}
				return
			}
			if len(logger.warnings) != 1 {
				t.Fatalf("warnings = %d, want 1", len(logger.warnings))
			}
			w := logger.warnings[0]
			foundEvent := false
			secretTrimmed := strings.TrimSpace(tc.secret)
			if strings.Contains(w.msg, secretTrimmed) {
				t.Fatalf("warning message leaked secret: %q", w.msg)
			}
			for _, field := range w.fields {
				if val, ok := field.Value.(string); ok {
					if field.Key == "event" && val == "internal.access.manager.insecure_jwt_secret" {
						foundEvent = true
					}
					if strings.Contains(val, secretTrimmed) {
						t.Fatalf("warning field %s leaked secret", field.Key)
					}
				}
			}
			if !foundEvent {
				t.Fatalf("missing event internal.access.manager.insecure_jwt_secret in %+v", w.fields)
			}
		})
	}
}

func TestVerifyCredentials(t *testing.T) {
	state := newAuthState(testAuthConfig([]UserConfig{
		{Username: "admin", Password: "correct-password"},
	}))
	for _, tc := range []struct {
		name     string
		username string
		password string
		want     bool
	}{
		{name: "valid credentials", username: "admin", password: "correct-password", want: true},
		{name: "wrong same-length password", username: "admin", password: "correct-passworf", want: false},
		{name: "prefix password", username: "admin", password: "correct", want: false},
		{name: "longer password", username: "admin", password: "correct-password-extra", want: false},
		{name: "empty password", username: "admin", password: "", want: false},
		{name: "unknown username", username: "other", password: "correct-password", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := state.verifyCredentials(tc.username, tc.password); got != tc.want {
				t.Fatalf("verifyCredentials(%q) = %v, want %v", tc.username, got, tc.want)
			}
		})
	}
}
