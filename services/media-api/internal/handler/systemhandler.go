package handler

import (
	"context"
	_ "embed"
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"github.com/aittacms/services/pkg/apikit/apiresponse"
	"github.com/aittacms/services/pkg/apikit/apperror"

	"github.com/aittacms/services/services/media-api/internal/localstore"
	"github.com/aittacms/services/services/media-api/internal/mcp"
	"github.com/aittacms/services/services/media-api/internal/media"
	"github.com/aittacms/services/services/media-api/internal/svc"
)

//go:embed openapi.json
var runtimeOpenAPI []byte

func RuntimeOpenAPI() []byte { return append([]byte(nil), runtimeOpenAPI...) }

func HealthHandler(s *svc.ServiceContext) http.HandlerFunc {
	name := "media-api"
	if s != nil && s.Config.Name != "" {
		name = s.Config.Name
	}
	return func(w http.ResponseWriter, r *http.Request) {
		apiresponse.OK(r.Context(), w, map[string]any{"status": "ok", "service": name})
	}
}

func ReadyHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		readiness := s.Readiness(r.Context())
		if !readiness.Ready {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeServiceNotReady, nil))
			return
		}
		apiresponse.OK(r.Context(), w, map[string]any{
			"status":   "ready",
			"service":  s.Config.Name,
			"storage":  "ready",
			"postgres": "ready",
		})
	}
}

func OpenAPIHandler(_ *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(runtimeOpenAPI)
	}
}

var swaggerPage = template.Must(template.New("swagger").Parse(`<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><title>media-api Swagger</title>
<link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css"></head>
<body><div id="swagger-ui"></div><script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
<script>SwaggerUIBundle({url: "/v1/media/openapi.json", dom_id: "#swagger-ui"});</script></body></html>`))

func SwaggerHandler(_ *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = swaggerPage.Execute(w, nil)
	}
}

func MetricsHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		readiness := s.Readiness(r.Context())
		purge := s.PurgeStats()
		format := s.FormatStats()
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(
			"# HELP media_api_up Service readiness\n# TYPE media_api_up gauge\nmedia_api_up " + metricBool(readiness.Ready) + "\n" +
				"# HELP media_api_storage_ready Storage driver readiness\n# TYPE media_api_storage_ready gauge\nmedia_api_storage_ready " + metricBool(readiness.Storage) + "\n" +
				"# HELP media_api_postgres_ready PostgreSQL readiness\n# TYPE media_api_postgres_ready gauge\nmedia_api_postgres_ready " + metricBool(readiness.Postgres) + "\n" +
				"# HELP media_api_purge_processed_total Purge operations processed\n# TYPE media_api_purge_processed_total counter\nmedia_api_purge_processed_total " + strconv.FormatUint(purge.Processed, 10) + "\n" +
				"# HELP media_api_purge_errors_total Purge errors\n# TYPE media_api_purge_errors_total counter\nmedia_api_purge_errors_total " + strconv.FormatUint(purge.Errors, 10) + "\n" +
				"# HELP media_api_format_processed_total Format jobs processed\n# TYPE media_api_format_processed_total counter\nmedia_api_format_processed_total " + strconv.FormatUint(format.Processed, 10) + "\n" +
				"# HELP media_api_format_errors_total Format worker errors\n# TYPE media_api_format_errors_total counter\nmedia_api_format_errors_total " + strconv.FormatUint(format.Errors, 10) + "\n",
		))
	}
}

func CapabilitiesHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s == nil || s.Media == nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeServiceNotReady, nil))
			return
		}
		ctx := media.WithRequestBaseURL(r.Context(), requestBaseURL(r))
		apiresponse.OK(ctx, w, s.Media.Capabilities(ctx))
	}
}

func MCPHandler(s *svc.ServiceContext) http.HandlerFunc {
	var mediaSvc *media.Service
	var serviceName string
	if s != nil {
		mediaSvc = s.Media
		serviceName = s.Config.Name
	}
	h := mcp.OfficialHandler(mcp.Server{
		OpenAPI:    runtimeOpenAPI,
		SwaggerURL: "/v1/media/swagger/",
		Ready: func() map[string]any {
			readiness := s.Readiness(context.Background())
			return map[string]any{
				"status":   readinessStatus(readiness.Ready),
				"service":  serviceName,
				"storage":  readiness.Storage,
				"postgres": readiness.Postgres,
			}
		},
		Metrics: func() map[string]any {
			readiness := s.Readiness(context.Background())
			purge := s.PurgeStats()
			format := s.FormatStats()
			return map[string]any{
				"media_api_up":                   boolInt(readiness.Ready),
				"media_api_storage_ready":        boolInt(readiness.Storage),
				"media_api_postgres_ready":       boolInt(readiness.Postgres),
				"media_api_purge_processed_total": purge.Processed,
				"media_api_format_processed_total": format.Processed,
			}
		},
		Media: mediaSvc,
	})
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := media.WithRequestBaseURL(r.Context(), requestBaseURL(r))
		h.ServeHTTP(w, r.WithContext(ctx))
	}
}

func LocalStaticHandler(s *svc.ServiceContext) http.Handler {
	if s == nil || s.LocalEngine == nil {
		return http.NotFoundHandler()
	}
	return localstore.PublicReadHandler(s.LocalEngine)
}

func requestBaseURL(r *http.Request) string {
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if host == "" {
		return ""
	}
	scheme := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if scheme == "" {
		if r.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	return scheme + "://" + host
}

func metricBool(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func readinessStatus(ready bool) string {
	if ready {
		return "ready"
	}
	return "not_ready"
}
