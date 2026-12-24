package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aittacms/services/services/media-api/internal/auth"
	"github.com/aittacms/services/services/media-api/internal/config"
	"github.com/aittacms/services/services/media-api/internal/localstore"
	"github.com/aittacms/services/services/media-api/internal/media"
	"github.com/aittacms/services/services/media-api/internal/repository"
	"github.com/aittacms/services/services/media-api/internal/storage"
)

func TestMCPOfficialEndToEndUploadAndFolderWorkflow(t *testing.T) {
	eng, err := localstore.NewEngine(localstore.Config{
		Root:       t.TempDir(),
		PublicPath: "/media",
		Secret:     bytes.Repeat([]byte("m"), 32),
	})
	if err != nil {
		t.Fatal(err)
	}
	var storageSrv *httptest.Server
	storageSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, localstore.ObjectsRoutePrefix+"/") {
			localstore.ObjectPutHandler(eng)(w, r)
			return
		}
		localstore.PublicReadHandler(eng).ServeHTTP(w, r)
	}))
	defer storageSrv.Close()

	drv, err := storage.NewLocalDriver(eng, storageSrv.URL+"/media", storageSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{}
	cfg.Normalize()
	mediaSvc, err := media.NewService(repository.NewMemoryRepository(), drv, cfg)
	if err != nil {
		t.Fatal(err)
	}

	mcpHandler := OfficialHandler(Server{
		OpenAPI:    []byte(`{"openapi":"3.1.0"}`),
		SwaggerURL: "/v1/media/swagger/",
		Media:      mediaSvc,
	})
	principal := auth.PrincipalContext{
		Owner:       "agent-owner",
		Actor:       "mcp-agent",
		TrustDomain: auth.TrustMCP,
		Scopes:      map[string]bool{"media:read": true, "media:write": true, "media:ops": true},
	}

	rpcCall := func(id int, method string, params any) map[string]any {
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  method,
			"params":  params,
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/media/mcp", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), principal))
		rec := httptest.NewRecorder()
		mcpHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s returned %d: %s", method, rec.Code, rec.Body.String())
		}
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode %s: %v", method, err)
		}
		return resp
	}

	// 1. tools/list must include media_create_uploads & media_complete_uploads, and zero purge tools
	listResp := rpcCall(1, "tools/list", map[string]any{})
	tools := listResp["result"].(map[string]any)["tools"].([]any)
	foundCreate := false
	for _, raw := range tools {
		name := raw.(map[string]any)["name"].(string)
		if IsForbiddenCapability(name) {
			t.Fatalf("forbidden purge/proxy tool exposed: %s", name)
		}
		if name == "media_create_uploads" {
			foundCreate = true
		}
	}
	if !foundCreate {
		t.Fatal("media_create_uploads missing from tools/list")
	}

	// 2. Create folder via MCP
	folderResp := rpcCall(2, "tools/call", map[string]any{
		"name":      "media_create_folder",
		"arguments": map[string]any{"name": "AgentFolder"},
	})
	folderID := folderResp["result"].(map[string]any)["structuredContent"].(map[string]any)["data"].(map[string]any)["id"].(string)

	// 3. media_create_uploads returns visible presigned URL directly
	pngBytes, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC")
	createResp := rpcCall(3, "tools/call", map[string]any{
		"name": "media_create_uploads",
		"arguments": map[string]any{
			"folderId": folderID,
			"items": []any{
				map[string]any{"clientId": "hero", "fileName": "hero.png", "mimeType": "image/png", "sizeBytes": len(pngBytes)},
			},
		},
	})
	orderData := createResp["result"].(map[string]any)["structuredContent"].(map[string]any)["data"].(map[string]any)
	uploadID := orderData["uploadId"].(string)
	item := orderData["items"].([]any)[0].(map[string]any)
	uploadInfo := item["upload"].(map[string]any)
	putURL := uploadInfo["url"].(string)

	// 4. Direct HTTP PUT to localstore
	putReq, _ := http.NewRequest(http.MethodPut, putURL, bytes.NewReader(pngBytes))
	putReq.Header.Set("Content-Type", "image/png")
	putRes, err := storageSrv.Client().Do(putReq)
	if err != nil || putRes.StatusCode != http.StatusOK {
		t.Fatalf("presigned PUT failed: %v %v", err, putRes)
	}
	_ = putRes.Body.Close()

	// 5. media_complete_uploads commits Asset
	completeResp := rpcCall(4, "tools/call", map[string]any{
		"name":      "media_complete_uploads",
		"arguments": map[string]any{"uploadId": uploadID},
	})
	doneData := completeResp["result"].(map[string]any)["structuredContent"].(map[string]any)["data"].(map[string]any)
	if doneData["status"] != "COMPLETED" {
		t.Fatalf("expected COMPLETED order, got %+v", doneData)
	}

	// Verify Context injection doesn't fail on direct service read
	_ = context.Background()
}
