package idempotency_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aittacms/services/pkg/apikit/apperror"
	"github.com/aittacms/services/pkg/apikit/idempotency"
	"github.com/aittacms/services/pkg/apikit/idgen"
	"github.com/aittacms/services/pkg/apikit/tracing"
)

func TestIdempotencyReplay(t *testing.T) {
	key, err := idempotency.ParseKey(idgen.MustNewUUIDv7())
	if err != nil {
		t.Fatal(err)
	}
	scope, err := idempotency.NewScope(idempotency.ScopeInput{
		Tenant: "tenant-1", Caller: "user-1", APIMajor: 1, Method: http.MethodPost,
		RouteTemplate: "/v1/media/assets", PathParams: map[string]string{"owner": "user-1"}, Key: key,
	})
	if err != nil {
		t.Fatal(err)
	}
	fingerprint, err := idempotency.FingerprintJSON(map[string]any{"name": "asset", "size": 42})
	if err != nil {
		t.Fatal(err)
	}
	coordinator, err := idempotency.NewCoordinator(newMemoryStore(), 0)
	if err != nil {
		t.Fatal(err)
	}

	var sideEffects atomic.Int32
	effect := func(context.Context) (idempotency.Result, error) {
		sideEffects.Add(1)
		data := map[string]any{"assetId": "asset-1", "state": "created"}
		return idempotency.NewResult(http.StatusCreated, data, "/v1/media/assets/asset-1", `"version-1"`)
	}

	first := executeRequest(t, coordinator, scope, fingerprint, effect)
	second := executeRequest(t, coordinator, scope, fingerprint, effect)
	if sideEffects.Load() != 1 {
		t.Fatalf("side effect count = %d", sideEffects.Load())
	}
	if first.kind != idempotency.Executed || second.kind != idempotency.Replayed {
		t.Fatalf("outcomes = %q, %q", first.kind, second.kind)
	}
	if first.status != second.status || first.location != second.location || first.etag != second.etag {
		t.Fatalf("stable metadata differs: first=%#v second=%#v", first, second)
	}
	if first.dataJSON != second.dataJSON {
		t.Fatalf("stable data differs: first=%s second=%s", first.dataJSON, second.dataJSON)
	}
	if first.traceID == second.traceID {
		t.Fatalf("requests reused trace ID %q", first.traceID)
	}
	if second.bodyTraceID != second.traceID || second.bodyTraceID == first.traceID {
		t.Fatalf("replay body traceId=%q current=%q first=%q", second.bodyTraceID, second.traceID, first.traceID)
	}
}

func TestFingerprintJSONCanonicalizesMapOrderAndWhitespace(t *testing.T) {
	fromMap, err := idempotency.FingerprintJSON(map[string]any{"b": 2, "a": 1})
	if err != nil {
		t.Fatal(err)
	}
	fromWhitespace, err := idempotency.FingerprintJSON(json.RawMessage("{ \n \t\"a\" : 1, \"b\" : 2 }"))
	if err != nil {
		t.Fatal(err)
	}
	fromOtherOrder, err := idempotency.FingerprintJSON(json.RawMessage(`{"b":2,"a":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if fromMap != fromWhitespace || fromMap != fromOtherOrder {
		t.Fatalf("fingerprints differ: map=%q whitespace=%q order=%q", fromMap, fromWhitespace, fromOtherOrder)
	}
}

func TestScopeCanonicalizesMethodAndPathParamOrder(t *testing.T) {
	key, _ := idempotency.ParseKey(idgen.MustNewUUIDv7())
	first, err := idempotency.NewScope(idempotency.ScopeInput{
		Caller: "caller", APIMajor: 1, Method: "post", RouteTemplate: "/v1/items/:id/:part",
		PathParams: map[string]string{"part": "two", "id": "one"}, Key: key,
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := idempotency.NewScope(idempotency.ScopeInput{
		Caller: "caller", APIMajor: 1, Method: "POST", RouteTemplate: "/v1/items/:id/:part",
		PathParams: map[string]string{"id": "one", "part": "two"}, Key: key,
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID() != second.ID() {
		t.Fatalf("canonical scopes differ: %q != %q", first.ID(), second.ID())
	}
}

func TestResultDataIsImmutableSnapshot(t *testing.T) {
	data := map[string]any{"items": []string{"original"}}
	result, err := idempotency.NewResult(http.StatusOK, data, "", "")
	if err != nil {
		t.Fatal(err)
	}
	data["items"].([]string)[0] = "mutated"
	first := result.Data()
	first[0] = 'X'
	if got := string(result.Data()); got != `{"items":["original"]}` {
		t.Fatalf("stored result was mutated through alias: %s", got)
	}
}

func TestConcurrentReservationExecutesEffectOnce(t *testing.T) {
	key, _ := idempotency.ParseKey(idgen.MustNewUUIDv7())
	scope, _ := idempotency.NewScope(idempotency.ScopeInput{
		Caller: "caller", APIMajor: 1, Method: http.MethodPost, RouteTemplate: "/v1/jobs", Key: key,
	})
	fingerprint, _ := idempotency.FingerprintJSON(map[string]string{"job": "one"})
	coordinator, _ := idempotency.NewCoordinator(newMemoryStore(), 0)

	var sideEffects atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	effect := func(context.Context) (idempotency.Result, error) {
		sideEffects.Add(1)
		close(started)
		<-release
		return idempotency.NewResult(http.StatusAccepted, map[string]string{"taskId": "task-1", "status": "pending"}, "", "")
	}
	firstDone := make(chan error, 1)
	go func() {
		_, err := coordinator.Execute(context.Background(), scope, fingerprint, effect)
		firstDone <- err
	}()
	<-started
	second, err := coordinator.Execute(context.Background(), scope, fingerprint, effect)
	if err != nil {
		t.Fatal(err)
	}
	if second.Kind != idempotency.AlreadyRunning {
		t.Fatalf("concurrent outcome = %q", second.Kind)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	if sideEffects.Load() != 1 {
		t.Fatalf("side effect count = %d", sideEffects.Load())
	}
}

func TestIdempotencyConflictAndInProgress(t *testing.T) {
	t.Run("different fingerprint conflicts without retry", func(t *testing.T) {
		store := newMemoryStore()
		coordinator, _ := idempotency.NewCoordinator(store, 0)
		scope := testScope(t)
		firstFingerprint, _ := idempotency.FingerprintJSON(map[string]string{"payload": "first"})
		secondFingerprint, _ := idempotency.FingerprintJSON(map[string]string{"payload": "second"})
		result, _ := idempotency.NewResult(http.StatusCreated, map[string]string{"id": "one"}, "/v1/items/one", "")
		if _, err := coordinator.Execute(context.Background(), scope, firstFingerprint, func(context.Context) (idempotency.Result, error) {
			return result, nil
		}); err != nil {
			t.Fatal(err)
		}
		outcome, err := coordinator.Execute(context.Background(), scope, secondFingerprint, func(context.Context) (idempotency.Result, error) {
			t.Fatal("conflicting request executed its side effect")
			return idempotency.Result{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		response := writeOutcomeError(t, outcome, idempotency.RetryAfter{}, "999999")
		assertIdempotencyFailure(t, response, apperror.CodeIdempotencyConflict)
		if got := response.Header().Get("Retry-After"); got != "" {
			t.Fatalf("conflict Retry-After = %q", got)
		}
		assertNoInternalIdempotencyData(t, response, scope, firstFingerprint, secondFingerprint)
	})

	t.Run("same fingerprint in progress has controlled retry", func(t *testing.T) {
		store := newMemoryStore()
		coordinator, _ := idempotency.NewCoordinator(store, 0)
		scope := testScope(t)
		fingerprint, _ := idempotency.FingerprintJSON(map[string]string{"payload": "same"})
		started := make(chan struct{})
		release := make(chan struct{})
		var sideEffects atomic.Int32
		firstDone := make(chan error, 1)
		go func() {
			_, err := coordinator.Execute(context.Background(), scope, fingerprint, func(context.Context) (idempotency.Result, error) {
				sideEffects.Add(1)
				close(started)
				<-release
				return idempotency.NewResult(http.StatusAccepted, map[string]string{"taskId": "one"}, "", "")
			})
			firstDone <- err
		}()
		<-started
		outcome, err := coordinator.Execute(context.Background(), scope, fingerprint, func(context.Context) (idempotency.Result, error) {
			sideEffects.Add(1)
			return idempotency.Result{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		retry, err := idempotency.NewRetryAfter(2500 * time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		response := writeOutcomeError(t, outcome, retry, "999999")
		assertIdempotencyFailure(t, response, apperror.CodeIdempotencyInProgress)
		if got := response.Header().Get("Retry-After"); got != "3" {
			t.Fatalf("in-progress Retry-After = %q", got)
		}
		assertNoInternalIdempotencyData(t, response, scope, fingerprint)
		close(release)
		if err := <-firstDone; err != nil {
			t.Fatal(err)
		}
		if sideEffects.Load() != 1 {
			t.Fatalf("side effect count = %d", sideEffects.Load())
		}
	})
}

func TestRetryAfterPolicyAndOutcomeBoundary(t *testing.T) {
	if got := (idempotency.RetryAfter{}).Seconds(); got != 2 {
		t.Fatalf("default Retry-After = %d", got)
	}
	if _, err := idempotency.NewRetryAfter(-time.Second); !errors.Is(err, idempotency.ErrInvalidRetryAfter) {
		t.Fatalf("negative delay error = %v", err)
	}
	if _, err := idempotency.NewRetryAfter(idempotency.MaxRetryAfter + time.Nanosecond); !errors.Is(err, idempotency.ErrInvalidRetryAfter) {
		t.Fatalf("excessive delay error = %v", err)
	}
	response := httptest.NewRecorder()
	err := idempotency.WriteOutcomeError(t.Context(), response, idempotency.Outcome{Kind: idempotency.Replayed}, idempotency.RetryAfter{})
	if !errors.Is(err, idempotency.ErrOutcomeNotWritable) || response.Body.Len() != 0 {
		t.Fatalf("success outcome boundary: err=%v body=%q", err, response.Body.String())
	}
}

func testScope(t *testing.T) idempotency.Scope {
	t.Helper()
	key, _ := idempotency.ParseKey(idgen.MustNewUUIDv7())
	scope, err := idempotency.NewScope(idempotency.ScopeInput{
		Caller: "private-caller", APIMajor: 1, Method: http.MethodPost,
		RouteTemplate: "/v1/private/:id", PathParams: map[string]string{"id": "private-record"}, Key: key,
	})
	if err != nil {
		t.Fatal(err)
	}
	return scope
}

func writeOutcomeError(t *testing.T, outcome idempotency.Outcome, retry idempotency.RetryAfter, preexistingRetry string) *httptest.ResponseRecorder {
	t.Helper()
	response := httptest.NewRecorder()
	tracing.Middleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Retry-After", preexistingRetry)
		if err := idempotency.WriteOutcomeError(request.Context(), writer, outcome, retry); err != nil {
			t.Errorf("WriteOutcomeError: %v", err)
		}
	})).ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/", nil))
	return response
}

func assertIdempotencyFailure(t *testing.T, response *httptest.ResponseRecorder, code string) {
	t.Helper()
	if response.Code != http.StatusConflict {
		t.Fatalf("status = %d", response.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["code"] != code || body["data"] != nil {
		t.Fatalf("failure = %#v", body)
	}
	traceID := response.Header().Get(tracing.TraceIDHeader)
	if traceID == "" || body["traceId"] != traceID {
		t.Fatalf("traceId=%q X-Trace-ID=%q", body["traceId"], traceID)
	}
}

func assertNoInternalIdempotencyData(t *testing.T, response *httptest.ResponseRecorder, scope idempotency.Scope, fingerprints ...idempotency.Fingerprint) {
	t.Helper()
	for _, forbidden := range append([]string{scope.ID(), "private-caller", "private-record"}, fingerprintStrings(fingerprints)...) {
		if strings.Contains(response.Body.String(), forbidden) {
			t.Fatalf("response leaked %q: %s", forbidden, response.Body.String())
		}
	}
}

func fingerprintStrings(fingerprints []idempotency.Fingerprint) []string {
	values := make([]string, len(fingerprints))
	for index, fingerprint := range fingerprints {
		values[index] = string(fingerprint)
	}
	return values
}

type requestResult struct {
	kind        idempotency.OutcomeKind
	status      int
	location    string
	etag        string
	traceID     string
	bodyTraceID string
	dataJSON    string
}

func executeRequest(
	t *testing.T,
	coordinator *idempotency.Coordinator,
	scope idempotency.Scope,
	fingerprint idempotency.Fingerprint,
	effect idempotency.Effect,
) requestResult {
	t.Helper()
	response := httptest.NewRecorder()
	var kind idempotency.OutcomeKind
	tracing.Middleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		outcome, err := coordinator.Execute(request.Context(), scope, fingerprint, effect)
		if err != nil {
			t.Errorf("Execute: %v", err)
			return
		}
		kind = outcome.Kind
		if err := idempotency.WriteResult(request.Context(), writer, outcome.Result); err != nil {
			t.Errorf("WriteResult: %v", err)
		}
	})).ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/v1/media/assets", nil))

	var body struct {
		Data    json.RawMessage `json:"data"`
		TraceID string          `json:"traceId"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return requestResult{
		kind: kind, status: response.Code, location: response.Header().Get("Location"),
		etag: response.Header().Get("ETag"), traceID: response.Header().Get(tracing.TraceIDHeader),
		bodyTraceID: body.TraceID, dataJSON: string(body.Data),
	}
}

type memoryStore struct {
	mu      sync.Mutex
	records map[string]idempotency.Record
}

func newMemoryStore() *memoryStore {
	return &memoryStore{records: make(map[string]idempotency.Record)}
}

func (store *memoryStore) Reserve(_ context.Context, reservation idempotency.Reservation) (idempotency.ReserveResult, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if existing, ok := store.records[reservation.ScopeID]; ok {
		return idempotency.ReserveResult{Record: existing}, nil
	}
	record := idempotency.Record{
		ScopeID: reservation.ScopeID, Fingerprint: reservation.Fingerprint,
		State: idempotency.InProgress, ExpiresAt: reservation.ExpiresAt,
	}
	store.records[reservation.ScopeID] = record
	return idempotency.ReserveResult{Created: true, Record: record}, nil
}

func (store *memoryStore) Load(_ context.Context, scopeID string) (idempotency.Record, bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	record, ok := store.records[scopeID]
	return record, ok, nil
}

func (store *memoryStore) Complete(_ context.Context, completion idempotency.Completion) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	record, ok := store.records[completion.ScopeID]
	if !ok || record.Fingerprint != completion.Fingerprint || record.State != idempotency.InProgress {
		return errors.New("completion compare-and-swap failed")
	}
	record.State = idempotency.Succeeded
	record.Result = completion.Result
	store.records[completion.ScopeID] = record
	return nil
}

func (store *memoryStore) Fail(_ context.Context, failure idempotency.Failure) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	record, ok := store.records[failure.ScopeID]
	if !ok || record.Fingerprint != failure.Fingerprint || record.State != idempotency.InProgress {
		return errors.New("failure compare-and-swap failed")
	}
	record.State = idempotency.Failed
	store.records[failure.ScopeID] = record
	return nil
}
