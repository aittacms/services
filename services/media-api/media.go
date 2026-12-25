package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"

	"github.com/aittacms/apikit/apperror"
	"github.com/aittacms/apikit/tracing"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/rest"

	"github.com/aittacms/services/services/media-api/internal/access"
	"github.com/aittacms/services/services/media-api/internal/auth"
	"github.com/aittacms/services/services/media-api/internal/config"
	"github.com/aittacms/services/services/media-api/internal/handler"
	requestlog "github.com/aittacms/services/services/media-api/internal/middleware"
	"github.com/aittacms/services/services/media-api/internal/svc"
)

var configFile = flag.String("f", "etc/media-api.yaml", "the config file")

func main() {
	flag.Parse()

	cfg, err := config.Load(*configFile)
	if err != nil {
		log.Fatalf("failed to load config with confy: %v", err)
	}

	ctx, err := svc.NewServiceContext(cfg)
	if err != nil {
		code, detail := safeInitializationDiagnostic(err)
		fields := []logx.LogField{
			logx.Field("event.name", "service.initialization.failed"),
			logx.Field("error.type", fmt.Sprintf("%T", err)),
			logx.Field("error.code", code),
		}
		if detail != "" {
			fields = append(fields, logx.Field("error.message", detail))
		}
		logx.Errorw("failed to initialize service context", fields...)
		return
	}
	defer func() {
		if err := ctx.Close(); err != nil {
			logx.Errorw("failed to close service context",
				logx.Field("event.name", "service.shutdown.failed"),
				logx.Field("error.type", fmt.Sprintf("%T", err)),
			)
		}
	}()

	server := rest.MustNewServer(
		cfg.ToRestConf(),
		rest.WithRouter(handler.NewCORSRouter(cfg.CORS.ToApikit())),
		rest.WithNotFoundHandler(handler.LocalStaticHandler(ctx)),
	)
	defer server.Stop()

	server.Use(rest.ToMiddleware(func(next http.Handler) http.Handler {
		return requestlog.WithRequestMetadata(
			tracing.NewMiddleware(requestlog.RequestObserver{})(
				apperror.RecoverWithObserver(requestlog.PanicObserver{})(
					ctx.Access.Middleware(applicationContextAdapter(next)),
				),
			),
		)
	}))

	ctx.StartWorkers()
	handler.RegisterHandlers(server, ctx)

	logx.Infow("media-api starting",
		logx.Field("event.name", "service.started"),
		logx.Field("server.address", cfg.Host),
		logx.Field("server.port", cfg.Port),
		logx.Field("storage.provider", cfg.Storage.Provider),
	)
	server.Start()
}

func safeInitializationDiagnostic(err error) (code, detail string) {
	switch {
	case errors.Is(err, config.ErrUnsupportedProvider):
		return "storage.provider_unsupported", ""
	case errors.Is(err, config.ErrProviderNotConfigured):
		return "storage.provider_not_configured", ""
	case errors.Is(err, config.ErrInvalidStorageConfig):
		return "storage.invalid_config", ""
	default:
		return "service.initialization_failed", ""
	}
}

func applicationContextAdapter(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		value := access.FromContext(r.Context())
		trust := auth.TrustManagement
		if r.URL.Path == "/v1/media/mcp" {
			trust = auth.TrustMCP
		}
		principal := auth.PrincipalContext{
			Owner:        valueString(value.Owner),
			WorkspaceID:  valueString(value.WorkspaceID),
			TenantID:     valueString(value.TenantID),
			Actor:        valueString(value.Actor),
			BusinessType: valueString(value.BusinessType),
			BusinessID:   valueString(value.BusinessID),
			TrustDomain:  trust,
			Scopes:       map[string]bool{"media:read": true, "media:write": true, "media:upload": true, "media:ops": true, "media:purge": true},
		}
		_ = context.Background()
		next.ServeHTTP(w, r.WithContext(auth.ContextWithPrincipal(r.Context(), principal)))
	})
}

func valueString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
