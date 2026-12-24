package idempotency

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/aittacms/services/pkg/apikit/apperror"
)

const (
	DefaultRetryAfter = 2 * time.Second
	MaxRetryAfter     = 30 * time.Second
)

var (
	// ErrInvalidRetryAfter identifies a delay outside the controlled policy.
	ErrInvalidRetryAfter = errors.New("idempotency: invalid Retry-After")
	// ErrOutcomeNotWritable identifies success/replay/failed outcomes that must
	// not be passed to the idempotency conflict error writer.
	ErrOutcomeNotWritable = errors.New("idempotency: outcome is not an HTTP conflict")
)

// RetryAfter is a validated integer-second retry delay. Its zero value uses
// DefaultRetryAfter, so callers cannot construct a negative or excessive value.
type RetryAfter struct{ seconds int }

// NewRetryAfter rounds a positive duration up to whole seconds and rejects
// delays beyond MaxRetryAfter.
func NewRetryAfter(delay time.Duration) (RetryAfter, error) {
	if delay <= 0 || delay > MaxRetryAfter {
		return RetryAfter{}, fmt.Errorf("%w: %s", ErrInvalidRetryAfter, delay)
	}
	seconds := int((delay + time.Second - 1) / time.Second)
	if time.Duration(seconds)*time.Second > MaxRetryAfter {
		return RetryAfter{}, fmt.Errorf("%w: %s", ErrInvalidRetryAfter, delay)
	}
	return RetryAfter{seconds: seconds}, nil
}

// Seconds returns the controlled HTTP delta-seconds value.
func (retry RetryAfter) Seconds() int {
	if retry.seconds == 0 {
		return int(DefaultRetryAfter / time.Second)
	}
	return retry.seconds
}

// WriteOutcomeError maps only conflict and in-progress outcomes through the
// apperror registry. It never serializes Outcome.Record, scope, or fingerprint.
func WriteOutcomeError(
	ctx context.Context,
	writer http.ResponseWriter,
	outcome Outcome,
	retryAfter RetryAfter,
) error {
	switch outcome.Kind {
	case Conflict:
		writer.Header().Del("Retry-After")
		apperror.WriteError(ctx, writer, apperror.New(apperror.CodeIdempotencyConflict, nil))
	case AlreadyRunning:
		writer.Header().Set("Retry-After", strconv.Itoa(retryAfter.Seconds()))
		apperror.WriteError(ctx, writer, apperror.New(apperror.CodeIdempotencyInProgress, nil))
	default:
		return fmt.Errorf("%w: %s", ErrOutcomeNotWritable, outcome.Kind)
	}
	return nil
}
