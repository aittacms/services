package apiresponse_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aittacms/services/pkg/apikit/apiresponse"
	"github.com/aittacms/services/pkg/apikit/tracing"
)

func TestNonJsonResponseCategories(t *testing.T) {
	t.Run("no content", func(t *testing.T) {
		response := serveNonJSON(t, func(request *http.Request, writer http.ResponseWriter) error {
			apiresponse.NoContent(request.Context(), writer)
			return nil
		})
		if response.Code != http.StatusNoContent || response.Body.Len() != 0 {
			t.Fatalf("NoContent: status=%d body=%q", response.Code, response.Body.String())
		}
		if got := response.Header().Get("Content-Type"); got != "" {
			t.Fatalf("NoContent Content-Type = %q", got)
		}
		assertObservableTraceID(t, response)
	})

	t.Run("stream", func(t *testing.T) {
		const contentType = "text/event-stream; charset=utf-8"
		response := serveNonJSON(t, func(request *http.Request, writer http.ResponseWriter) error {
			return apiresponse.Stream(request.Context(), writer, contentType, strings.NewReader("event: ready\ndata: one\n\n"))
		})
		assertRawResponse(t, response, contentType, "event: ready\ndata: one\n\n")
	})

	t.Run("download", func(t *testing.T) {
		const contentType = "application/vnd.example.asset+binary"
		response := serveNonJSON(t, func(request *http.Request, writer http.ResponseWriter) error {
			writer.Header().Set("Content-Disposition", `attachment; filename="asset.bin"`)
			return apiresponse.Download(request.Context(), writer, contentType, strings.NewReader("binary-data"))
		})
		assertRawResponse(t, response, contentType, "binary-data")
		if got := response.Header().Get("Content-Disposition"); got != `attachment; filename="asset.bin"` {
			t.Fatalf("Content-Disposition = %q", got)
		}
	})
}

func TestNonJsonCopyFailureIsReturnedWithoutJSONRewrite(t *testing.T) {
	wantErr := errors.New("stream interrupted")
	response := httptest.NewRecorder()
	var gotErr error
	tracing.Middleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		gotErr = apiresponse.Stream(request.Context(), writer, "video/mp4", errorReader{err: wantErr})
	})).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if !errors.Is(gotErr, wantErr) {
		t.Fatalf("Stream error = %v, want wrapped %v", gotErr, wantErr)
	}
	if strings.Contains(response.Body.String(), `"code"`) || response.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("failed stream was rewritten: headers=%#v body=%q", response.Header(), response.Body.String())
	}
}

func TestNonJsonRejectsHeaderInjectionBeforeWriting(t *testing.T) {
	response := httptest.NewRecorder()
	err := apiresponse.Download(t.Context(), response, "image/png\r\nX-Injected: yes", strings.NewReader("payload"))
	if err == nil {
		t.Fatal("Download accepted a CRLF Content-Type")
	}
	if response.Code != http.StatusOK || response.Body.Len() != 0 || response.Header().Get("Content-Type") != "" {
		t.Fatalf("invalid declaration started response: status=%d headers=%#v body=%q", response.Code, response.Header(), response.Body.String())
	}
}

func serveNonJSON(t *testing.T, handler func(*http.Request, http.ResponseWriter) error) *httptest.ResponseRecorder {
	t.Helper()
	response := httptest.NewRecorder()
	tracing.Middleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if err := handler(request, writer); err != nil {
			t.Errorf("non-JSON writer: %v", err)
		}
	})).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	return response
}

func assertRawResponse(t *testing.T, response *httptest.ResponseRecorder, contentType, body string) {
	t.Helper()
	if response.Code != http.StatusOK || response.Body.String() != body {
		t.Fatalf("raw response: status=%d body=%q", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Content-Type"); got != contentType {
		t.Fatalf("Content-Type = %q, want %q", got, contentType)
	}
	if strings.Contains(response.Body.String(), `"code"`) || strings.Contains(response.Body.String(), `"traceId"`) {
		t.Fatalf("raw response contains envelope: %q", response.Body.String())
	}
	assertObservableTraceID(t, response)
}

func assertObservableTraceID(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	if got := response.Header().Get(tracing.TraceIDHeader); got == "" {
		t.Fatal("response is missing X-Trace-ID")
	}
}

type errorReader struct{ err error }

func (reader errorReader) Read([]byte) (int, error) { return 0, reader.err }

var _ io.Reader = errorReader{}
