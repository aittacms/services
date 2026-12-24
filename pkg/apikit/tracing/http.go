package tracing

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

type responseStateKey struct{}

type responseState struct{ code string }

// ResponseObservation describes the final result of the current HTTP hop.
type ResponseObservation struct {
	TraceID    string
	SpanID     string
	HTTPStatus int
	Code       string
	LatencyMs  int64
}

// Observer records the final status, protocol code, and latency of an HTTP hop.
type Observer interface {
	Observe(context.Context, ResponseObservation)
}

// ObserverFunc adapts a function to Observer.
type ObserverFunc func(context.Context, ResponseObservation)

// Observe implements Observer.
func (observe ObserverFunc) Observe(ctx context.Context, result ResponseObservation) {
	observe(ctx, result)
}

// SetResponseCode lets a response writer publish the final envelope code to
// the outer tracing observer without coupling the packages together.
func SetResponseCode(ctx context.Context, code string) {
	if state, ok := ctx.Value(responseStateKey{}).(*responseState); ok {
		state.code = code
	}
}

// Middleware starts a server span, publishes X-Trace-ID before response
// headers are committed, and preserves the context for downstream writers.
func Middleware(next http.Handler) http.Handler {
	return NewMiddleware(nil)(next)
}

// NewMiddleware returns tracing middleware with an optional final observer.
func NewMiddleware(observer Observer) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			ctx, err := StartServerSpan(request.Context(), request.Header)
			if err != nil {
				http.Error(writer, "unable to create trace context", http.StatusInternalServerError)
				return
			}
			state := &responseState{}
			ctx = context.WithValue(ctx, responseStateKey{}, state)
			writer.Header().Set(TraceIDHeader, TraceID(ctx))
			observed := &observedWriter{ResponseWriter: writer}
			started := time.Now()
			completed := false
			if observer != nil {
				defer func() {
					status := observed.status
					if status == 0 && completed {
						status = http.StatusOK
					} else if status == 0 {
						status = http.StatusInternalServerError
					}
					span, _ := FromContext(ctx)
					observer.Observe(ctx, ResponseObservation{
						TraceID: span.TraceID(), HTTPStatus: status, SpanID: span.SpanID(),
						Code: state.code, LatencyMs: time.Since(started).Milliseconds(),
					})
				}()
			}
			next.ServeHTTP(observed, request.WithContext(ctx))
			completed = true
		})
	}
}

// Transport injects a new client span into every outbound HTTP request.
type Transport struct {
	Base http.RoundTripper
}

// RoundTrip implements http.RoundTripper without mutating the caller's request.
func (transport Transport) RoundTrip(request *http.Request) (*http.Response, error) {
	base := transport.Base
	if base == nil {
		base = http.DefaultTransport
	}
	cloned := request.Clone(request.Context())
	cloned.Header = request.Header.Clone()
	ctx, err := Inject(cloned.Context(), cloned.Header)
	if err != nil {
		return nil, fmt.Errorf("tracing: inject outbound context: %w", err)
	}
	return base.RoundTrip(cloned.WithContext(ctx))
}

type observedWriter struct {
	http.ResponseWriter
	status int
}

func (writer *observedWriter) WriteHeader(status int) {
	if writer.status != 0 {
		return
	}
	writer.status = status
	writer.ResponseWriter.WriteHeader(status)
}

func (writer *observedWriter) Write(body []byte) (int, error) {
	if writer.status == 0 {
		writer.WriteHeader(http.StatusOK)
	}
	return writer.ResponseWriter.Write(body)
}

func (writer *observedWriter) Unwrap() http.ResponseWriter { return writer.ResponseWriter }

func (writer *observedWriter) Flush() {
	if writer.status == 0 {
		writer.WriteHeader(http.StatusOK)
	}
	_ = http.NewResponseController(writer.ResponseWriter).Flush()
}

func (writer *observedWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(writer.ResponseWriter).Hijack()
}

func (writer *observedWriter) ReadFrom(reader io.Reader) (int64, error) {
	if writer.status == 0 {
		writer.WriteHeader(http.StatusOK)
	}
	if readerFrom, ok := writer.ResponseWriter.(io.ReaderFrom); ok {
		return readerFrom.ReadFrom(reader)
	}
	return io.Copy(struct{ io.Writer }{writer.ResponseWriter}, reader)
}
