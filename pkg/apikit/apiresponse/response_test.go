package apiresponse_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aittacms/services/pkg/apikit/apiresponse"
	"github.com/aittacms/services/pkg/apikit/apperror"
	"github.com/aittacms/services/pkg/apikit/tracing"
)

func TestSuccessStatusContract(t *testing.T) {
	tests := []struct {
		name       string
		wantStatus int
		write      func(*http.Request, http.ResponseWriter)
		assert     func(*testing.T, *httptest.ResponseRecorder, map[string]any)
	}{
		{
			name: "OK", wantStatus: http.StatusOK,
			write: func(request *http.Request, writer http.ResponseWriter) {
				apiresponse.OK(request.Context(), writer, map[string]string{"id": "resource-id"})
			},
		},
		{
			name: "Created", wantStatus: http.StatusCreated,
			write: func(request *http.Request, writer http.ResponseWriter) {
				apiresponse.Created(request.Context(), writer, "/media/resource-id", map[string]string{"id": "resource-id"})
			},
			assert: func(t *testing.T, response *httptest.ResponseRecorder, _ map[string]any) {
				t.Helper()
				if got := response.Header().Get("Location"); got != "/media/resource-id" {
					t.Fatalf("Location = %q", got)
				}
			},
		},
		{
			name: "Accepted", wantStatus: http.StatusAccepted,
			write: func(request *http.Request, writer http.ResponseWriter) {
				apiresponse.Accepted(request.Context(), writer, apiresponse.AcceptedTask{TaskID: "task-id", Status: "pending"})
			},
			assert: func(t *testing.T, _ *httptest.ResponseRecorder, body map[string]any) {
				t.Helper()
				data := body["data"].(map[string]any)
				if data["taskId"] != "task-id" || data["status"] != "pending" {
					t.Fatalf("accepted data = %#v", data)
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := serveTraced(t, func(request *http.Request, writer http.ResponseWriter) {
				test.write(request, writer)
			})
			if response.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d", response.Code, test.wantStatus)
			}
			body := decodeBody(t, response)
			assertSuccessEnvelope(t, response, body)
			if _, exists := body["meta"]; exists {
				t.Fatal("non-page success contains meta")
			}
			if test.assert != nil {
				test.assert(t, response, body)
			}
		})
	}

	t.Run("NoContent", func(t *testing.T) {
		response := serveTraced(t, func(request *http.Request, writer http.ResponseWriter) {
			apiresponse.NoContent(request.Context(), writer)
		})
		if response.Code != http.StatusNoContent || response.Body.Len() != 0 {
			t.Fatalf("204 response: status=%d body=%q", response.Code, response.Body.String())
		}
		if response.Header().Get(tracing.TraceIDHeader) == "" {
			t.Fatal("204 response is missing X-Trace-ID")
		}
	})
}

func TestPaginationBoundaries(t *testing.T) {
	tests := []struct {
		name           string
		pageSize       int
		total          int64
		wantPageSize   int
		wantTotalPages int64
	}{
		{name: "default 20", pageSize: 0, total: 41, wantPageSize: 20, wantTotalPages: 3},
		{name: "explicit 20", pageSize: 20, total: 40, wantPageSize: 20, wantTotalPages: 2},
		{name: "maximum 100", pageSize: 100, total: 101, wantPageSize: 100, wantTotalPages: 2},
		{name: "zero total", pageSize: 20, total: 0, wantPageSize: 20, wantTotalPages: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			meta, err := apiresponse.NewPaginationMeta(1, test.pageSize, test.total)
			if err != nil {
				t.Fatal(err)
			}
			if meta.PageSize != test.wantPageSize || meta.TotalPages != test.wantTotalPages {
				t.Fatalf("meta = %#v", meta)
			}
			response := serveTraced(t, func(request *http.Request, writer http.ResponseWriter) {
				apiresponse.Page(request.Context(), writer, []string{"item"}, meta)
			})
			body := decodeBody(t, response)
			pagination := body["meta"].(map[string]any)["pagination"].(map[string]any)
			if pagination["pageSize"] != float64(test.wantPageSize) || pagination["totalPages"] != float64(test.wantTotalPages) {
				t.Fatalf("pagination body = %#v", pagination)
			}
		})
	}

	_, err := apiresponse.NewPaginationMeta(1, 101, 101)
	if !errors.Is(err, apiresponse.ErrInvalidPagination) {
		t.Fatalf("pageSize 101 error = %v", err)
	}
	validation, ok := err.(*apiresponse.PaginationValidationError)
	if !ok || validation.Field != "/pageSize" || validation.HTTPStatus() != http.StatusUnprocessableEntity || validation.Code() != apiresponse.ValidationFailedCode {
		t.Fatalf("pageSize 101 contract = %#v", err)
	}
	response := serveTraced(t, func(request *http.Request, writer http.ResponseWriter) {
		apperror.WriteError(request.Context(), writer, err)
	})
	body := decodeBody(t, response)
	if response.Code != http.StatusUnprocessableEntity || body["code"] != apperror.CodeValidationFailed || body["data"] != nil {
		t.Fatalf("pageSize 101 HTTP failure = %#v, status=%d", body, response.Code)
	}
	detail := body["details"].([]any)[0].(map[string]any)
	if detail["type"] != "validation" || detail["field"] != "/pageSize" {
		t.Fatalf("pageSize 101 detail = %#v", detail)
	}
}

func serveTraced(t *testing.T, handler func(*http.Request, http.ResponseWriter)) *httptest.ResponseRecorder {
	t.Helper()
	response := httptest.NewRecorder()
	tracing.Middleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		handler(request, writer)
	})).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	return response
}

func decodeBody(t *testing.T, response *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func assertSuccessEnvelope(t *testing.T, response *httptest.ResponseRecorder, body map[string]any) {
	t.Helper()
	if body["code"] != "OK" || body["message"] != "success" {
		t.Fatalf("success envelope = %#v", body)
	}
	if body["traceId"] != response.Header().Get(tracing.TraceIDHeader) {
		t.Fatalf("traceId=%q X-Trace-ID=%q", body["traceId"], response.Header().Get(tracing.TraceIDHeader))
	}
	if got := response.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := response.Header().Get("Content-Language"); got != "zh-CN" {
		t.Fatalf("Content-Language = %q", got)
	}
}
