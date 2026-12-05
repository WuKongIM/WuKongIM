package manager

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	jwt "github.com/golang-jwt/jwt/v5"
)

var knownExampleJWTSecrets = [][]byte{
	[]byte("wukongim-dev-manager-secret"),
	[]byte("secret_wukongim"),
}

var errMissingBearerToken = errors.New("missing bearer token")

const managerUsernameContextKey = "manager_username"

type managerClaims struct {
	Username     string `json:"username"`
	SessionEpoch uint64 `json:"session_epoch"`
	jwt.RegisteredClaims
}

type userPrincipal struct {
	password    string
	permissions map[string]map[string]struct{}
	grants      []PermissionConfig
}

type authState struct {
	on        bool
	jwtSecret []byte
	jwtIssuer string
	jwtExpire time.Duration
	users     map[string]userPrincipal
}

func newAuthState(cfg AuthConfig) authState {
	state := authState{
		on:        cfg.On,
		jwtSecret: []byte(cfg.JWTSecret),
		jwtIssuer: cfg.JWTIssuer,
		jwtExpire: cfg.JWTExpire,
		users:     make(map[string]userPrincipal, len(cfg.Users)),
	}
	if state.jwtExpire <= 0 {
		state.jwtExpire = 24 * time.Hour
	}
	for _, user := range cfg.Users {
		principal := userPrincipal{
			password:    user.Password,
			permissions: make(map[string]map[string]struct{}, len(user.Permissions)),
		}
		for _, permission := range user.Permissions {
			actions := make(map[string]struct{}, len(permission.Actions))
			for _, action := range permission.Actions {
				actions[action] = struct{}{}
			}
			principal.permissions[permission.Resource] = actions
			principal.grants = append(principal.grants, PermissionConfig{
				Resource: permission.Resource,
				Actions:  append([]string(nil), permission.Actions...),
			})
		}
		state.users[user.Username] = principal
	}
	return state
}

func (a authState) enabled() bool {
	return a.on
}

func (a authState) verifyCredentials(username, password string) bool {
	principal, ok := a.users[username]
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(principal.password), []byte(password)) == 1
}

// usesKnownExampleJWTSecret reports whether the configured signing secret matches
// a published development/example default that must not be reused in production.
func (a authState) usesKnownExampleJWTSecret() bool {
	trimmed := []byte(strings.TrimSpace(string(a.jwtSecret)))
	for _, known := range knownExampleJWTSecrets {
		if subtle.ConstantTimeCompare(trimmed, known) == 1 {
			return true
		}
	}
	return false
}

func (a authState) hasPermission(username, resource, action string) bool {
	principal, ok := a.users[username]
	if !ok {
		return false
	}
	return hasPermissionAction(principal.permissions[resource], action) ||
		hasPermissionAction(principal.permissions["*"], action)
}

// hasExplicitPermission deliberately excludes wildcard grants. It is reserved
// for recovery actions that require a separately reviewed operator grant.
func (a authState) hasExplicitPermission(username, resource, action string) bool {
	principal, ok := a.users[username]
	if !ok {
		return false
	}
	_, ok = principal.permissions[resource][action]
	return ok
}

func hasPermissionAction(actions map[string]struct{}, action string) bool {
	if len(actions) == 0 {
		return false
	}
	if _, ok := actions["*"]; ok {
		return true
	}
	_, ok := actions[action]
	return ok
}

func (a authState) permissionsFor(username string) []PermissionConfig {
	principal, ok := a.users[username]
	if !ok {
		return nil
	}
	out := make([]PermissionConfig, 0, len(principal.grants))
	for _, grant := range principal.grants {
		out = append(out, PermissionConfig{
			Resource: grant.Resource,
			Actions:  append([]string(nil), grant.Actions...),
		})
	}
	return out
}

func (s *Server) issueToken(username string, now time.Time) (string, error) {
	if s == nil {
		return "", fmt.Errorf("manager server is nil")
	}
	if now.IsZero() {
		now = time.Now()
	}
	sessionEpoch, err := s.currentManagerSessionEpoch()
	if err != nil {
		return "", err
	}
	claims := managerClaims{
		Username:     username,
		SessionEpoch: sessionEpoch,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.auth.jwtIssuer,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(s.auth.jwtExpire)),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.auth.jwtSecret)
}

func (s *Server) requirePermission(resource, action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		username, err := s.authenticateRequest(c.Request.Header.Get("Authorization"))
		if err != nil {
			jsonError(c, http.StatusUnauthorized, "unauthorized", "unauthorized")
			return
		}
		if !s.auth.hasPermission(username, resource, action) {
			if resource == "cluster.backup" {
				jsonError(c, http.StatusForbidden, "permission_denied", "backup permission denied")
				return
			}
			jsonError(c, http.StatusForbidden, "forbidden", "forbidden")
			return
		}
		c.Set(managerUsernameContextKey, username)
		c.Next()
	}
}

func (s *Server) requireExplicitPermission(resource, action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		username, err := s.authenticateRequest(c.Request.Header.Get("Authorization"))
		if err != nil {
			jsonError(c, http.StatusUnauthorized, "unauthorized", "unauthorized")
			return
		}
		if !s.auth.hasExplicitPermission(username, resource, action) {
			jsonError(c, http.StatusForbidden, "forbidden", "forbidden")
			return
		}
		c.Set(managerUsernameContextKey, username)
		c.Next()
	}
}

func (s *Server) authenticateRequest(authorization string) (string, error) {
	tokenString, err := extractBearerToken(authorization)
	if err != nil {
		return "", err
	}
	claims, err := s.parseToken(tokenString)
	if err != nil {
		return "", err
	}
	if claims.Username == "" {
		return "", fmt.Errorf("username claim required")
	}
	if _, ok := s.auth.users[claims.Username]; !ok {
		return "", fmt.Errorf("unknown user")
	}
	sessionEpoch, err := s.currentManagerSessionEpoch()
	if err != nil {
		return "", err
	}
	if claims.SessionEpoch != sessionEpoch {
		return "", fmt.Errorf("manager session has been invalidated")
	}
	return claims.Username, nil
}

func extractBearerToken(authorization string) (string, error) {
	if authorization == "" {
		return "", errMissingBearerToken
	}
	parts := strings.SplitN(strings.TrimSpace(authorization), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
		return "", errMissingBearerToken
	}
	return strings.TrimSpace(parts[1]), nil
}

func (s *Server) parseToken(tokenString string) (*managerClaims, error) {
	if s == nil {
		return nil, fmt.Errorf("manager server is nil")
	}
	claims := &managerClaims{}
	options := []jwt.ParserOption{jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()})}
	if s.auth.jwtIssuer != "" {
		options = append(options, jwt.WithIssuer(s.auth.jwtIssuer))
	}
	token, err := jwt.ParseWithClaims(tokenString, claims, func(token *jwt.Token) (any, error) {
		return s.auth.jwtSecret, nil
	}, options...)
	if err != nil {
		return nil, err
	}
	if !token.Valid {
		return nil, fmt.Errorf("invalid token")
	}
	return claims, nil
}
