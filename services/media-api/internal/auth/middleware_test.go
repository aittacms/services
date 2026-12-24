package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMiddlewareFailsClosedAndKeepsHealthAnonymous(t *testing.T) {
	middleware := Middleware(Config{})
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })

	for _, tc := range []struct {
		path string
		want int
	}{
		{path: "/v1/media/healthz", want: http.StatusNoContent},
		{path: "/v1/media/assets/asset-1", want: http.StatusUnauthorized},
		{path: "/v1/media/mcp", want: http.StatusUnauthorized},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		res := httptest.NewRecorder()
		middleware(next).ServeHTTP(res, req)
		if res.Code != tc.want {
			t.Fatalf("%s status=%d want=%d body=%s", tc.path, res.Code, tc.want, res.Body.String())
		}
	}
}

func TestCredentialTrustDomainsScopesAndOwnerHeaderIsolation(t *testing.T) {
	cfg := Config{
		ManagementKeys: map[string]Credential{HashKey("management-secret"): {Owner: "owner-a", Actor: "service:a", Scopes: []string{"media:read"}}},
		OpsKeys:        map[string]Credential{HashKey("ops-secret"): {Owner: "ops", Actor: "service:ops", Scopes: []string{"media:ops"}}},
		UploadKeys:     map[string]Credential{HashKey("upload-secret"): {Owner: "owner-a", Actor: "upload:req-1", Scopes: []string{"media:upload"}}},
		MCPKeys:        map[string]Credential{HashKey("mcp-secret"): {Owner: "owner-a", Actor: "agent:a", Scopes: []string{"media:read", "media:purge"}}},
	}
	middleware := Middleware(cfg)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, ok := PrincipalFromContext(r.Context())
		if !ok {
			t.Fatal("principal missing")
		}
		_ = json.NewEncoder(w).Encode(principal)
	})

	request := func(method, path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Owner", "owner-b")
		res := httptest.NewRecorder()
		middleware(next).ServeHTTP(res, req)
		return res
	}

	management := request(http.MethodGet, "/v1/media/assets/asset-1", "management-secret")
	if management.Code != http.StatusOK {
		t.Fatalf("management status=%d body=%s", management.Code, management.Body.String())
	}
	var principal PrincipalContext
	if err := json.Unmarshal(management.Body.Bytes(), &principal); err != nil {
		t.Fatal(err)
	}
	if principal.Owner != "owner-a" || principal.TrustDomain != TrustManagement {
		t.Fatalf("principal was overridden or misclassified: %+v", principal)
	}

	if got := request(http.MethodPost, "/v1/media/assets/asset-1/signed-url", "management-secret").Code; got != http.StatusForbidden {
		t.Fatalf("missing write scope status=%d want=403", got)
	}
	if got := request(http.MethodPost, "/v1/media/mcp", "management-secret").Code; got != http.StatusForbidden {
		t.Fatalf("management credential on MCP status=%d want=403", got)
	}
	if got := request(http.MethodGet, "/v1/media/assets/asset-1", "upload-secret").Code; got != http.StatusForbidden {
		t.Fatalf("upload credential on management status=%d want=403", got)
	}
	if got := request(http.MethodGet, "/v1/media/readyz", "ops-secret").Code; got != http.StatusOK {
		t.Fatalf("ops readyz status=%d want=200", got)
	}

	mcp := request(http.MethodPost, "/v1/media/mcp", "mcp-secret")
	if mcp.Code != http.StatusOK {
		t.Fatalf("MCP status=%d body=%s", mcp.Code, mcp.Body.String())
	}
	if err := json.Unmarshal(mcp.Body.Bytes(), &principal); err != nil {
		t.Fatal(err)
	}
	if principal.HasScope("media:purge") {
		t.Fatalf("MCP principal retained forbidden purge scope: %+v", principal)
	}
}
