// Package idempotency defines storage-independent idempotent write contracts.
package idempotency

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/aittacms/services/pkg/apikit/idgen"
)

const DefaultTTL = 24 * time.Hour

// Key is a validated UUID v7 idempotency key.
type Key string

// ParseKey validates and returns an idempotency key.
func ParseKey(value string) (Key, error) {
	if err := idgen.ValidateUUIDv7(value); err != nil {
		return "", fmt.Errorf("idempotency: invalid key: %w", err)
	}
	return Key(value), nil
}

// Fingerprint is a lower-case SHA-256 digest of canonical business JSON.
type Fingerprint string

// FingerprintJSON canonicalizes JSON through encoding/json (including sorted
// object keys and insignificant-whitespace removal) and hashes only payload.
// This deliberately does not claim full RFC 8785 number/string canonicalization.
func FingerprintJSON(payload any) (Fingerprint, error) {
	canonical, err := canonicalJSON(payload)
	if err != nil {
		return "", fmt.Errorf("idempotency: canonicalize payload: %w", err)
	}
	digest := sha256.Sum256(canonical)
	return Fingerprint(hex.EncodeToString(digest[:])), nil
}

func canonicalJSON(payload any) ([]byte, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	var normalized any
	decoder := json.NewDecoder(strings.NewReader(string(encoded)))
	decoder.UseNumber()
	if err := decoder.Decode(&normalized); err != nil {
		return nil, err
	}
	return json.Marshal(normalized)
}

// ScopeInput contains every stable component of an idempotency scope.
type ScopeInput struct {
	Tenant        string
	Caller        string
	APIMajor      int
	Method        string
	RouteTemplate string
	PathParams    map[string]string
	Key           Key
}

// Scope is an immutable, opaque storage scope.
type Scope struct{ id string }

// NewScope validates and hashes the canonical scope components. Path parameter
// names are sorted, and their values must already be route-normalized.
func NewScope(input ScopeInput) (Scope, error) {
	if input.Tenant == "" && input.Caller == "" {
		return Scope{}, errors.New("idempotency: tenant or caller is required")
	}
	if input.APIMajor < 1 || input.Method == "" || input.RouteTemplate == "" {
		return Scope{}, errors.New("idempotency: API major, method, and route template are required")
	}
	if _, err := ParseKey(string(input.Key)); err != nil {
		return Scope{}, err
	}

	type pathParam struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	names := make([]string, 0, len(input.PathParams))
	for name := range input.PathParams {
		names = append(names, name)
	}
	sort.Strings(names)
	params := make([]pathParam, 0, len(names))
	for _, name := range names {
		params = append(params, pathParam{Name: name, Value: input.PathParams[name]})
	}
	canonical, err := json.Marshal(struct {
		Tenant        string      `json:"tenant"`
		Caller        string      `json:"caller"`
		APIMajor      int         `json:"apiMajor"`
		Method        string      `json:"method"`
		RouteTemplate string      `json:"routeTemplate"`
		PathParams    []pathParam `json:"pathParams"`
		Key           string      `json:"key"`
	}{
		Tenant: input.Tenant, Caller: input.Caller, APIMajor: input.APIMajor,
		Method: strings.ToUpper(input.Method), RouteTemplate: input.RouteTemplate,
		PathParams: params, Key: string(input.Key),
	})
	if err != nil {
		return Scope{}, fmt.Errorf("idempotency: encode scope: %w", err)
	}
	digest := sha256.Sum256(canonical)
	return Scope{id: hex.EncodeToString(digest[:])}, nil
}

// ID returns the opaque lower-case SHA-256 scope key used by Store.
func (scope Scope) ID() string { return scope.id }

// State is the durable idempotency record state.
type State string

const (
	InProgress State = "IN_PROGRESS"
	Succeeded  State = "SUCCEEDED"
	Failed     State = "FAILED"
)

// Result is a stable business result. Data is held as an immutable JSON string
// so copying Result cannot alias a caller-owned slice or map.
type Result struct {
	httpStatus int
	data       string
	location   string
	etag       string
}

// NewResult snapshots stable JSON data and response metadata.
func NewResult(httpStatus int, data any, location, etag string) (Result, error) {
	switch httpStatus {
	case 200, 201, 202, 204:
	default:
		return Result{}, fmt.Errorf("idempotency: result status %d is not replayable", httpStatus)
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return Result{}, fmt.Errorf("idempotency: encode result data: %w", err)
	}
	return Result{httpStatus: httpStatus, data: string(encoded), location: location, etag: etag}, nil
}

func (result Result) HTTPStatus() int  { return result.httpStatus }
func (result Result) Location() string { return result.location }
func (result Result) ETag() string     { return result.etag }

// Data returns a newly allocated JSON snapshot on every call.
func (result Result) Data() json.RawMessage { return json.RawMessage(result.data) }

// Record is the durable state returned by Store.
type Record struct {
	ScopeID     string
	Fingerprint Fingerprint
	State       State
	Result      Result
	ExpiresAt   time.Time
}

// Reservation requests an atomic IN_PROGRESS placeholder.
type Reservation struct {
	ScopeID     string
	Fingerprint Fingerprint
	ExpiresAt   time.Time
}

// ReserveResult distinguishes a newly created placeholder from an existing record.
type ReserveResult struct {
	Created bool
	Record  Record
}

// Completion conditionally changes the matching IN_PROGRESS record to SUCCEEDED.
type Completion struct {
	ScopeID     string
	Fingerprint Fingerprint
	Result      Result
}

// Failure conditionally changes the matching IN_PROGRESS record to FAILED.
// Callers may use it only after proving that no side effect was committed.
type Failure struct {
	ScopeID     string
	Fingerprint Fingerprint
}
