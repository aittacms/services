package docs_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPublishedOpenAPIMatchesRuntimeSource(t *testing.T) {
	t.Parallel()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	docsDir := filepath.Dir(thisFile)
	published := loadJSON(t, filepath.Join(docsDir, "media-api.json"))
	runtimeDoc := loadJSON(t, filepath.Join(docsDir, "..", "internal", "handler", "openapi.json"))
	if string(published) != string(runtimeDoc) {
		t.Fatal("docs/media-api.json diverges from the embedded runtime OpenAPI source")
	}

	var document struct {
		OpenAPI    string                    `json:"openapi"`
		Security   []map[string]any          `json:"security"`
		Paths      map[string]map[string]any `json:"paths"`
		Components struct {
			SecuritySchemes map[string]map[string]any `json:"securitySchemes"`
			Schemas         map[string]map[string]any `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(published, &document); err != nil {
		t.Fatal(err)
	}
	if document.OpenAPI != "3.1.0" {
		t.Fatalf("expected OpenAPI 3.1.0, got %q", document.OpenAPI)
	}
	for path := range document.Paths {
		if !strings.HasPrefix(path, "/v1/media") {
			t.Errorf("non-media control-plane path published: %s", path)
		}
	}
	for _, requiredPath := range []string{
		"/v1/media/capabilities",
		"/v1/media/uploads",
		"/v1/media/uploads/{uploadId}/parts",
		"/v1/media/uploads/{uploadId}/complete",
		"/v1/media/uploads/{uploadId}",
		"/v1/media/assets",
		"/v1/media/assets/{assetId}",
		"/v1/media/assets/{assetId}/signed-url",
		"/v1/media/folders",
		"/v1/media/folders/tree",
		"/v1/media/folders/{folderId}",
	} {
		if _, ok := document.Paths[requiredPath]; !ok {
			t.Fatalf("required path missing: %s", requiredPath)
		}
	}
	for _, forbiddenPath := range []string{
		"/v1/media/uploads/complete",
		"/v1/media/uploads/{uploadId}/content",
	} {
		if _, bad := document.Paths[forbiddenPath]; bad {
			t.Fatalf("legacy/forbidden path published: %s", forbiddenPath)
		}
	}
	if _, hasPostAssets := document.Paths["/v1/media/assets"]["post"]; hasPostAssets {
		t.Fatal("POST /v1/media/assets multipart proxy must not be published")
	}
	mediaKey := document.Components.SecuritySchemes["mediaKey"]
	if mediaKey["type"] != "apiKey" || mediaKey["in"] != "header" || mediaKey["name"] != "X-Media-Key" {
		t.Fatalf("standalone X-Media-Key security scheme invalid: %#v", mediaKey)
	}
}

func loadJSON(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return canonical
}
