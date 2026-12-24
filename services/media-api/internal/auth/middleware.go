package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/aittacms/services/pkg/apikit/apperror"
)

const (
	TrustManagement = "management"
	TrustOps        = "ops"
	TrustUpload     = "upload"
	TrustMCP        = "mcp"
)

type PrincipalContext struct {
	// These fields are an application context compatibility DTO. In standalone
	// mode they are optional association/audit values, never authentication or
	// tenant-isolation inputs. The AccessPipeline is the only request boundary.
	Owner        string          `json:"owner,omitempty"`
	WorkspaceID  string          `json:"workspaceId,omitempty"`
	TenantID     string          `json:"tenantId,omitempty"`
	Actor        string          `json:"actor,omitempty"`
	BusinessType string          `json:"businessType,omitempty"`
	BusinessID   string          `json:"businessId,omitempty"`
	TrustDomain  string          `json:"trustDomain,omitempty"`
	Scopes       map[string]bool `json:"scopes,omitempty"`
}

// Principal is retained as a source-compatible alias while handlers migrate to
// the explicit PrincipalContext name.
type Principal = PrincipalContext

func (p PrincipalContext) HasScope(scope string) bool { return p.Scopes[scope] }

type Credential struct {
	Owner  string   `yaml:"Owner" json:"owner"`
	Actor  string   `yaml:"Actor" json:"actor"`
	Scopes []string `yaml:"Scopes" json:"scopes"`
}

type Config struct {
	Issuer             string
	JWTSecret          string
	ManagementAudience string
	UploadAudience     string
	MCPAudience        string
	ManagementKeys     map[string]Credential
	OpsKeys            map[string]Credential
	UploadKeys         map[string]Credential
	MCPKeys            map[string]Credential
}

type ctxKey struct{}

func ContextWithPrincipal(ctx context.Context, principal PrincipalContext) context.Context {
	return context.WithValue(ctx, ctxKey{}, principal)
}

func PrincipalFromContext(ctx context.Context) (PrincipalContext, bool) {
	p, ok := ctx.Value(ctxKey{}).(PrincipalContext)
	return p, ok
}

func RequirePrincipal(ctx context.Context) (PrincipalContext, error) {
	principal, ok := PrincipalFromContext(ctx)
	if !ok {
		return PrincipalContext{}, apperror.New(apperror.CodeUnauthenticated, nil)
	}
	return principal, nil
}

func HashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func Middleware(c Config) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			policy := policyFor(r.Method, r.URL.Path)
			if policy.public {
				next.ServeHTTP(w, r)
				return
			}

			raw, present := bearer(r.Header.Get("Authorization"))
			if !present {
				apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeUnauthenticated, nil))
				return
			}
			principal, ok := authenticate(c, raw)
			if !ok {
				apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeUnauthenticated, nil))
				return
			}
			if !policy.allows(principal) {
				apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeForbidden, nil))
				return
			}
			if principal.TrustDomain == TrustMCP {
				delete(principal.Scopes, "media:purge")
			}
			next.ServeHTTP(w, r.WithContext(ContextWithPrincipal(r.Context(), principal)))
		})
	}
}

type routePolicy struct {
	public       bool
	ops          bool
	trustDomains map[string]bool
	scope        string
}

func (p routePolicy) allows(principal PrincipalContext) bool {
	if !p.trustDomains[principal.TrustDomain] {
		return false
	}
	return p.scope == "" || principal.HasScope(p.scope)
}

func policyFor(method, path string) routePolicy {
	if path == "/v1/media/healthz" || path == "/v1/media/openapi.json" || strings.HasPrefix(path, "/v1/media/swagger") {
		return routePolicy{public: true}
	}
	if path == "/v1/media/readyz" || path == "/v1/media/metrics" {
		return routePolicy{ops: true, trustDomains: map[string]bool{TrustOps: true}, scope: "media:ops"}
	}
	if path == "/v1/media/mcp" {
		return routePolicy{trustDomains: map[string]bool{TrustMCP: true}, scope: "media:read"}
	}
	if method == http.MethodPost && path == "/v1/media/assets" {
		return routePolicy{trustDomains: map[string]bool{TrustUpload: true}, scope: "media:upload"}
	}
	if method == http.MethodPost && path == "/v1/media/trash-purges" || method == http.MethodDelete && (strings.HasPrefix(path, "/v1/media/trash/assets/") || strings.HasPrefix(path, "/v1/media/trash/folders/")) {
		return routePolicy{trustDomains: map[string]bool{TrustManagement: true}, scope: "media:purge"}
	}
	scope := "media:read"
	if method != http.MethodGet && method != http.MethodHead {
		scope = "media:write"
	}
	return routePolicy{trustDomains: map[string]bool{TrustManagement: true}, scope: scope}
}

func bearer(header string) (string, bool) {
	parts := strings.Fields(strings.TrimSpace(header))
	returnValue := ""
	if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
		returnValue = parts[1]
	}
	return returnValue, returnValue != ""
}

func authenticate(c Config, raw string) (PrincipalContext, bool) {
	if strings.Count(raw, ".") == 2 && c.JWTSecret != "" {
		return authenticateJWT(c, raw)
	}
	digest := HashKey(raw)
	for _, entry := range []struct {
		domain string
		keys   map[string]Credential
	}{{TrustManagement, c.ManagementKeys}, {TrustOps, c.OpsKeys}, {TrustUpload, c.UploadKeys}, {TrustMCP, c.MCPKeys}} {
		credential, ok := entry.keys[digest]
		if ok {
			return principalFromCredential(credential, entry.domain), true
		}
	}
	return PrincipalContext{}, false
}

func principalFromCredential(credential Credential, domain string) PrincipalContext {
	scopes := make(map[string]bool, len(credential.Scopes))
	for _, scope := range credential.Scopes {
		scopes[strings.TrimSpace(scope)] = true
	}
	return PrincipalContext{Owner: credential.Owner, Actor: credential.Actor, TrustDomain: domain, Scopes: scopes}
}

type jwtClaims struct {
	Issuer   string      `json:"iss"`
	Audience interface{} `json:"aud"`
	Expires  int64       `json:"exp"`
	Type     string      `json:"typ"`
	Owner    string      `json:"owner"`
	Actor    string      `json:"actor"`
	Scope    string      `json:"scope"`
}

func authenticateJWT(c Config, raw string) (PrincipalContext, bool) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return PrincipalContext{}, false
	}
	mac := hmac.New(sha256.New, []byte(c.JWTSecret))
	_, _ = mac.Write([]byte(parts[0] + "." + parts[1]))
	want := mac.Sum(nil)
	got, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(got, want) {
		return PrincipalContext{}, false
	}
	header, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || !strings.Contains(string(header), `"alg":"HS256"`) {
		return PrincipalContext{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return PrincipalContext{}, false
	}
	var claims jwtClaims
	if json.Unmarshal(payload, &claims) != nil || claims.Issuer != c.Issuer || claims.Expires <= time.Now().Unix() || claims.Owner == "" || claims.Actor == "" {
		return PrincipalContext{}, false
	}
	domain, audience := claims.Type, ""
	switch domain {
	case TrustManagement:
		audience = c.ManagementAudience
	case TrustUpload:
		audience = c.UploadAudience
	case TrustMCP:
		audience = c.MCPAudience
	default:
		return PrincipalContext{}, false
	}
	if audience == "" || !hasAudience(claims.Audience, audience) {
		return PrincipalContext{}, false
	}
	return principalFromCredential(Credential{Owner: claims.Owner, Actor: claims.Actor, Scopes: strings.Fields(claims.Scope)}, domain), true
}

func hasAudience(raw interface{}, expected string) bool {
	switch value := raw.(type) {
	case string:
		return value == expected
	case []interface{}:
		for _, candidate := range value {
			if candidate == expected {
				return true
			}
		}
	}
	return false
}

var ErrInvalidConfiguration = errors.New("auth configuration is incomplete")

func ValidateConfig(c Config) error {
	if len(c.ManagementKeys) == 0 && c.JWTSecret == "" {
		return ErrInvalidConfiguration
	}
	if len(c.OpsKeys) == 0 {
		return ErrInvalidConfiguration
	}
	if len(c.MCPKeys) == 0 && (c.JWTSecret == "" || c.MCPAudience == "") {
		return ErrInvalidConfiguration
	}
	return nil
}
