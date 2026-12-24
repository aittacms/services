package migrations_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCMSMigrationDefinesRequiredTablesAndSystemColumns(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("000001_cms_media_library.up.sql"))
	if err != nil {
		t.Fatalf("read up migration: %v", err)
	}
	sqlText := string(raw)
	tables := []string{
		"CREATE TABLE media_folders",
		"CREATE TABLE media_assets",
		"CREATE TABLE media_asset_formats",
		"CREATE TABLE media_upload_sessions",
		"CREATE TABLE media_upload_items",
		"CREATE TABLE media_operations",
	}
	for _, table := range tables {
		if !strings.Contains(sqlText, table) {
			t.Fatalf("missing table definition: %s", table)
		}
	}
	for _, col := range []string{
		"    id uuid PRIMARY KEY",
		"    owner varchar(128)",
		"    created_by varchar(128) NOT NULL",
		"    updated_by varchar(128) NOT NULL",
		"    created_at timestamptz NOT NULL",
		"    updated_at timestamptz NOT NULL",
	} {
		if strings.Count(sqlText, col) != len(tables) {
			t.Fatalf("expected %q in all %d tables, found %d", col, len(tables), strings.Count(sqlText, col))
		}
	}
	for _, expected := range []string{"'PARTIAL'", "media_assets_sha256_idx", "media_assets_custom_fields_gin_idx"} {
		if !strings.Contains(sqlText, expected) {
			t.Fatalf("expected %q in migration SQL", expected)
		}
	}
}

func TestPostgresMigrationLifecycle(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("MEDIA_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("MEDIA_TEST_POSTGRES_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	defer pool.Close()

	preflightSQL, err := os.ReadFile("000000_pg14_capability_preflight.sql")
	if err != nil {
		t.Fatalf("read preflight: %v", err)
	}
	upSQL, err := os.ReadFile("000001_cms_media_library.up.sql")
	if err != nil {
		t.Fatalf("read up: %v", err)
	}
	downSQL, err := os.ReadFile("000001_cms_media_library.down.sql")
	if err != nil {
		t.Fatalf("read down: %v", err)
	}

	if _, err := pool.Exec(ctx, string(preflightSQL)); err != nil {
		t.Fatalf("preflight failed: %v", err)
	}
	if _, err := pool.Exec(ctx, string(downSQL)); err != nil {
		t.Fatalf("initial down failed: %v", err)
	}
	if _, err := pool.Exec(ctx, string(upSQL)); err != nil {
		t.Fatalf("up failed: %v", err)
	}
	if _, err := pool.Exec(ctx, string(downSQL)); err != nil {
		t.Fatalf("reversible down failed: %v", err)
	}
	if _, err := pool.Exec(ctx, string(upSQL)); err != nil {
		t.Fatalf("re-up failed: %v", err)
	}

	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name IN ('media_folders','media_assets','media_asset_formats','media_upload_sessions','media_upload_items','media_operations')`).Scan(&count); err != nil {
		t.Fatalf("verify tables: %v", err)
	}
	if count != 6 {
		t.Fatalf("expected 6 tables, got %d", count)
	}
}
