package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aittacms/services/services/media-api/internal/storage"
)

func TestLoadMinimalConfigAppliesFallbacksAndKeepsControlPlaneMaxBytesSmall(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "config-minimal.yaml")
	if err := os.WriteFile(path, []byte("Name: media-api\nAccess:\n  ApiKey: \"\"\n  ApiKeySHA256: \"\"\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.MaxBytes != defaultMaxBytes {
		t.Fatalf("control plane MaxBytes=%d, want %d (must not inflate for upload bodies)", cfg.MaxBytes, defaultMaxBytes)
	}
	if cfg.Upload.MaxFileSizeBytes != defaultMaxFileSize {
		t.Fatalf("MaxFileSizeBytes=%d, want %d", cfg.Upload.MaxFileSizeBytes, defaultMaxFileSize)
	}
	if cfg.Upload.MultipartThresholdBytes != defaultMultipartThreshold || cfg.Upload.MultipartPartSizeBytes != defaultMultipartPartSize {
		t.Fatalf("unexpected multipart defaults: %+v", cfg.Upload)
	}
	if len(cfg.Upload.SecurityWarnings()) != 0 {
		t.Fatalf("default safe upload policy should have no security warnings, got %v", cfg.Upload.SecurityWarnings())
	}
}

func TestUploadAllowBlockPolicyAndSecurityWarnings(t *testing.T) {
	t.Parallel()

	cfg := UploadConfig{
		AllowedMIMETypes:  []string{"image/*", "application/pdf"},
		BlockedMIMETypes:  []string{"image/svg+xml", "text/html"},
		BlockedExtensions: []string{".svg", ".html"},
	}
	if err := cfg.ValidateDeclaredFile("hero.jpg", "image/jpeg"); err != nil {
		t.Fatalf("expected jpeg allowed, got %v", err)
	}
	if err := cfg.ValidateDeclaredFile("icon.svg", "image/svg+xml"); err == nil {
		t.Fatal("expected blocked svg rejected")
	}
	if err := cfg.ValidateDeclaredFile("doc.txt", "text/plain"); err == nil {
		t.Fatal("expected non-allowlisted text/plain rejected")
	}
	if len(cfg.SecurityWarnings()) != 0 {
		t.Fatalf("expected 0 warnings when svg/html blocked, got %v", cfg.SecurityWarnings())
	}

	// Explicitly allow SVG -> must emit explicit XSS warning
	permissive := UploadConfig{
		AllowedMIMETypes:  []string{"image/*"},
		BlockedMIMETypes:  []string{"text/html"},
		BlockedExtensions: []string{".html"},
	}
	if err := permissive.ValidateDeclaredFile("icon.svg", "image/svg+xml"); err != nil {
		t.Fatalf("expected svg allowed when unblocked, got %v", err)
	}
	warnings := permissive.SecurityWarnings()
	if len(warnings) == 0 || !strings.Contains(warnings[0], "image/svg+xml") {
		t.Fatalf("expected svg XSS security warning, got %v", warnings)
	}
}

func TestCustomFieldsValidation(t *testing.T) {
	t.Parallel()

	valid := CustomFieldsConfig{
		Strict: true,
		Definitions: []CustomFieldDefinition{
			{Name: "license", Label: "License", Type: "enum", Values: []string{"cc0", "commercial"}},
			{Name: "copyright", Label: "Copyright", Type: "string", MaxLength: 120},
		},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid custom fields, got %v", err)
	}
	badEnum := CustomFieldsConfig{
		Definitions: []CustomFieldDefinition{{Name: "license", Type: "enum"}},
	}
	if err := badEnum.Validate(); err == nil {
		t.Fatal("expected enum without Values rejected")
	}
	badName := CustomFieldsConfig{
		Definitions: []CustomFieldDefinition{{Name: "123bad", Type: "string"}},
	}
	if err := badName.Validate(); err == nil {
		t.Fatal("expected invalid field name rejected")
	}
}

func TestStorageConfigValidationAndBuildDriver(t *testing.T) {
	t.Parallel()

	secret := bytes.Repeat([]byte("z"), 32)
	if _, err := (StorageConfig{}).SelectedProvider(); !errors.Is(err, ErrProviderNotConfigured) {
		t.Fatalf("expected ErrProviderNotConfigured, got %v", err)
	}
	if _, err := (StorageConfig{Provider: "unknown"}).SelectedProvider(); !errors.Is(err, ErrUnsupportedProvider) {
		t.Fatalf("expected ErrUnsupportedProvider, got %v", err)
	}

	localCfg := StorageConfig{
		Provider: "local",
		Local:    LocalStorageConfig{Root: t.TempDir(), PublicPath: "/v1/media/files"},
	}
	drv, eng, err := localCfg.BuildDriver(secret)
	if err != nil || drv.Provider() != storage.ProviderLocal || eng == nil {
		t.Fatalf("local BuildDriver failed: drv=%v eng=%v err=%v", drv, eng, err)
	}
	badLocalCfg := StorageConfig{
		Provider: "local",
		Local:    LocalStorageConfig{Root: t.TempDir(), PublicPath: "/media"},
	}
	if err := badLocalCfg.Validate(); !errors.Is(err, ErrInvalidStorageConfig) {
		t.Fatalf("expected ErrInvalidStorageConfig for publicPath outside /v1/media/, got %v", err)
	}
	overlapLocalCfg := StorageConfig{
		Provider: "local",
		Local:    LocalStorageConfig{Root: t.TempDir(), PublicPath: "/v1/media/objects"},
	}
	if err := overlapLocalCfg.Validate(); !errors.Is(err, ErrInvalidStorageConfig) {
		t.Fatalf("expected ErrInvalidStorageConfig for publicPath overlapping objects prefix, got %v", err)
	}

	cosCfg := StorageConfig{
		Provider: "tencent_cos",
		COS: COSStorageConfig{
			Bucket: "b-1250000000", Region: "ap-shanghai", SecretID: "sid", SecretKey: "skey", BaseURL: "https://cdn.example.com",
		},
	}
	cosDrv, cosEng, err := cosCfg.BuildDriver(secret)
	if err != nil || cosDrv.Provider() != storage.ProviderTencentCOS || cosEng != nil {
		t.Fatalf("cos BuildDriver failed: %v", err)
	}

	ossCfg := StorageConfig{
		Provider: "aliyun_oss",
		OSS: OSSStorageConfig{
			Bucket: "oss-b", Region: "cn-hangzhou", AccessKey: "ak", SecretKey: "sk", BaseURL: "https://oss-cdn.example.com",
		},
	}
	ossDrv, ossEng, err := ossCfg.BuildDriver(secret)
	if err != nil || ossDrv.Provider() != storage.ProviderAliyunOSS || ossEng != nil {
		t.Fatalf("oss BuildDriver failed: %v", err)
	}
}

func TestLoadUsesConfyEnvPrefixAndClearsRawAPIKey(t *testing.T) {
	t.Setenv("MEDIA_ACCESS_APIKEY", "swagger-friendly-raw-key")
	t.Setenv("MEDIA_ACCESS_APIKEYSHA256", "")
	t.Setenv("MEDIA_STORAGE_PROVIDER", "aliyun_oss")
	t.Setenv("MEDIA_STORAGE_OSS_BUCKET", "b-oss")
	t.Setenv("MEDIA_STORAGE_OSS_REGION", "cn-hangzhou")
	t.Setenv("MEDIA_STORAGE_OSS_ACCESSKEY", "ak")
	t.Setenv("MEDIA_STORAGE_OSS_SECRETKEY", "sk")
	t.Setenv("MEDIA_STORAGE_OSS_BASEURL", "https://cdn.example.test")

	dir := t.TempDir()
	path := filepath.Join(dir, "media-api.yaml")
	yamlContent := `Name: media-api
Access:
  ApiKey: ""
  ApiKeySHA256: ""
Storage:
  Provider: local
  OSS:
    Bucket: ""
    Region: ""
    AccessKey: ""
    SecretKey: ""
    BaseURL: ""
`
	if err := os.WriteFile(path, []byte(yamlContent), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Access.ApiKey != "" {
		t.Fatal("raw key must be cleared")
	}
	sum := sha256.Sum256([]byte("swagger-friendly-raw-key"))
	if cfg.Access.ApiKeySHA256 != hex.EncodeToString(sum[:]) {
		t.Fatal("digest mismatch")
	}
	if cfg.Storage.Provider != "aliyun_oss" || cfg.Storage.OSS.Bucket != "b-oss" {
		t.Fatalf("unexpected OSS config: %+v", cfg.Storage.OSS)
	}
	encoded, _ := json.Marshal(cfg)
	if strings.Contains(string(encoded), "swagger-friendly-raw-key") {
		t.Fatal("raw key leaked into JSON")
	}
}

func TestFormatConfigValidation(t *testing.T) {
	for _, name := range []string{"original", "system", "../preview", "-small"} {
		if err := (FormatConfig{Definitions: []FormatDefinition{{Name: name}}}).Validate(); err == nil {
			t.Errorf("expected invalid format name %q rejected", name)
		}
	}
}

func TestValidateStandaloneSecurityAllowsProWithoutTLSAndRemotePlaintextHook(t *testing.T) {
	t.Parallel()

	cfg := Config{
		Mode: "pro",
		Access: AccessConfig{
			ContextHook: ContextHookConfig{Endpoint: "http://auth-api:8081/internal/context"},
		},
	}
	if err := cfg.ValidateStandaloneSecurity(); err != nil {
		t.Fatalf("expected pro mode without TLS and remote plaintext hook allowed, got %v", err)
	}

	halfTLS := Config{Mode: "pro", CertFile: "/etc/ssl/cert.pem"}
	if err := halfTLS.ValidateStandaloneSecurity(); err == nil {
		t.Fatal("expected half-configured TLS (CertFile without KeyFile) rejected")
	}

	badScheme := Config{
		Mode:   "pro",
		Access: AccessConfig{ContextHook: ContextHookConfig{Endpoint: "ftp://auth-api:21/context"}},
	}
	if err := badScheme.ValidateStandaloneSecurity(); err == nil {
		t.Fatal("expected unsupported ContextHook scheme rejected")
	}
}

func TestCORSConfigEnvOverrideAndValidation(t *testing.T) {
	t.Setenv("MEDIA_CORS_ALLOWEDORIGINS", "https://admin.example.com, https://cms.example.com")
	t.Setenv("MEDIA_CORS_ALLOWCREDENTIALS", "true")

	dir := t.TempDir()
	path := filepath.Join(dir, "media-api.yaml")
	yamlContent := `Name: media-api
CORS:
  AllowedOrigins: []
  AllowCredentials: false
  MaxAgeSeconds: 86400
`
	if err := os.WriteFile(path, []byte(yamlContent), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	apikitCfg := cfg.CORS.ToApikit()
	if len(apikitCfg.AllowedOrigins) != 2 || apikitCfg.AllowedOrigins[0] != "https://admin.example.com" || apikitCfg.AllowedOrigins[1] != "https://cms.example.com" {
		t.Fatalf("unexpected CORS AllowedOrigins: %v", apikitCfg.AllowedOrigins)
	}
	if !apikitCfg.AllowCredentials {
		t.Fatal("expected AllowCredentials=true")
	}

	bad := CORSConfig{AllowedOrigins: []string{"*"}, AllowCredentials: true}
	if err := bad.Validate(); err == nil {
		t.Fatal("expected wildcard origin with AllowCredentials rejected")
	}
}
