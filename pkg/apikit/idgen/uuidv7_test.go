package idgen_test

import (
	"regexp"
	"testing"
	"time"

	"github.com/aittacms/services/pkg/apikit/idgen"
)

func TestNewUUIDv7(t *testing.T) {
	before := time.Now().UnixMilli()
	id, err := idgen.NewUUIDv7()
	if err != nil {
		t.Fatal(err)
	}
	after := time.Now().UnixMilli()

	pattern := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if !pattern.MatchString(id) {
		t.Fatalf("NewUUIDv7() = %q", id)
	}
	if err := idgen.ValidateUUIDv7(id); err != nil {
		t.Fatalf("ValidateUUIDv7(%q): %v", id, err)
	}

	// The first 48 bits encode Unix epoch milliseconds.
	var timestamp int64
	for _, offset := range []int{0, 2, 4, 6, 9, 11} {
		timestamp = timestamp<<8 | int64(mustHexByte(t, id[offset:offset+2]))
	}
	if timestamp < before || timestamp > after {
		t.Fatalf("UUID timestamp %d outside generation window [%d, %d]", timestamp, before, after)
	}
}

func TestValidateUUIDv7RejectsNonCanonicalValues(t *testing.T) {
	tests := []string{
		"",
		"00000000-0000-7000-8000-00000000000",
		"018F22B2-7E6A-7CCB-8F3A-7A30C554D11E",
		"018f22b2-7e6a-6ccb-8f3a-7a30c554d11e",
		"018f22b2-7e6a-7ccb-7f3a-7a30c554d11e",
		"018f22b2_7e6a-7ccb-8f3a-7a30c554d11e",
	}
	for _, value := range tests {
		if idgen.IsUUIDv7(value) {
			t.Errorf("IsUUIDv7(%q) = true", value)
		}
	}
}

func mustHexByte(t *testing.T, value string) byte {
	t.Helper()
	var result byte
	for i := range value {
		result <<= 4
		switch {
		case value[i] >= '0' && value[i] <= '9':
			result |= value[i] - '0'
		case value[i] >= 'a' && value[i] <= 'f':
			result |= value[i] - 'a' + 10
		default:
			t.Fatalf("invalid hexadecimal byte %q", value)
		}
	}
	return result
}
