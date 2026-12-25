package handler_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aittacms/apikit/apperror"
	"github.com/aittacms/apikit/tracing"
	"github.com/zeromicro/go-zero/rest"

	"github.com/aittacms/services/services/media-api/internal/access"
	"github.com/aittacms/services/services/media-api/internal/auth"
	"github.com/aittacms/services/services/media-api/internal/config"
	"github.com/aittacms/services/services/media-api/internal/handler"
	"github.com/aittacms/services/services/media-api/internal/localstore"
	requestlog "github.com/aittacms/services/services/media-api/internal/middleware"
	"github.com/aittacms/services/services/media-api/internal/repository"
	"github.com/aittacms/services/services/media-api/internal/svc"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func startTestHTTPServer(t *testing.T) (baseURL string, apiKey string, ctx *svc.ServiceContext) {
	t.Helper()
	apiKey = "test-handler-key-0123456789abcdef"
	port := freePort(t)
	cfg := config.Config{
		Name:     "media-api",
		Mode:     "test",
		Host:     "127.0.0.1",
		Port:     port,
		Timeout:  3000,
		MaxConns: 1000,
		MaxBytes: 1 << 20,
		Access: config.AccessConfig{
			ApiKey: apiKey,
		},
		CORS: config.CORSConfig{
			AllowedOrigins:   []string{"https://admin.example.com"},
			AllowCredentials: true,
		},
		Storage: config.StorageConfig{
			Provider: "local",
			Local: config.LocalStorageConfig{
				Root:       t.TempDir(),
				PublicPath: "/v1/media/files",
			},
		},
		Upload: config.UploadConfig{
			MaxFileSizeBytes:        10 << 20,
			CredentialTTLSeconds:    900,
			MultipartThresholdBytes: 100 << 10,
			MultipartPartSizeBytes:  64 << 10,
			MinPartSizeBytes:        64 << 10,
			TransferTimeoutSeconds:  60,
		},
		Formats: config.FormatConfig{
			Version: 1,
			Definitions: []config.FormatDefinition{
				{Name: "thumbnail", Width: 64, Height: 64, Fit: "cover", Quality: 85, Output: "png"},
			},
		},
		CustomFields: config.CustomFieldsConfig{
			Strict: false,
			Definitions: []config.CustomFieldDefinition{
				{Name: "license", Label: "License", Type: "enum", Values: []string{"cc0", "commercial"}},
			},
		},
	}
	cfg.Normalize()
	if err := cfg.Access.NormalizeCredential(); err != nil {
		t.Fatal(err)
	}
	pipeline, err := cfg.Access.Runtime()
	if err != nil {
		t.Fatal(err)
	}
	pipeline.PublicPrefixes = []string{localstore.ObjectsRoutePrefix, "/v1/media/files"}

	signingSeed := sha256.Sum256([]byte("media-api/localstore-signing/v1\x00" + cfg.Access.ApiKeySHA256))
	drv, eng, err := cfg.Storage.BuildDriver(signingSeed[:])
	if err != nil {
		t.Fatal(err)
	}
	svcCtx, err := svc.NewServiceContextWithRepo(cfg, pipeline, drv, eng, repository.NewMemoryRepository())
	if err != nil {
		t.Fatal(err)
	}
	svcCtx.StartWorkers()

	restConf := cfg.ToRestConf()
	restConf.Log.Stat = false
	server := rest.MustNewServer(
		restConf,
		rest.WithRouter(handler.NewCORSRouter(cfg.CORS.ToApikit())),
		rest.WithNotFoundHandler(handler.LocalStaticHandler(svcCtx)),
	)
	server.Use(rest.ToMiddleware(func(next http.Handler) http.Handler {
		return requestlog.WithRequestMetadata(
			tracing.NewMiddleware(requestlog.RequestObserver{})(
				apperror.RecoverWithObserver(requestlog.PanicObserver{})(
					svcCtx.Access.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						v := access.FromContext(r.Context())
						owner := ""
						if v.Owner != nil {
							owner = *v.Owner
						}
						trust := auth.TrustManagement
						if r.URL.Path == "/v1/media/mcp" {
							trust = auth.TrustMCP
						}
						next.ServeHTTP(w, r.WithContext(auth.ContextWithPrincipal(r.Context(), auth.PrincipalContext{
							Owner: owner, Actor: "test", TrustDomain: trust,
							Scopes: map[string]bool{"media:read": true, "media:write": true, "media:upload": true, "media:ops": true},
						})))
					})),
				),
			),
		)
	}))
	handler.RegisterHandlers(server, svcCtx)
	go server.Start()

	baseURL = fmt.Sprintf("http://127.0.0.1:%d", port)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(baseURL + "/v1/media/healthz")
		if err == nil && resp.StatusCode == http.StatusOK {
			_ = resp.Body.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	t.Cleanup(func() {
		server.Stop()
		_ = svcCtx.Close()
	})
	return baseURL, apiKey, svcCtx
}

func doJSON(t *testing.T, method, url, apiKey string, body any, extraHeaders map[string]string) (*http.Response, map[string]any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if apiKey != "" {
		req.Header.Set("X-Media-Key", apiKey)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var parsed map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &parsed)
	}
	return resp, parsed
}

func TestGoZeroServerFullTwoPlaneFlow(t *testing.T) {
	baseURL, apiKey, _ := startTestHTTPServer(t)

	// 1. Capabilities check
	resp, capBody := doJSON(t, http.MethodGet, baseURL+"/v1/media/capabilities", apiKey, nil, nil)
	if resp.StatusCode != http.StatusOK || capBody["data"].(map[string]any)["provider"] != "local" {
		t.Fatalf("capabilities failed: %d %+v", resp.StatusCode, capBody)
	}

	// 2. Auth gate on business route
	unauthResp, _ := doJSON(t, http.MethodGet, baseURL+"/v1/media/assets", "", nil, nil)
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without X-Media-Key, got %d", unauthResp.StatusCode)
	}

	// 3. Create Folder + non-empty delete protection
	fResp, fBody := doJSON(t, http.MethodPost, baseURL+"/v1/media/folders", apiKey, map[string]any{"name": "Campaign"}, nil)
	if fResp.StatusCode != http.StatusCreated {
		t.Fatalf("CreateFolder failed: %d %+v", fResp.StatusCode, fBody)
	}
	folderID := fBody["data"].(map[string]any)["id"].(string)

	// 4. Create 2-item UploadOrder -> upload 1st -> complete -> 200 OK PARTIAL -> upload 2nd -> complete -> 200 OK COMPLETED
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC")
	sum := sha256.Sum256(png)
	shaHex := hex.EncodeToString(sum[:])

	upResp, upBody := doJSON(t, http.MethodPost, baseURL+"/v1/media/uploads", apiKey, map[string]any{
		"folderId":     folderID,
		"tags":         []string{"banner"},
		"customFields": map[string]any{"license": "cc0"},
		"items": []any{
			map[string]any{"clientId": "a", "fileName": "a.png", "mimeType": "image/png", "sizeBytes": len(png), "checksumSha256": shaHex},
			map[string]any{"clientId": "b", "fileName": "b.png", "mimeType": "image/png", "sizeBytes": len(png), "visibility": "private"},
		},
	}, nil)
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("CreateUploads failed: %d %+v", upResp.StatusCode, upBody)
	}
	order := upBody["data"].(map[string]any)
	uploadID := order["uploadId"].(string)
	items := order["items"].([]any)
	item0 := items[0].(map[string]any)
	item1 := items[1].(map[string]any)

	// Upload item 0 directly to localstore (NO X-Media-Key!)
	item0URL := item0["upload"].(map[string]any)["url"].(string)
	if !strings.HasPrefix(item0URL, "/v1/media/objects/") {
		t.Fatalf("expected root-relative upload url under /v1/media/objects/, got %q", item0URL)
	}
	put0Req, _ := http.NewRequest(http.MethodPut, baseURL+item0URL, bytes.NewReader(png))
	put0Req.Header.Set("Content-Type", "image/png")
	put0Res, err := http.DefaultClient.Do(put0Req)
	if err != nil || put0Res.StatusCode != http.StatusOK {
		t.Fatalf("item 0 PUT failed: %v %v", err, put0Res)
	}
	_ = put0Res.Body.Close()

	// Complete -> 200 OK PARTIAL
	comp1Resp, comp1Body := doJSON(t, http.MethodPost, baseURL+"/v1/media/uploads/"+uploadID+"/complete", apiKey, map[string]any{}, nil)
	if comp1Resp.StatusCode != http.StatusOK || comp1Body["data"].(map[string]any)["status"] != "PARTIAL" {
		t.Fatalf("expected 200 PARTIAL, got %d %+v", comp1Resp.StatusCode, comp1Body)
	}

	// Upload item 1 (private) & complete
	item1URL := item1["upload"].(map[string]any)["url"].(string)
	if !strings.HasPrefix(item1URL, "/v1/media/objects/") {
		t.Fatalf("expected root-relative upload url under /v1/media/objects/, got %q", item1URL)
	}
	put1Req, _ := http.NewRequest(http.MethodPut, baseURL+item1URL, bytes.NewReader(png))
	put1Req.Header.Set("Content-Type", "image/png")
	put1Res, err := http.DefaultClient.Do(put1Req)
	if err != nil || put1Res.StatusCode != http.StatusOK {
		t.Fatalf("item 1 PUT failed: %v %v", err, put1Res)
	}
	_ = put1Res.Body.Close()

	comp2Resp, comp2Body := doJSON(t, http.MethodPost, baseURL+"/v1/media/uploads/"+uploadID+"/complete", apiKey, map[string]any{}, nil)
	if comp2Resp.StatusCode != http.StatusOK || comp2Body["data"].(map[string]any)["status"] != "COMPLETED" {
		t.Fatalf("expected 200 COMPLETED, got %d %+v", comp2Resp.StatusCode, comp2Body)
	}
	asset0 := comp2Body["data"].(map[string]any)["items"].([]any)[0].(map[string]any)["asset"].(map[string]any)
	asset1 := comp2Body["data"].(map[string]any)["items"].([]any)[1].(map[string]any)["asset"].(map[string]any)

	// 5. Public GET on asset 0 & private signed-url on asset 1
	pubGet, err := http.Get(baseURL + asset0["url"].(string))
	if err != nil || pubGet.StatusCode != http.StatusOK {
		t.Fatalf("public GET failed: %v %v", err, pubGet)
	}
	_ = pubGet.Body.Close()

	signedResp, signedBody := doJSON(t, http.MethodPost, baseURL+"/v1/media/assets/"+asset1["id"].(string)+"/signed-url", apiKey, map[string]any{"ttlSeconds": 120}, nil)
	if signedResp.StatusCode != http.StatusOK {
		t.Fatalf("signed-url failed: %d", signedResp.StatusCode)
	}
	privGet, err := http.Get(baseURL + signedBody["data"].(map[string]any)["url"].(string))
	if err != nil || privGet.StatusCode != http.StatusOK {
		t.Fatalf("signed private GET failed: %v %v", err, privGet)
	}
	_ = privGet.Body.Close()

	// 6. Folder non-empty delete returns 409 FOLDER_NOT_EMPTY
	delFolderResp, delFolderBody := doJSON(t, http.MethodDelete, baseURL+"/v1/media/folders/"+folderID, apiKey, nil, nil)
	if delFolderResp.StatusCode != http.StatusConflict || delFolderBody["code"] != apperror.CodeFolderNotEmpty {
		t.Fatalf("expected 409 FOLDER_NOT_EMPTY, got %d %+v", delFolderResp.StatusCode, delFolderBody)
	}

	// 7. Patch Asset If-Match stale -> 412; valid -> 200
	staleResp, _ := doJSON(t, http.MethodPatch, baseURL+"/v1/media/assets/"+asset0["id"].(string), apiKey, map[string]any{"alt": "new"}, map[string]string{"If-Match": "99"})
	if staleResp.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 on stale If-Match, got %d", staleResp.StatusCode)
	}
	patchResp, _ := doJSON(t, http.MethodPatch, baseURL+"/v1/media/assets/"+asset0["id"].(string), apiKey, map[string]any{"alt": "new"}, map[string]string{"If-Match": `"1"`})
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid If-Match, got %d", patchResp.StatusCode)
	}

	// 8. ListAssets with checksumSha256 and customFilter
	listResp, listBody := doJSON(t, http.MethodGet, baseURL+"/v1/media/assets?checksumSha256="+shaHex+`&customFilter=%7B%22license%22%3A%22cc0%22%7D`, apiKey, nil, nil)
	if listResp.StatusCode != http.StatusOK || len(listBody["data"].(map[string]any)["items"].([]any)) != 2 {
		t.Fatalf("filtered ListAssets failed: %d %+v", listResp.StatusCode, listBody)
	}
	_ = context.Background()
}

func TestSingleRoutePrefixAndCORSIntegration(t *testing.T) {
	baseURL, apiKey, svcCtx := startTestHTTPServer(t)

	// Single route-prefix invariant: all public prefixes stay under /v1/media/.
	for _, prefix := range svcCtx.Access.PublicPrefixes {
		if !strings.HasPrefix(prefix, "/v1/media/") {
			t.Fatalf("public prefix %q must stay under /v1/media/", prefix)
		}
	}
	if !strings.HasPrefix(localstore.ObjectsRoutePrefix, "/v1/media/") {
		t.Fatalf("ObjectsRoutePrefix %q must stay under /v1/media/", localstore.ObjectsRoutePrefix)
	}
	if !strings.HasPrefix(svcCtx.LocalEngine.PublicPath(), "/v1/media/") {
		t.Fatalf("LocalEngine.PublicPath %q must stay under /v1/media/", svcCtx.LocalEngine.PublicPath())
	}

	// Preflight on control plane (must return 204, NOT 401/405).
	preReq, _ := http.NewRequest(http.MethodOptions, baseURL+"/v1/media/uploads", nil)
	preReq.Header.Set("Origin", "https://admin.example.com")
	preReq.Header.Set("Access-Control-Request-Method", http.MethodPost)
	preReq.Header.Set("Access-Control-Request-Headers", "X-Media-Key, Content-Type")
	preResp, err := http.DefaultClient.Do(preReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = preResp.Body.Close()
	if preResp.StatusCode != http.StatusNoContent {
		t.Fatalf("preflight /v1/media/uploads status = %d, want 204", preResp.StatusCode)
	}
	if got := preResp.Header.Get("Access-Control-Allow-Origin"); got != "https://admin.example.com" {
		t.Fatalf("ACAO = %q", got)
	}
	if !strings.Contains(preResp.Header.Get("Access-Control-Allow-Headers"), "X-Media-Key") {
		t.Fatalf("Allow-Headers missing X-Media-Key: %q", preResp.Header.Get("Access-Control-Allow-Headers"))
	}
	if !slices.Contains(preResp.Header.Values("Vary"), "Origin") {
		t.Fatalf("Vary missing Origin: %v", preResp.Header.Values("Vary"))
	}

	// Preflight on local upload data plane.
	objPreReq, _ := http.NewRequest(http.MethodOptions, baseURL+"/v1/media/objects/uploads/test.png", nil)
	objPreReq.Header.Set("Origin", "https://admin.example.com")
	objPreReq.Header.Set("Access-Control-Request-Method", http.MethodPut)
	objPreResp, err := http.DefaultClient.Do(objPreReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = objPreResp.Body.Close()
	if objPreResp.StatusCode != http.StatusNoContent || objPreResp.Header.Get("Access-Control-Allow-Origin") != "https://admin.example.com" {
		t.Fatalf("preflight /v1/media/objects failed: status=%d acao=%q", objPreResp.StatusCode, objPreResp.Header.Get("Access-Control-Allow-Origin"))
	}

	// Regular GET on local static path (unmatched route -> LocalStaticHandler) still carries CORS headers.
	fileReq, _ := http.NewRequest(http.MethodGet, baseURL+"/v1/media/files/uploads/missing.png", nil)
	fileReq.Header.Set("Origin", "https://admin.example.com")
	fileResp, err := http.DefaultClient.Do(fileReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = fileResp.Body.Close()
	if fileResp.Header.Get("Access-Control-Allow-Origin") != "https://admin.example.com" {
		t.Fatalf("static handler missing ACAO: %q", fileResp.Header.Get("Access-Control-Allow-Origin"))
	}

	// Regular API response exposes canonical protocol headers.
	apiResp, _ := doJSON(t, http.MethodGet, baseURL+"/v1/media/capabilities", apiKey, nil, map[string]string{
		"Origin": "https://admin.example.com",
	})
	if apiResp.StatusCode != http.StatusOK {
		t.Fatalf("capabilities status = %d", apiResp.StatusCode)
	}
	if got := apiResp.Header.Get("Access-Control-Expose-Headers"); got != "X-Trace-ID, Location, ETag, Retry-After" {
		t.Fatalf("Expose-Headers = %q", got)
	}
}
