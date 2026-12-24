// Package tracing owns HTTP trace and span identifiers for aittacms.
package tracing

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"

	"github.com/aittacms/services/pkg/apikit/idgen"
)

const (
	// TraceParentHeader is the W3C Trace Context propagation header.
	TraceParentHeader = "traceparent"
	// TraceStateHeader is the W3C vendor state propagation header.
	TraceStateHeader = "tracestate"
	// TraceIDHeader exposes the canonical UUID trace identifier to callers.
	TraceIDHeader = "X-Trace-ID"
)

type contextKey struct{}

// SpanContext is immutable trace context for one HTTP hop.
type SpanContext struct {
	traceID    string
	spanID     string
	traceFlags string
	traceState string
}

// TraceID returns the externally visible canonical UUID v7 identifier.
func (span SpanContext) TraceID() string { return span.traceID }

// SpanID returns this hop's lower-case 16-character W3C parent-id.
func (span SpanContext) SpanID() string { return span.spanID }

// TraceFlags returns the two lower-case hexadecimal W3C trace flags.
func (span SpanContext) TraceFlags() string { return span.traceFlags }

// TraceState returns a validated tracestate value or an empty string.
func (span SpanContext) TraceState() string { return span.traceState }

// TraceParent returns this hop's W3C traceparent value.
func (span SpanContext) TraceParent() string {
	return "00-" + UUIDToW3CTraceID(span.traceID) + "-" + span.spanID + "-" + span.traceFlags
}

// FromContext returns the current HTTP hop's span context.
func FromContext(ctx context.Context) (SpanContext, bool) {
	span, ok := ctx.Value(contextKey{}).(SpanContext)
	return span, ok
}

// TraceID returns the current externally visible trace ID, or an empty string.
func TraceID(ctx context.Context) string {
	span, _ := FromContext(ctx)
	return span.TraceID()
}

// SpanID returns the current hop's span ID, or an empty string.
func SpanID(ctx context.Context) string {
	span, _ := FromContext(ctx)
	return span.SpanID()
}

// TraceParent returns the current hop's W3C traceparent, or an empty string.
func TraceParent(ctx context.Context) string {
	span, ok := FromContext(ctx)
	if !ok {
		return ""
	}
	return span.TraceParent()
}

// UUIDToW3CTraceID removes separators from a canonical UUID trace ID.
func UUIDToW3CTraceID(id string) string { return strings.ReplaceAll(id, "-", "") }

func withSpan(ctx context.Context, span SpanContext) context.Context {
	return context.WithValue(ctx, contextKey{}, span)
}

func newTrace() (SpanContext, error) {
	traceID, err := idgen.NewUUIDv7()
	if err != nil {
		return SpanContext{}, err
	}
	spanID, err := newSpanID()
	if err != nil {
		return SpanContext{}, err
	}
	return SpanContext{traceID: traceID, spanID: spanID, traceFlags: "01"}, nil
}

func childSpan(parent SpanContext) (SpanContext, error) {
	spanID, err := newSpanID()
	if err != nil {
		return SpanContext{}, err
	}
	parent.spanID = spanID
	return parent, nil
}

func newSpanID() (string, error) {
	var raw [8]byte
	for {
		if _, err := rand.Read(raw[:]); err != nil {
			return "", err
		}
		var nonzero byte
		for _, value := range raw {
			nonzero |= value
		}
		if nonzero != 0 {
			return hex.EncodeToString(raw[:]), nil
		}
	}
}
