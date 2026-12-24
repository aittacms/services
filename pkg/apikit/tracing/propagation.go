package tracing

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/aittacms/services/pkg/apikit/idgen"
)

var errInvalidTraceParent = errors.New("tracing: invalid traceparent")

// ParseTraceParent accepts W3C version 00 traceparent values only when their
// trace-id is also a UUID v7 with the RFC variant required by this project.
func ParseTraceParent(value string) (SpanContext, error) {
	if len(value) != 55 || value[2] != '-' || value[35] != '-' || value[52] != '-' || value[:2] != "00" {
		return SpanContext{}, errInvalidTraceParent
	}
	traceIDHex := value[3:35]
	parentID := value[36:52]
	flags := value[53:55]
	if !isLowerHex(traceIDHex) || !isLowerHex(parentID) || !isLowerHex(flags) || allZero(traceIDHex) || allZero(parentID) {
		return SpanContext{}, errInvalidTraceParent
	}

	traceID := traceIDHex[:8] + "-" + traceIDHex[8:12] + "-" + traceIDHex[12:16] + "-" + traceIDHex[16:20] + "-" + traceIDHex[20:]
	if !idgen.IsUUIDv7(traceID) {
		return SpanContext{}, errInvalidTraceParent
	}
	return SpanContext{traceID: traceID, spanID: parentID, traceFlags: flags}, nil
}

// StartServerSpan continues an accepted incoming trace or creates a UUID v7
// trace, and always creates a fresh span for this HTTP hop.
func StartServerSpan(ctx context.Context, header http.Header) (context.Context, error) {
	parent, err := ParseTraceParent(header.Get(TraceParentHeader))
	if err != nil {
		span, createErr := newTrace()
		if createErr != nil {
			return ctx, createErr
		}
		return withSpan(ctx, span), nil
	}
	if state := header.Get(TraceStateHeader); ValidTraceState(state) {
		parent.traceState = state
	}
	span, err := childSpan(parent)
	if err != nil {
		return ctx, err
	}
	return withSpan(ctx, span), nil
}

// Inject creates a client span and writes its W3C headers. The returned
// context contains that client span and should be attached to the request.
func Inject(ctx context.Context, header http.Header) (context.Context, error) {
	parent, ok := FromContext(ctx)
	if !ok {
		var err error
		parent, err = newTrace()
		if err != nil {
			return ctx, err
		}
	}
	span, err := childSpan(parent)
	if err != nil {
		return ctx, err
	}
	header.Set(TraceParentHeader, span.TraceParent())
	if span.traceState == "" {
		header.Del(TraceStateHeader)
	} else {
		header.Set(TraceStateHeader, span.traceState)
	}
	return withSpan(ctx, span), nil
}

// ValidTraceState applies the W3C list size, member count, key, value, and
// duplicate-key restrictions. An absent tracestate is not a value to forward.
func ValidTraceState(value string) bool {
	if value == "" || len(value) > 512 {
		return false
	}
	members := strings.Split(value, ",")
	if len(members) > 32 {
		return false
	}
	seen := make(map[string]struct{}, len(members))
	for _, member := range members {
		member = strings.TrimLeft(member, " \t")
		separator := strings.IndexByte(member, '=')
		if separator <= 0 || separator == len(member)-1 {
			return false
		}
		key := strings.Trim(member[:separator], " \t")
		stateValue := strings.TrimLeft(member[separator+1:], " \t")
		if !validTraceStateKey(key) || !validTraceStateValue(stateValue) {
			return false
		}
		if _, exists := seen[key]; exists {
			return false
		}
		seen[key] = struct{}{}
	}
	return true
}

func validTraceStateKey(key string) bool {
	if len(key) == 0 || len(key) > 256 {
		return false
	}
	if at := strings.IndexByte(key, '@'); at >= 0 {
		if strings.Count(key, "@") != 1 || at == 0 || at > 241 || len(key)-at-1 == 0 || len(key)-at-1 > 14 {
			return false
		}
		return validTenant(key[:at]) && validSimpleKey(key[at+1:])
	}
	return validSimpleKey(key)
}

func validTenant(value string) bool {
	if !isLowerAlphaNumeric(value[0]) {
		return false
	}
	for i := 1; i < len(value); i++ {
		if !isKeyChar(value[i]) {
			return false
		}
	}
	return true
}

func validSimpleKey(value string) bool {
	if len(value) == 0 || value[0] < 'a' || value[0] > 'z' {
		return false
	}
	for i := 1; i < len(value); i++ {
		if !isKeyChar(value[i]) {
			return false
		}
	}
	return true
}

func validTraceStateValue(value string) bool {
	if len(value) == 0 || len(value) > 256 || value[len(value)-1] == ' ' {
		return false
	}
	for i := range value {
		if value[i] < 0x20 || value[i] > 0x7e || value[i] == ',' || value[i] == '=' {
			return false
		}
	}
	return true
}

func isKeyChar(value byte) bool {
	return isLowerAlphaNumeric(value) || value == '_' || value == '-' || value == '*' || value == '/'
}

func isLowerAlphaNumeric(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= '0' && value <= '9'
}

func isLowerHex(value string) bool {
	for i := range value {
		if !(value[i] >= '0' && value[i] <= '9' || value[i] >= 'a' && value[i] <= 'f') {
			return false
		}
	}
	return true
}

func allZero(value string) bool {
	return strings.Trim(value, "0") == ""
}
