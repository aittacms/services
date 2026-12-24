package access

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/aittacms/services/pkg/apikit/apperror"
	"github.com/aittacms/services/pkg/apikit/tracing"
)

var (
	ErrInvalidAPIKey   = errors.New("invalid media api key")
	ErrHookUnavailable = errors.New("context hook unavailable")
	ErrHookDenied      = errors.New("context hook denied")
)

// APIKeyVerifier stores only the configured digest. It never retains the raw key.
type APIKeyVerifier struct{ digest [sha256.Size]byte }

func NewAPIKeyVerifier(encoded string) (APIKeyVerifier, error) {
	s := strings.TrimSpace(encoded)
	if len(s) != sha256.Size*2 {
		return APIKeyVerifier{}, fmt.Errorf("api key sha256 must be 64 hex characters")
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return APIKeyVerifier{}, fmt.Errorf("api key sha256: %w", err)
	}
	var d [sha256.Size]byte
	copy(d[:], b)
	return APIKeyVerifier{digest: d}, nil
}

// VerifyHeader enforces exactly one non-empty X-Media-Key value.
func (v APIKeyVerifier) VerifyHeader(h http.Header) bool {
	values := h.Values("X-Media-Key")
	if len(values) != 1 || values[0] == "" {
		return false
	}
	raw := []byte(values[0])
	sum := sha256.Sum256(raw)
	return subtle.ConstantTimeCompare(sum[:], v.digest[:]) == 1
}

type Context struct {
	Owner        *string `json:"owner,omitempty"`
	WorkspaceID  *string `json:"workspaceId,omitempty"`
	TenantID     *string `json:"tenantId,omitempty"`
	Actor        *string `json:"actor,omitempty"`
	BusinessType *string `json:"businessType,omitempty"`
	BusinessID   *string `json:"businessId,omitempty"`
}
type Request struct {
	RequestID        string   `json:"requestId"`
	Transport        string   `json:"transport"`
	Action           string   `json:"action"`
	UserCredential   string   `json:"userCredential,omitempty"`
	RequestedContext *Context `json:"requestedContext,omitempty"`
	ResourceID       string   `json:"resourceId,omitempty"`
}
type Decision string

const (
	Resolved Decision = "RESOLVED"
	Abstain  Decision = "ABSTAIN"
	Deny     Decision = "DENY"
)

type Response struct {
	Decision   Decision `json:"decision"`
	Context    *Context `json:"context,omitempty"`
	ReasonCode string   `json:"reasonCode,omitempty"`
}

type ContextHook interface {
	ResolveContext(ctx context.Context, req Request) (Response, error)
}

type runtimeContextKey struct{}

func WithContext(ctx context.Context, value Context) context.Context {
	return context.WithValue(ctx, runtimeContextKey{}, value)
}

func FromContext(ctx context.Context) Context {
	value, _ := ctx.Value(runtimeContextKey{}).(Context)
	return value
}

type Pipeline struct {
	Verifier       APIKeyVerifier
	Hook           ContextHook
	Defaults       Context
	MaxInspectBody int64
	PublicPrefixes []string
}

func (p Pipeline) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isPublicPath(r.URL.Path) || hasPublicPrefix(r.URL.Path, p.PublicPrefixes) {
			next.ServeHTTP(w, r)
			return
		}
		if !p.Verifier.VerifyHeader(r.Header) {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeUnauthenticated, nil))
			return
		}
		requested, err := inspectRequestedContext(w, r, p.MaxInspectBody)
		if err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		resolved := mergeContext(nil, requested, p.Defaults)
		if p.Hook != nil {
			result, hookErr := p.Hook.ResolveContext(r.Context(), Request{
				RequestID: traceID(r.Context()), Transport: transport(r.URL.Path), Action: actionFor(r.Method, r.URL.Path),
				UserCredential: r.Header.Get("Authorization"), RequestedContext: requested, ResourceID: resourceID(r.URL.Path),
			})
			if errors.Is(hookErr, ErrHookDenied) {
				apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeContextHookDenied, nil))
				return
			}
			if hookErr != nil {
				apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeContextHookUnavailable, nil))
				return
			}
			if result.Decision == Resolved {
				resolved = mergeContext(valueOrEmpty(result.Context), requested, p.Defaults)
			}
		}
		next.ServeHTTP(w, r.WithContext(WithContext(r.Context(), resolved)))
	})
}

func hasPublicPrefix(path string, prefixes []string) bool {
	for _, prefix := range prefixes {
		prefix = strings.TrimRight(strings.TrimSpace(prefix), "/")
		if prefix != "" && prefix != "/" && (path == prefix || strings.HasPrefix(path, prefix+"/")) {
			return true
		}
	}
	return false
}

func isPublicPath(path string) bool {
	return path == "/v1/media/healthz" || path == "/v1/media/openapi.json" || strings.HasPrefix(path, "/v1/media/swagger/")
}

func inspectRequestedContext(w http.ResponseWriter, r *http.Request, limit int64) (*Context, error) {
	if r.Body == nil || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return nil, nil
	}
	if limit <= 0 {
		limit = 1 << 20
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, ErrHookUnavailable
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var envelope struct {
		Context *Context `json:"context"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	return envelope.Context, nil
}

func mergeContext(first *Context, second *Context, defaults Context) Context {
	result := normalizeContext(defaults)
	for _, source := range []*Context{second, first} {
		if source == nil {
			continue
		}
		if source.Owner != nil {
			result.Owner = source.Owner
		}
		if source.WorkspaceID != nil {
			result.WorkspaceID = source.WorkspaceID
		}
		if source.TenantID != nil {
			result.TenantID = source.TenantID
		}
		if source.Actor != nil {
			result.Actor = source.Actor
		}
		if source.BusinessType != nil {
			result.BusinessType = source.BusinessType
		}
		if source.BusinessID != nil {
			result.BusinessID = source.BusinessID
		}
	}
	return normalizeContext(result)
}

func normalizeContext(value Context) Context {
	for _, field := range []**string{&value.Owner, &value.WorkspaceID, &value.TenantID, &value.Actor, &value.BusinessType, &value.BusinessID} {
		if *field != nil && strings.TrimSpace(**field) == "" {
			*field = nil
		}
	}
	return value
}

func valueOrEmpty(value *Context) *Context {
	if value == nil {
		return &Context{}
	}
	return value
}
func transport(path string) string {
	if path == "/v1/media/mcp" {
		return "mcp"
	}
	return "http"
}
func traceID(ctx context.Context) string { return tracing.TraceID(ctx) }

func actionFor(method, path string) string {
	base := strings.TrimPrefix(path, "/v1/media/")
	if base == "mcp" {
		return "mcp.request"
	}
	resource := strings.Split(base, "/")[0]
	verb := strings.ToLower(method)
	return "media." + resource + "." + verb
}

func resourceID(path string) string {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(path, "/v1/media/"), "/"), "/")
	if len(parts) >= 2 && parts[1] != "tree" && parts[1] != "assets" && parts[1] != "folders" {
		return parts[1]
	}
	if len(parts) >= 3 && parts[0] == "trash" {
		return parts[2]
	}
	return ""
}
