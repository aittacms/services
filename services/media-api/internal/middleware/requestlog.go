package middleware

import (
	"context"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"

	"github.com/aittacms/services/pkg/apikit/apperror"
	"github.com/aittacms/services/pkg/apikit/tracing"
	"github.com/zeromicro/go-zero/core/logx"
)

const logSchemaVersion = 1

type requestMetadataKey struct{}

type requestMetadata struct {
	method string
	route  string
}

// WithRequestMetadata adds only allowlisted request metadata to the context.
// It deliberately never reads headers, query strings, bodies, or remote user
// data because those surfaces may contain credentials or file bytes.
func WithRequestMetadata(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		metadata := requestMetadata{
			method: request.Method,
			route:  routeTemplate(request.URL.Path),
		}
		ctx := context.WithValue(request.Context(), requestMetadataKey{}, metadata)
		next.ServeHTTP(writer, request.WithContext(ctx))
	})
}

// RequestObserver records one structured completion event for every request.
// 4xx and 5xx responses use logx's error channel so failed requests are visible
// without enabling go-zero's request-dump logger.
type RequestObserver struct{}

func (RequestObserver) Observe(ctx context.Context, result tracing.ResponseObservation) {
	metadata, _ := ctx.Value(requestMetadataKey{}).(requestMetadata)
	fields := []logx.LogField{
		logx.Field("event.name", "http.server.request.completed"),
		logx.Field("log.schema_version", logSchemaVersion),
		logx.Field("http.request.method", metadata.method),
		logx.Field("http.route", metadata.route),
		logx.Field("http.response.status_code", result.HTTPStatus),
		logx.Field("server.duration_ms", result.LatencyMs),
		logx.Field("trace_id", result.TraceID),
		logx.Field("span_id", result.SpanID),
	}
	if result.Code != "" {
		fields = append(fields, logx.Field("app.error.code", result.Code))
	}
	logger := logx.WithContext(ctx)
	if result.HTTPStatus >= http.StatusBadRequest {
		logger.Errorw("http request completed with error", fields...)
		return
	}
	logger.Infow("http request completed", fields...)
}

// PanicObserver records safe diagnostic metadata for a recovered panic. The
// panic value itself is intentionally omitted because it may embed a request,
// provider URL, credential, SQL argument, or other sensitive value.
type PanicObserver struct{}

func (PanicObserver) ObservePanic(ctx context.Context, report apperror.PanicReport) {
	metadata, _ := ctx.Value(requestMetadataKey{}).(requestMetadata)
	stack := debug.Stack()
	const maxStackBytes = 16 << 10
	if len(stack) > maxStackBytes {
		stack = stack[:maxStackBytes]
	}
	logx.WithContext(ctx).Errorw("panic recovered",
		logx.Field("event.name", "http.server.panic.recovered"),
		logx.Field("log.schema_version", logSchemaVersion),
		logx.Field("http.request.method", metadata.method),
		logx.Field("http.route", metadata.route),
		logx.Field("trace_id", tracing.TraceID(ctx)),
		logx.Field("panic.type", fmt.Sprintf("%T", report.Value)),
		logx.Field("error.stack", string(stack)),
		logx.Field("http.response.started", report.ResponseStarted),
	)
}

func routeTemplate(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 3 || parts[0] != "v1" || parts[1] != "media" {
		return "unmatched"
	}
	if len(parts) == 3 {
		return "/" + strings.Join(parts, "/")
	}
	switch parts[2] {
	case "uploads":
		if len(parts) == 4 {
			parts[3] = ":uploadId"
		}
	case "assets":
		if len(parts) >= 4 {
			parts[3] = ":assetId"
		}
		if len(parts) == 6 && parts[4] == "formats" {
			parts[5] = ":formatName"
		}
	case "folders":
		if len(parts) == 4 && parts[3] != "tree" {
			parts[3] = ":folderId"
		}
	case "trash":
		if len(parts) >= 5 && parts[3] == "assets" {
			parts[4] = ":assetId"
		}
		if len(parts) >= 5 && parts[3] == "folders" {
			parts[4] = ":folderId"
		}
	case "operations":
		if len(parts) == 4 {
			parts[3] = ":operationId"
		}
	}
	return "/" + strings.Join(parts, "/")
}
