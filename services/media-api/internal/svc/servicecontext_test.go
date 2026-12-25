package svc

import (
	"context"
	"testing"

	"github.com/aittacms/services/services/media-api/internal/access"
	"github.com/aittacms/services/services/media-api/internal/config"
	"github.com/aittacms/services/services/media-api/internal/localstore"
	"github.com/aittacms/services/services/media-api/internal/repository"
)

func TestServiceContextLocalInitializationAndPublicPrefixes(t *testing.T) {
	t.Setenv("MEDIA_ACCESS_APIKEY", "test-key-for-service-context-0123456789")
	cfg := config.Config{
		Mode: "test",
		Access: config.AccessConfig{
			ApiKey: "test-key-for-service-context-0123456789",
		},
		Storage: config.StorageConfig{
			Provider: "local",
			Local: config.LocalStorageConfig{
				Root:       t.TempDir(),
				PublicPath: "/v1/media/files",
			},
		},
	}
	ctx, err := NewServiceContext(cfg)
	if err != nil {
		t.Fatalf("NewServiceContext: %v", err)
	}
	defer func() { _ = ctx.Close() }()

	if ctx.Driver == nil || ctx.LocalEngine == nil {
		t.Fatalf("expected local driver and engine initialized")
	}
	if len(ctx.Access.PublicPrefixes) != 2 || ctx.Access.PublicPrefixes[0] != localstore.ObjectsRoutePrefix || ctx.Access.PublicPrefixes[1] != "/v1/media/files" {
		t.Fatalf("unexpected public prefixes: %v", ctx.Access.PublicPrefixes)
	}

	// With memory repo wired, Readiness returns Postgres=true and Ready=true
	ctx2, err := NewServiceContextWithRepo(cfg, ctx.Access, ctx.Driver, ctx.LocalEngine, repository.NewMemoryRepository())
	if err != nil {
		t.Fatal(err)
	}
	if !ctx2.Readiness(context.Background()).Ready {
		t.Fatalf("expected Ready=true, got %+v", ctx2.Readiness(context.Background()))
	}
	_ = access.Resolved
}
