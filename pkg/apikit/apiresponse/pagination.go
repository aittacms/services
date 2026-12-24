package apiresponse

import (
	"errors"
	"fmt"
	"net/http"
)

const (
	// DefaultPageSize is used when the requested page size is zero.
	DefaultPageSize = 20
	// MaxPageSize is the shared upper bound for page-number pagination.
	MaxPageSize = 100
	// ValidationFailedCode is the apperror integration code for invalid input.
	ValidationFailedCode = "COMMON_VALIDATION_FAILED"
)

// ErrInvalidPagination identifies pagination input that must map to a 422
// validation response at the apperror integration boundary.
var ErrInvalidPagination = errors.New("apiresponse: invalid pagination")

// PaginationMeta is serialized under meta.pagination.
type PaginationMeta struct {
	Page       int   `json:"page"`
	PageSize   int   `json:"pageSize"`
	Total      int64 `json:"total"`
	TotalPages int64 `json:"totalPages"`
}

// PaginationValidationError is the stable boundary consumed by apperror. It
// does not write a failure response or duplicate the apperror registry.
type PaginationValidationError struct {
	Field  string
	Reason string
}

func (err *PaginationValidationError) Error() string {
	return fmt.Sprintf("%s: %s: %s", ErrInvalidPagination, err.Field, err.Reason)
}

// Is lets callers use errors.Is(err, ErrInvalidPagination).
func (err *PaginationValidationError) Is(target error) bool {
	return target == ErrInvalidPagination
}

// Code returns the canonical validation code expected from apperror.
func (err *PaginationValidationError) Code() string { return ValidationFailedCode }

// HTTPStatus returns the status expected from apperror.
func (err *PaginationValidationError) HTTPStatus() int { return http.StatusUnprocessableEntity }

// NewPaginationMeta applies page-number defaults and validates shared bounds.
// A zero page becomes page 1 and a zero pageSize becomes DefaultPageSize.
func NewPaginationMeta(page, pageSize int, total int64) (PaginationMeta, error) {
	if page == 0 {
		page = 1
	}
	if pageSize == 0 {
		pageSize = DefaultPageSize
	}
	if page < 1 {
		return PaginationMeta{}, &PaginationValidationError{Field: "/page", Reason: "must be greater than or equal to 1"}
	}
	if pageSize < 1 {
		return PaginationMeta{}, &PaginationValidationError{Field: "/pageSize", Reason: "must be greater than or equal to 1"}
	}
	if pageSize > MaxPageSize {
		return PaginationMeta{}, &PaginationValidationError{Field: "/pageSize", Reason: "must be less than or equal to 100"}
	}
	if total < 0 {
		return PaginationMeta{}, &PaginationValidationError{Field: "/total", Reason: "must be greater than or equal to 0"}
	}

	totalPages := total / int64(pageSize)
	if total%int64(pageSize) != 0 {
		totalPages++
	}
	return PaginationMeta{Page: page, PageSize: pageSize, Total: total, TotalPages: totalPages}, nil
}
