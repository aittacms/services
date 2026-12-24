package middleware

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aittacms/services/pkg/apikit/apperror"
	"github.com/aittacms/services/pkg/apikit/tracing"
	"github.com/zeromicro/go-zero/core/logx"
)

func TestRequestObserverLogsFailureWithoutCredentialsOrBodies(t *testing.T) {
	var output bytes.Buffer
	restoreLogWriter(t, &output)

	const (
		apiKey      = "MEDIA_KEY_CANARY"
		uploadToken = "UPLOAD_TOKEN_CANARY"
		bearer      = "BEARER_CANARY"
		cause       = "DATABASE_SECRET_CANARY"
	)
	handler := WithRequestMetadata(
		tracing.NewMiddleware(RequestObserver{})(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			apperror.WriteError(request.Context(), writer,
				apperror.New(apperror.CodeMediaAssetSaveFailed, errors.New(cause)))
		})),
	)

	request := httptest.NewRequest(http.MethodPost,
		"/v1/media/assets/019fdfe7-2239-7eb3-87e4-ea6eaea07356?token=QUERY_CANARY",
		strings.NewReader("BODY_CANARY"))
	request.Header.Set("X-Media-Key", apiKey)
	request.Header.Set("X-Media-Upload-Token", uploadToken)
	request.Header.Set("Authorization", "Bearer "+bearer)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d", response.Code)
	}
	logged := output.String()
	for _, secret := range []string{apiKey, uploadToken, bearer, cause, "QUERY_CANARY", "BODY_CANARY"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("log leaked %q: %s", secret, logged)
		}
	}
	for _, expected := range []string{
		`"event.name":"http.server.request.completed"`,
		`"http.request.method":"POST"`,
		`"http.route":"/v1/media/assets/:assetId"`,
		`"http.response.status_code":500`,
		`"app.error.code":"MEDIA_ASSET_SAVE_FAILED"`,
		`"trace_id":`,
	} {
		if !strings.Contains(logged, expected) {
			t.Fatalf("log missing %s: %s", expected, logged)
		}
	}
}

func TestRecoveredPanicLogsTypeButNotValue(t *testing.T) {
	var output bytes.Buffer
	restoreLogWriter(t, &output)

	handler := WithRequestMetadata(
		tracing.NewMiddleware(RequestObserver{})(
			apperror.RecoverWithObserver(PanicObserver{})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				panic("PANIC_SECRET_CANARY")
			})),
		),
	)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/media/uploads/upload-id", nil))

	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d", response.Code)
	}
	logged := output.String()
	if strings.Contains(logged, "PANIC_SECRET_CANARY") {
		t.Fatalf("panic value leaked: %s", logged)
	}
	for _, expected := range []string{
		`"event.name":"http.server.panic.recovered"`,
		`"panic.type":"string"`,
		`"http.route":"/v1/media/uploads/:uploadId"`,
		`"app.error.code":"COMMON_INTERNAL_ERROR"`,
	} {
		if !strings.Contains(logged, expected) {
			t.Fatalf("log missing %s: %s", expected, logged)
		}
	}
}

func TestRouteTemplateUsesStableRouteNames(t *testing.T) {
	tests := map[string]string{
		"/v1/media/healthz":                                           "/v1/media/healthz",
		"/v1/media/folders/tree":                                      "/v1/media/folders/tree",
		"/v1/media/folders/folder-1":                                  "/v1/media/folders/:folderId",
		"/v1/media/assets/asset-1/formats/thumbnail":                  "/v1/media/assets/:assetId/formats/:formatName",
		"/v1/media/trash/assets/asset-1/restorations":                 "/v1/media/trash/assets/:assetId/restorations",
		"/v1/media/trash/folders/folder-1/restorations":               "/v1/media/trash/folders/:folderId/restorations",
		"/v1/media/operations/019fdfe7-2239-7eb3-87e4-ea6eaea07356":   "/v1/media/operations/:operationId",
		"/not-media/v1/media/assets/019fdfe7-2239-7eb3-87e4-ea6eaea0": "unmatched",
	}
	for path, want := range tests {
		if got := routeTemplate(path); got != want {
			t.Errorf("routeTemplate(%q)=%q want %q", path, got, want)
		}
	}
}

func restoreLogWriter(t *testing.T, output *bytes.Buffer) {
	t.Helper()
	previous := logx.Reset()
	logx.SetWriter(logx.NewWriter(output))
	t.Cleanup(func() {
		_ = logx.Reset()
		if previous != nil {
			logx.SetWriter(previous)
		}
	})
}
