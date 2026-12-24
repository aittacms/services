package apperror

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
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

func TestRegistryMatchesCanonicalContract(t *testing.T) {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test source path")
	}
	contractPath := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../contracts/api-contract/contract.json"))
	raw, err := os.ReadFile(contractPath)
	if err != nil {
		t.Fatalf("read canonical contract: %v", err)
	}
	var contract contractFile
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("decode canonical contract: %v", err)
	}
	if len(registry) != len(contract.Errors) {
		t.Fatalf("registry has %d definitions; contract has %d", len(registry), len(contract.Errors))
	}
	for _, expected := range contract.Errors {
		if expected.Deprecated {
			t.Fatalf("deprecated error %s requires an explicit projection policy", expected.Code)
		}
		actual, found := registry[expected.Code]
		if !found {
			t.Errorf("contract error %s missing from registry", expected.Code)
			continue
		}
		if actual.HTTPStatus != expected.HTTPStatus || actual.DefaultMessage != expected.DefaultMessage || actual.Retryable != expected.Retryable || actual.Owner != expected.Owner {
			t.Errorf("registry mismatch for %s: got %+v; contract status=%d message=%q retryable=%t owner=%q", expected.Code, actual, expected.HTTPStatus, expected.DefaultMessage, expected.Retryable, expected.Owner)
		}
	}
}
