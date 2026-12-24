package apperror

import "fmt"

// DetailType is a public failure detail category.
type DetailType string

const (
	DetailValidation DetailType = "validation"
	DetailConflict   DetailType = "conflict"
)

// ErrorDetail describes one safe, client-visible validation or conflict.
type ErrorDetail struct {
	Type    DetailType `json:"type"`
	Field   string     `json:"field,omitempty"`
	Reason  string     `json:"reason"`
	Message string     `json:"message"`
}

// AppError carries only an error code, safe details, and an internal cause.
// HTTP status and client message are always derived from the registry.
type AppError struct {
	Code    string
	Details []ErrorDetail
	Cause   error
}

// New constructs an AppError. Unknown codes remain constructible for adapter
// boundaries but WriteError safely degrades them to COMMON_INTERNAL_ERROR.
func New(code string, cause error, details ...ErrorDetail) *AppError {
	return &AppError{Code: code, Details: append([]ErrorDetail(nil), details...), Cause: cause}
}

func (err *AppError) Error() string {
	if err == nil {
		return "<nil>"
	}
	if err.Cause != nil {
		return fmt.Sprintf("%s: %v", err.Code, err.Cause)
	}
	return err.Code
}

// Unwrap exposes Cause only to internal errors.Is/errors.As processing.
func (err *AppError) Unwrap() error {
	if err == nil {
		return nil
	}
	return err.Cause
}

// IsJSONPointer reports whether value is an RFC 6901 JSON Pointer. Empty is
// accepted because ErrorDetail.field is optional.
func IsJSONPointer(value string) bool {
	if value == "" {
		return true
	}
	if value[0] != '/' {
		return false
	}
	for index := 0; index < len(value); index++ {
		if value[index] != '~' {
			continue
		}
		if index+1 >= len(value) || value[index+1] != '0' && value[index+1] != '1' {
			return false
		}
		index++
	}
	return true
}

func validDetails(details []ErrorDetail) bool {
	for _, detail := range details {
		if detail.Type != DetailValidation && detail.Type != DetailConflict {
			return false
		}
		if !IsJSONPointer(detail.Field) || detail.Reason == "" || detail.Message == "" {
			return false
		}
	}
	return true
}
