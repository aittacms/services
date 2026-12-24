package apperror

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
)

// PanicReport is internal diagnostic context. Its Value must never be copied
// into a client response by an observer.
type PanicReport struct {
	Value           any
	ResponseStarted bool
}

// PanicObserver receives recovered panic diagnostics for internal reporting.
type PanicObserver interface {
	ObservePanic(context.Context, PanicReport)
}

// PanicObserverFunc adapts a function to PanicObserver.
type PanicObserverFunc func(context.Context, PanicReport)

func (observe PanicObserverFunc) ObservePanic(ctx context.Context, report PanicReport) {
	observe(ctx, report)
}

// Recover converts a panic before response commitment into the safe internal
// Failure envelope. It must run inside tracing middleware so the request
// context already owns the current trace ID.
func Recover(next http.Handler) http.Handler {
	return RecoverWithObserver(nil)(next)
}

// RecoverWithObserver adds internal panic reporting. Once a response has
// started, it does not append or replace bytes and simply terminates the handler.
func RecoverWithObserver(observer PanicObserver) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			tracked := &commitTrackingWriter{ResponseWriter: writer}
			defer func() {
				value := recover()
				if value == nil {
					return
				}
				report := PanicReport{Value: value, ResponseStarted: tracked.started}
				if observer != nil {
					observer.ObservePanic(request.Context(), report)
				}
				if !tracked.started {
					WriteError(request.Context(), tracked, nil)
				}
			}()
			next.ServeHTTP(tracked, request)
		})
	}
}

type commitTrackingWriter struct {
	http.ResponseWriter
	started bool
}

func (writer *commitTrackingWriter) WriteHeader(status int) {
	if writer.started {
		return
	}
	writer.started = true
	writer.ResponseWriter.WriteHeader(status)
}

func (writer *commitTrackingWriter) Write(body []byte) (int, error) {
	if !writer.started {
		writer.WriteHeader(http.StatusOK)
	}
	return writer.ResponseWriter.Write(body)
}

func (writer *commitTrackingWriter) Unwrap() http.ResponseWriter { return writer.ResponseWriter }

func (writer *commitTrackingWriter) Flush() {
	if !writer.started {
		writer.WriteHeader(http.StatusOK)
	}
	_ = http.NewResponseController(writer.ResponseWriter).Flush()
}

func (writer *commitTrackingWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	connection, buffered, err := http.NewResponseController(writer.ResponseWriter).Hijack()
	if err == nil {
		writer.started = true
	}
	return connection, buffered, err
}

func (writer *commitTrackingWriter) ReadFrom(reader io.Reader) (int64, error) {
	if !writer.started {
		writer.WriteHeader(http.StatusOK)
	}
	if readerFrom, ok := writer.ResponseWriter.(io.ReaderFrom); ok {
		return readerFrom.ReadFrom(reader)
	}
	return io.Copy(struct{ io.Writer }{writer.ResponseWriter}, reader)
}
