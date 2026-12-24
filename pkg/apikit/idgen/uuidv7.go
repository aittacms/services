// Package idgen provides identifiers shared by API infrastructure packages.
package idgen

import (
	"errors"
	"fmt"

	"github.com/google/uuid"
)

var errInvalidUUIDv7 = errors.New("idgen: invalid UUID v7")

// NewUUIDv7 returns a canonical, lower-case UUID v7.
func NewUUIDv7() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("idgen: generate UUID v7: %w", err)
	}
	return id.String(), nil
}

// MustNewUUIDv7 is NewUUIDv7 but panics if the operating system's secure
// random source cannot be read.
func MustNewUUIDv7() string {
	id, err := NewUUIDv7()
	if err != nil {
		panic(err)
	}
	return id
}

// ValidateUUIDv7 validates canonical lower-case UUID v7 text, including its
// RFC 9562 version and variant bits.
func ValidateUUIDv7(id string) error {
	if len(id) != 36 {
		return errInvalidUUIDv7
	}
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		return errInvalidUUIDv7
	}
	if parsed.Version() != uuid.Version(7) || parsed.Variant() != uuid.RFC4122 {
		return errInvalidUUIDv7
	}
	return nil
}

// IsUUIDv7 reports whether id is canonical lower-case UUID v7 text.
func IsUUIDv7(id string) bool {
	return ValidateUUIDv7(id) == nil
}
