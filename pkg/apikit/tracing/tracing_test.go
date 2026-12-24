package tracing_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aittacms/services/pkg/apikit/idgen"
	"github.com/aittacms/services/pkg/apikit/tracing"
)

var uuidV7Pattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestTraceIdResponseContract(t *testing.T) {
	tests := []struct {
		name        string
		traceParent string
	}{
		{name: "missing"},
		{name: "malformed", traceParent: "00-not-a-trace"},
		{name: "non UUID v7", traceParent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler := tracing.Middleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				_ = json.NewEncoder(writer).Encode(map[string]string{"traceId": tracing.TraceID(request.Context())})
			}))
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			if test.traceParent != "" {
				request.Header.Set(tracing.TraceParentHeader, test.traceParent)
			}
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, request)

			var body map[string]string
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			traceID := response.Header().Get(tracing.TraceIDHeader)
			if !uuidV7Pattern.MatchString(traceID) {
				t.Fatalf("X-Trace-ID = %q", traceID)
			}
			if body["traceId"] != traceID {
				t.Fatalf("body traceId %q != header %q", body["traceId"], traceID)
			}
		})
	}
}

func TestMiddlewareContinuesAcceptedTraceWithNewSpan(t *testing.T) {
	traceID := idgen.MustNewUUIDv7()
	traceHex := tracing.UUIDToW3CTraceID(traceID)
	parentID := "0123456789abcdef"
	incoming := "00-" + traceHex + "-" + parentID + "-03"

	var got tracing.SpanContext
	handler := tracing.Middleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		got, _ = tracing.FromContext(request.Context())
		writer.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set(tracing.TraceParentHeader, incoming)
	request.Header.Set(tracing.TraceStateHeader, "vendor=value,tenant@system=opaque")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if got.TraceID() != traceID {
		t.Fatalf("continued trace ID = %q, want %q", got.TraceID(), traceID)
	}
	if got.SpanID() == parentID || !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(got.SpanID()) {
		t.Fatalf("server span ID = %q", got.SpanID())
	}
	if got.TraceFlags() != "03" {
		t.Fatalf("trace flags = %q", got.TraceFlags())
	}
	if got.TraceState() != "vendor=value,tenant@system=opaque" {
		t.Fatalf("tracestate = %q", got.TraceState())
	}
}

func TestParseTraceParentRejectsInvalidValues(t *testing.T) {
	validTrace := tracing.UUIDToW3CTraceID(idgen.MustNewUUIDv7())
	tests := []string{
		"ff-" + validTrace + "-0123456789abcdef-01",
		"01-" + validTrace + "-0123456789abcdef-01",
		"00-" + validTrace + "-0123456789abcdef-0g",
		"00-" + validTrace + "-0000000000000000-01",
		"00-00000000000000000000000000000000-0123456789abcdef-01",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-0123456789abcdef-01",
		"00-" + strings.ToUpper(validTrace) + "-0123456789abcdef-01",
	}
	for _, value := range tests {
		if _, err := tracing.ParseTraceParent(value); err == nil {
			t.Errorf("ParseTraceParent(%q) succeeded", value)
		}
	}
}

func TestInvalidTraceStateIsDropped(t *testing.T) {
	traceID := idgen.MustNewUUIDv7()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set(tracing.TraceParentHeader, "00-"+tracing.UUIDToW3CTraceID(traceID)+"-0123456789abcdef-01")
	request.Header.Set(tracing.TraceStateHeader, "vendor=one,vendor=two")
	ctx, err := tracing.StartServerSpan(request.Context(), request.Header)
	if err != nil {
		t.Fatal(err)
	}
	span, _ := tracing.FromContext(ctx)
	if span.TraceState() != "" {
		t.Fatalf("invalid tracestate was retained: %q", span.TraceState())
	}
}

func TestValidTraceState(t *testing.T) {
	valid := []string{"vendor=value", "tenant@system=opaque", "a=b, c=d e"}
	invalid := []string{"", "Upper=value", "a=", "a=b,a=c", "a=trailing ", "a=has=equals"}
	for _, value := range valid {
		if !tracing.ValidTraceState(value) {
			t.Errorf("ValidTraceState(%q) = false", value)
		}
	}
	for _, value := range invalid {
		if tracing.ValidTraceState(value) {
			t.Errorf("ValidTraceState(%q) = true", value)
		}
	}
}

func TestTransportInjectsChildSpanWithoutMutatingRequest(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "https://example.test/resource", nil)
	serverRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	serverCtx, err := tracing.StartServerSpan(context.Background(), serverRequest.Header)
	if err != nil {
		t.Fatal(err)
	}
	request = request.WithContext(serverCtx)
	parent, _ := tracing.FromContext(serverCtx)

	var outbound *http.Request
	transport := tracing.Transport{Base: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		outbound = request
		return &http.Response{
			StatusCode: http.StatusNoContent,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     make(http.Header),
			Request:    request,
		}, nil
	})}
	if _, err := transport.RoundTrip(request); err != nil {
		t.Fatal(err)
	}
	if request.Header.Get(tracing.TraceParentHeader) != "" {
		t.Fatal("transport mutated the caller's request")
	}
	span, err := tracing.ParseTraceParent(outbound.Header.Get(tracing.TraceParentHeader))
	if err != nil {
		t.Fatal(err)
	}
	if span.TraceID() != parent.TraceID() || span.SpanID() == parent.SpanID() {
		t.Fatalf("outbound span = %#v, parent = %#v", span, parent)
	}
}

func TestResponseObserverGetsFinalHopData(t *testing.T) {
	var observed tracing.ResponseObservation
	middleware := tracing.NewMiddleware(tracing.ObserverFunc(func(_ context.Context, result tracing.ResponseObservation) {
		observed = result
	}))
	handler := middleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		tracing.SetResponseCode(request.Context(), "COMMON_INVALID_ARGUMENT")
		writer.WriteHeader(http.StatusUnprocessableEntity)
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))

	if observed.TraceID != response.Header().Get(tracing.TraceIDHeader) || observed.HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("observation = %#v", observed)
	}
	if observed.Code != "COMMON_INVALID_ARGUMENT" || observed.LatencyMs < 0 || observed.LatencyMs > time.Second.Milliseconds() {
		t.Fatalf("observation = %#v", observed)
	}
}

func TestResponseObserverRunsWhenHandlerPanics(t *testing.T) {
	var observed tracing.ResponseObservation
	middleware := tracing.NewMiddleware(tracing.ObserverFunc(func(_ context.Context, result tracing.ResponseObservation) {
		observed = result
	}))
	handler := middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("handler failure")
	}))

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("middleware swallowed handler panic")
			}
		}()
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}()

	if observed.HTTPStatus != http.StatusInternalServerError || !uuidV7Pattern.MatchString(observed.TraceID) {
		t.Fatalf("panic observation = %#v", observed)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (roundTrip roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}
