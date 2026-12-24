package apperror_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aittacms/services/pkg/apikit/apperror"
	"github.com/aittacms/services/pkg/apikit/tracing"
)

const secretMarkers = "TEST_SQL_SECRET TEST_PATH_SECRET TEST_KEY_SECRET"

func TestUnknownErrorRedaction(t *testing.T) {
	response := httptest.NewRecorder()
	tracing.Middleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		apperror.WriteError(request.Context(), writer, errors.New(secretMarkers+" original err.Error()"))
	})).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	assertRedactedInternalFailure(t, response)
}

func TestPanicRedaction(t *testing.T) {
	response := httptest.NewRecorder()
	handler := tracing.Middleware(apperror.Recover(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(secretMarkers + " goroutine 99 [running] original panic")
	})))
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	assertRedactedInternalFailure(t, response)
}

func TestPanicRedactionAfterResponseStarted(t *testing.T) {
	var observed apperror.PanicReport
	recoverMiddleware := apperror.RecoverWithObserver(apperror.PanicObserverFunc(func(_ context.Context, report apperror.PanicReport) {
		observed = report
	}))
	response := httptest.NewRecorder()
	handler := tracing.Middleware(recoverMiddleware(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/event-stream")
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte("event: ready\n\n"))
		panic(secretMarkers + " stream panic")
	})))
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))

	if !observed.ResponseStarted || observed.Value == nil {
		t.Fatalf("panic report = %#v", observed)
	}
	if response.Code != http.StatusOK || response.Body.String() != "event: ready\n\n" {
		t.Fatalf("started response was rewritten: status=%d body=%q", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), apperror.CodeInternalError) || strings.Contains(response.Body.String(), secretMarkers) {
		t.Fatalf("started response leaked/appended failure: %q", response.Body.String())
	}
}

func assertRedactedInternalFailure(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", response.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["code"] != apperror.CodeInternalError || body["data"] != nil {
		t.Fatalf("failure = %#v", body)
	}
	traceID := response.Header().Get(tracing.TraceIDHeader)
	if traceID == "" || body["traceId"] != traceID {
		t.Fatalf("traceId=%q X-Trace-ID=%q", body["traceId"], traceID)
	}
	for _, forbidden := range []string{
		"TEST_SQL_SECRET", "TEST_PATH_SECRET", "TEST_KEY_SECRET", "goroutine", "original", "err.Error()",
	} {
		if strings.Contains(response.Body.String(), forbidden) {
			t.Fatalf("response contains %q: %s", forbidden, response.Body.String())
		}
	}
}
