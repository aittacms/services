package access

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type hookFunc func(context.Context, Request) (Response, error)

func (f hookFunc) ResolveContext(ctx context.Context, req Request) (Response, error) {
	return f(ctx, req)
}

func TestAPIKeyVerifierStrictWire(t *testing.T) {
	raw := "standalone-secret"
	digest := sha256.Sum256([]byte(raw))
	verifier, err := NewAPIKeyVerifier(hex.EncodeToString(digest[:]))
	if err != nil {
		t.Fatal(err)
	}
	for name, values := range map[string][]string{
		"missing": nil, "empty": {""}, "wrong": {"wrong"}, "comma": {raw + ",other"}, "whitespace": {" " + raw}, "duplicate": {raw, raw},
	} {
		t.Run(name, func(t *testing.T) {
			header := http.Header{}
			for _, value := range values {
				header.Add("X-Media-Key", value)
			}
			if verifier.VerifyHeader(header) {
				t.Fatal("invalid wire accepted")
			}
		})
	}
	header := http.Header{"X-Media-Key": []string{raw}}
	if !verifier.VerifyHeader(header) {
		t.Fatal("valid key rejected")
	}
}

func TestPipelinePrecedenceAndHookFailure(t *testing.T) {
	raw := "standalone-secret"
	digest := sha256.Sum256([]byte(raw))
	verifier, _ := NewAPIKeyVerifier(hex.EncodeToString(digest[:]))
	value := func(s string) *string { return &s }
	calls := 0
	pipeline := Pipeline{Verifier: verifier, Defaults: Context{Owner: value("default")}, Hook: hookFunc(func(_ context.Context, req Request) (Response, error) {
		calls++
		if req.UserCredential != "Bearer user-token" {
			t.Fatalf("credential=%q", req.UserCredential)
		}
		return Response{Decision: Resolved, Context: &Context{WorkspaceID: value("hook")}}, nil
	})}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := FromContext(r.Context())
		if got.Owner == nil || *got.Owner != "request" || got.WorkspaceID == nil || *got.WorkspaceID != "hook" {
			t.Fatalf("context=%+v", got)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/media/folders", strings.NewReader(`{"context":{"owner":"request"}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Media-Key", raw)
	req.Header.Set("Authorization", "Bearer user-token")
	recorder := httptest.NewRecorder()
	pipeline.Middleware(next).ServeHTTP(recorder, req)
	if recorder.Code != http.StatusNoContent || calls != 1 {
		t.Fatalf("status=%d calls=%d", recorder.Code, calls)
	}

	pipeline.Hook = hookFunc(func(context.Context, Request) (Response, error) { return Response{}, ErrHookUnavailable })
	req = httptest.NewRequest(http.MethodPost, "/v1/media/folders", strings.NewReader(`{"name":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Media-Key", raw)
	recorder = httptest.NewRecorder()
	pipeline.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("side effect boundary entered") })).ServeHTTP(recorder, req)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d", recorder.Code)
	}
}
