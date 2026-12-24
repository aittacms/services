package apperror_test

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

func TestErrorStatusContract(t *testing.T) {
	fixtures := []struct {
		code   string
		status int
		detail *apperror.ErrorDetail
	}{
		{code: apperror.CodeInvalidArgument, status: http.StatusBadRequest},
		{code: apperror.CodeValidationFailed, status: http.StatusUnprocessableEntity, detail: &apperror.ErrorDetail{
			Type: apperror.DetailValidation, Field: "/name", Reason: "required", Message: "名称不能为空",
		}},
		{code: apperror.CodeUnauthenticated, status: http.StatusUnauthorized},
		{code: apperror.CodeForbidden, status: http.StatusForbidden},
		{code: apperror.CodeIdempotencyConflict, status: http.StatusConflict, detail: &apperror.ErrorDetail{
			Type: apperror.DetailConflict, Reason: "fingerprint_mismatch", Message: "幂等键已用于其他请求",
		}},
		{code: apperror.CodeIdempotencyInProgress, status: http.StatusConflict},
		{code: apperror.CodeVersionMismatch, status: http.StatusPreconditionFailed},
	}

	for _, fixture := range fixtures {
		t.Run(fixture.code, func(t *testing.T) {
			var details []apperror.ErrorDetail
			if fixture.detail != nil {
				details = append(details, *fixture.detail)
			}
			response := serveError(t, apperror.New(fixture.code, errors.New("private cause must not leak"), details...))
			if response.Code != fixture.status {
				t.Fatalf("status = %d, want %d", response.Code, fixture.status)
			}
			body := decodeFailure(t, response)
			if body["code"] != fixture.code || body["data"] != nil {
				t.Fatalf("failure = %#v", body)
			}
			definition, _ := apperror.Lookup(fixture.code)
			if body["message"] != definition.DefaultMessage {
				t.Fatalf("message = %q, want registry message %q", body["message"], definition.DefaultMessage)
			}
			if response.Header().Get("Content-Type") != "application/json; charset=utf-8" || response.Header().Get("Content-Language") != "zh-CN" {
				t.Fatalf("failure headers = %#v", response.Header())
			}
			if _, exists := body["meta"]; exists {
				t.Fatal("failure contains meta")
			}
			if body["traceId"] != response.Header().Get(tracing.TraceIDHeader) {
				t.Fatalf("traceId=%q X-Trace-ID=%q", body["traceId"], response.Header().Get(tracing.TraceIDHeader))
			}
			if fixture.detail == nil {
				if _, exists := body["details"]; exists {
					t.Fatal("empty details was not omitted")
				}
			} else {
				got := body["details"].([]any)[0].(map[string]any)
				if fixture.detail.Field != "" && got["field"] != fixture.detail.Field || got["reason"] != fixture.detail.Reason || got["message"] != fixture.detail.Message {
					t.Fatalf("detail = %#v", got)
				}
				if fixture.detail.Field == "" {
					if _, exists := got["field"]; exists {
						t.Fatalf("empty detail field was not omitted: %#v", got)
					}
				}
			}
			if contains(response.Body.String(), "private cause") {
				t.Fatal("failure leaked AppError.Cause")
			}
		})
	}
}

func TestUnknownErrorsDegradeWithoutLeakage(t *testing.T) {
	tests := []error{
		errors.New("database password=secret"),
		apperror.New("UNREGISTERED_PRIVATE_CODE", errors.New("upstream body secret")),
		apperror.New(apperror.CodeValidationFailed, nil, apperror.ErrorDetail{
			Type: apperror.DetailValidation, Field: "not-a-pointer", Reason: "bad", Message: "bad",
		}),
	}
	for _, input := range tests {
		response := serveError(t, input)
		body := decodeFailure(t, response)
		if response.Code != http.StatusInternalServerError || body["code"] != apperror.CodeInternalError {
			t.Fatalf("degraded failure = %#v, status=%d", body, response.Code)
		}
		if contains(response.Body.String(), "secret") || contains(response.Body.String(), "UNREGISTERED") {
			t.Fatalf("degraded failure leaked input: %s", response.Body.String())
		}
	}
}

func TestPaginationValidationErrorHTTPIntegration(t *testing.T) {
	_, err := apiresponse.NewPaginationMeta(1, 101, 101)
	response := serveError(t, err)
	body := decodeFailure(t, response)
	if response.Code != http.StatusUnprocessableEntity || body["code"] != apperror.CodeValidationFailed || body["data"] != nil {
		t.Fatalf("pagination failure = %#v, status=%d", body, response.Code)
	}
	detail := body["details"].([]any)[0].(map[string]any)
	if detail["type"] != "validation" || detail["field"] != "/pageSize" || detail["reason"] == "" {
		t.Fatalf("pagination detail = %#v", detail)
	}
}

func TestRegistryReturnsDefinitionsByValue(t *testing.T) {
	definition, ok := apperror.Lookup(apperror.CodeForbidden)
	if !ok {
		t.Fatal("missing forbidden definition")
	}
	definition.HTTPStatus = http.StatusTeapot
	again, _ := apperror.Lookup(apperror.CodeForbidden)
	if again.HTTPStatus != http.StatusForbidden {
		t.Fatalf("registry was mutated through returned definition: %#v", again)
	}
}

func TestJSONPointerValidation(t *testing.T) {
	valid := []string{"", "/name", "/items/0/name", "/a~0b", "/a~1b"}
	invalid := []string{"name", "~", "/a~", "/a~2b"}
	for _, pointer := range valid {
		if !apperror.IsJSONPointer(pointer) {
			t.Errorf("IsJSONPointer(%q) = false", pointer)
		}
	}
	for _, pointer := range invalid {
		if apperror.IsJSONPointer(pointer) {
			t.Errorf("IsJSONPointer(%q) = true", pointer)
		}
	}
}

func serveError(t *testing.T, err error) *httptest.ResponseRecorder {
	t.Helper()
	response := httptest.NewRecorder()
	tracing.Middleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		apperror.WriteError(request.Context(), writer, err)
	})).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	return response
}

func decodeFailure(t *testing.T, response *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func contains(value, substring string) bool {
	for index := 0; index+len(substring) <= len(value); index++ {
		if value[index:index+len(substring)] == substring {
			return true
		}
	}
	return false
}
