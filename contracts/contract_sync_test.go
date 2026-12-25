package contracts_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/aittacms/apikit/apperror"
	"github.com/aittacms/apikit/cors"
)

type contractFile struct {
	Errors []struct {
		Code           string `json:"code"`
		HTTPStatus     int    `json:"httpStatus"`
		DefaultMessage string `json:"defaultMessage"`
		Retryable      bool   `json:"retryable"`
		Owner          string `json:"owner"`
		Deprecated     bool   `json:"deprecated"`
	} `json:"errors"`
}

type protocolFile struct {
	Headers []struct {
		Name        string `json:"name"`
		CORSExposed bool   `json:"corsExposed"`
	} `json:"headers"`
}

func contractDir(t *testing.T) string {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test source path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(source), "api-contract"))
}

func TestRegistryMatchesCanonicalContract(t *testing.T) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(contractDir(t), "contract.json"))
	if err != nil {
		t.Fatalf("read canonical contract: %v", err)
	}
	var contract contractFile
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("decode canonical contract: %v", err)
	}
	allDefs := apperror.All()
	if len(allDefs) != len(contract.Errors) {
		t.Fatalf("registry has %d definitions; contract has %d", len(allDefs), len(contract.Errors))
	}
	for _, expected := range contract.Errors {
		if expected.Deprecated {
			t.Fatalf("deprecated error %s requires an explicit projection policy", expected.Code)
		}
		actual, found := apperror.Lookup(expected.Code)
		if !found {
			t.Errorf("contract error %s missing from registry", expected.Code)
			continue
		}
		if actual.HTTPStatus != expected.HTTPStatus || actual.DefaultMessage != expected.DefaultMessage || actual.Retryable != expected.Retryable || actual.Owner != expected.Owner {
			t.Errorf("registry mismatch for %s: got %+v; contract status=%d message=%q retryable=%t owner=%q", expected.Code, actual, expected.HTTPStatus, expected.DefaultMessage, expected.Retryable, expected.Owner)
		}
	}
}

func TestCORSExposedHeadersMatchCanonicalProtocol(t *testing.T) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(contractDir(t), "protocol.json"))
	if err != nil {
		t.Fatalf("read canonical protocol: %v", err)
	}
	var protocol protocolFile
	if err := json.Unmarshal(raw, &protocol); err != nil {
		t.Fatalf("decode canonical protocol: %v", err)
	}
	var expected []string
	for _, h := range protocol.Headers {
		if h.CORSExposed {
			expected = append(expected, h.Name)
		}
	}
	actual := cors.DefaultExposedHeaders()
	if !slices.Equal(actual, expected) {
		t.Fatalf("cors.DefaultExposedHeaders() = %v; protocol.json corsExposed headers = %v", actual, expected)
	}
}
