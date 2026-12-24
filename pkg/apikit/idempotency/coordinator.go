package idempotency

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/aittacms/services/pkg/apikit/apiresponse"
)

// Store implementations must make Reserve, Complete, and Fail atomic. Complete
// and Fail must compare both scope and fingerprint against IN_PROGRESS.
type Store interface {
	Reserve(context.Context, Reservation) (ReserveResult, error)
	Load(context.Context, string) (Record, bool, error)
	Complete(context.Context, Completion) error
	Fail(context.Context, Failure) error
}

// OutcomeKind is a storage decision for the caller. JSO-237 maps conflict and
// in-progress outcomes to public errors without changing this contract.
type OutcomeKind string

const (
	Executed         OutcomeKind = "EXECUTED"
	Replayed         OutcomeKind = "REPLAYED"
	Conflict         OutcomeKind = "CONFLICT"
	AlreadyRunning   OutcomeKind = "IN_PROGRESS"
	PreviouslyFailed OutcomeKind = "FAILED"
)

// Outcome is the result of one orchestration attempt.
type Outcome struct {
	Kind   OutcomeKind
	Result Result
	Record Record
}

// Effect performs the business side effect for a newly reserved scope.
type Effect func(context.Context) (Result, error)

// Coordinator performs atomic reservation and successful-result replay.
type Coordinator struct {
	store Store
	ttl   time.Duration
	now   func() time.Time
}

// NewCoordinator uses DefaultTTL when ttl is zero and rejects shorter TTLs.
func NewCoordinator(store Store, ttl time.Duration) (*Coordinator, error) {
	if store == nil {
		return nil, errors.New("idempotency: store is required")
	}
	if ttl == 0 {
		ttl = DefaultTTL
	}
	if ttl < DefaultTTL {
		return nil, fmt.Errorf("idempotency: TTL %s is shorter than %s", ttl, DefaultTTL)
	}
	return &Coordinator{store: store, ttl: ttl, now: time.Now}, nil
}

// Execute runs effect only for a new reservation. An effect or completion
// error leaves the record IN_PROGRESS because the side-effect result is unknown.
func (coordinator *Coordinator) Execute(
	ctx context.Context,
	scope Scope,
	fingerprint Fingerprint,
	effect Effect,
) (Outcome, error) {
	if coordinator == nil || coordinator.store == nil || scope.ID() == "" || fingerprint == "" || effect == nil {
		return Outcome{}, errors.New("idempotency: coordinator arguments are incomplete")
	}
	reserved, err := coordinator.store.Reserve(ctx, Reservation{
		ScopeID: scope.ID(), Fingerprint: fingerprint, ExpiresAt: coordinator.now().Add(coordinator.ttl),
	})
	if err != nil {
		return Outcome{}, fmt.Errorf("idempotency: reserve: %w", err)
	}
	if !reserved.Created {
		if reserved.Record.Fingerprint != fingerprint {
			return Outcome{Kind: Conflict, Record: reserved.Record}, nil
		}
		switch reserved.Record.State {
		case Succeeded:
			return Outcome{Kind: Replayed, Result: reserved.Record.Result, Record: reserved.Record}, nil
		case InProgress:
			return Outcome{Kind: AlreadyRunning, Record: reserved.Record}, nil
		case Failed:
			return Outcome{Kind: PreviouslyFailed, Record: reserved.Record}, nil
		default:
			return Outcome{}, fmt.Errorf("idempotency: store returned invalid state %q", reserved.Record.State)
		}
	}

	result, err := effect(ctx)
	if err != nil {
		return Outcome{}, err
	}
	if err := coordinator.store.Complete(ctx, Completion{
		ScopeID: scope.ID(), Fingerprint: fingerprint, Result: result,
	}); err != nil {
		return Outcome{}, fmt.Errorf("idempotency: complete: %w", err)
	}
	return Outcome{Kind: Executed, Result: result}, nil
}

// WriteResult reassembles a stable result with the current request trace ID.
// It supports JSON success statuses plus strict 204 and never reuses an old envelope.
func WriteResult(ctx context.Context, writer http.ResponseWriter, result Result) error {
	if result.ETag() != "" {
		writer.Header().Set("ETag", result.ETag())
	}
	if result.Location() != "" {
		writer.Header().Set("Location", result.Location())
	}
	switch result.HTTPStatus() {
	case http.StatusOK:
		apiresponse.OK(ctx, writer, result.Data())
	case http.StatusCreated:
		apiresponse.Created(ctx, writer, result.Location(), result.Data())
	case http.StatusAccepted:
		apiresponse.Accepted(ctx, writer, result.Data())
	case http.StatusNoContent:
		apiresponse.NoContent(ctx, writer)
	default:
		return fmt.Errorf("idempotency: unsupported replay status %d", result.HTTPStatus())
	}
	return nil
}
