package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/JsonLee12138/confy"
	"github.com/aittacms/apikit/cors"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/rest"

	"github.com/aittacms/services/services/media-api/internal/access"
	"github.com/aittacms/services/services/media-api/internal/localstore"
	"github.com/aittacms/services/services/media-api/internal/storage"
)

const (
	defaultName               = "media-api"
	defaultMode               = "pro"
	defaultHost               = "0.0.0.0"
	defaultPort               = 8080
	defaultTimeout            = 3000
	defaultMaxConns           = 10000
	defaultMaxBytes           = 1048576
	defaultCPUThreshold       = 900
	defaultMaxFileSize        = 500 << 20
	defaultUploadTTL          = 15 * time.Minute
	defaultMultipartThreshold = 20 << 20
	defaultMultipartPartSize  = 8 << 20
	defaultCloudMinPartSize   = 5 << 20
	defaultLocalMinPartSize   = 64 << 10
	defaultTransferTimeoutSec = 600
	defaultBodyPadding        = 1 << 20
)

var (
	defaultAllowedMIMETypes = []string{"image/*", "video/*", "audio/*", "application/pdf"}
	defaultBlockedMIMETypes = []string{
		"text/html",
		"application/xhtml+xml",
		"image/svg+xml",
		"application/javascript",
		"text/javascript",
		"application/x-sh",
	}
	defaultBlockedExtensions = []string{".html", ".htm", ".svg", ".js", ".mjs", ".sh", ".php", ".exe"}

	ErrProviderNotConfigured = errors.New("storage provider is not configured")
	ErrUnsupportedProvider   = errors.New("unsupported storage provider")
	ErrInvalidStorageConfig  = errors.New("invalid storage configuration")
)

type Config struct {
	Name             string               `yaml:"Name" json:"name" confy:"Name"`
	Mode             string               `yaml:"Mode" json:"mode" confy:"Mode"`
	Host             string               `yaml:"Host" json:"host" confy:"Host"`
	Port             int                  `yaml:"Port" json:"port" confy:"Port"`
	CertFile         string               `yaml:"CertFile" json:"certFile" confy:"CertFile"`
	KeyFile          string               `yaml:"KeyFile" json:"keyFile" confy:"KeyFile"`
	Verbose          bool                 `yaml:"Verbose" json:"verbose" confy:"Verbose"`
	MaxConns         int                  `yaml:"MaxConns" json:"maxConns" confy:"MaxConns"`
	MaxBytes         int64                `yaml:"MaxBytes" json:"maxBytes" confy:"MaxBytes"`
	Timeout          int64                `yaml:"Timeout" json:"timeout" confy:"Timeout"`
	CpuThreshold     int64                `yaml:"CpuThreshold" json:"cpuThreshold" confy:"CpuThreshold"`
	TraceIgnorePaths []string             `yaml:"TraceIgnorePaths" json:"traceIgnorePaths" confy:"TraceIgnorePaths"`
	Log              logx.LogConf         `yaml:"Log" json:"log" confy:"Log"`
	Signature        rest.SignatureConf   `yaml:"Signature" json:"signature" confy:"Signature"`
	Middlewares      rest.MiddlewaresConf `yaml:"Middlewares" json:"middlewares" confy:"Middlewares"`
	Access           AccessConfig         `yaml:"Access" json:"access" confy:"Access"`
	CORS             CORSConfig           `yaml:"CORS" json:"cors" confy:"CORS"`
	Storage          StorageConfig        `yaml:"Storage" json:"storage" confy:"Storage"`
	Postgres         PostgresConfig       `yaml:"Postgres" json:"postgres" confy:"Postgres"`
	Upload           UploadConfig         `yaml:"Upload" json:"upload" confy:"Upload"`
	Formats          FormatConfig         `yaml:"Formats" json:"formats" confy:"Formats"`
	CustomFields     CustomFieldsConfig   `yaml:"CustomFields" json:"customFields" confy:"CustomFields"`
}

type FormatConfig struct {
	Names       []string           `yaml:"Names" json:"names" confy:"Names"`
	Definitions []FormatDefinition `yaml:"Definitions" json:"definitions" confy:"Definitions"`
	Version     int64              `yaml:"Version" json:"version" confy:"Version"`
}

type FormatDefinition struct {
	Name    string `yaml:"Name" json:"name" confy:"Name"`
	Width   int    `yaml:"Width" json:"width" confy:"Width"`
	Height  int    `yaml:"Height" json:"height" confy:"Height"`
	Fit     string `yaml:"Fit" json:"fit" confy:"Fit"`
	Quality int    `yaml:"Quality" json:"quality" confy:"Quality"`
	Output  string `yaml:"Output" json:"output" confy:"Output"`
}

var formatNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

func ValidFormatName(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	return formatNamePattern.MatchString(name) && name != "original" && name != "system"
}

func (c FormatConfig) Validate() error {
	seen := map[string]bool{}
	for _, raw := range c.Names {
		name := strings.ToLower(strings.TrimSpace(raw))
		if !ValidFormatName(name) || seen[name] {
			return fmt.Errorf("invalid or duplicate format name %q", raw)
		}
		seen[name] = true
	}
	for _, d := range c.Definitions {
		name := strings.ToLower(strings.TrimSpace(d.Name))
		if !ValidFormatName(name) || seen[name] {
			return fmt.Errorf("invalid or duplicate format definition %q", d.Name)
		}
		if d.Width < 0 || d.Height < 0 || d.Quality < 0 || d.Quality > 100 {
			return fmt.Errorf("invalid format policy %q", name)
		}
		if d.Fit != "" && d.Fit != "contain" && d.Fit != "cover" && d.Fit != "inside" {
			return fmt.Errorf("invalid fit %q", d.Fit)
		}
		output := strings.ToLower(strings.TrimSpace(d.Output))
		if output != "" && output != "png" && output != "jpeg" && output != "jpg" {
			return fmt.Errorf("invalid format output %q", d.Output)
		}
		seen[name] = true
	}
	return nil
}

func (c FormatConfig) Catalog() map[string]struct{} {
	out := make(map[string]struct{}, len(c.Names)+len(c.Definitions))
	for _, name := range c.Names {
		name = strings.ToLower(strings.TrimSpace(name))
		if ValidFormatName(name) {
			out[name] = struct{}{}
		}
	}
	for _, d := range c.Definitions {
		name := strings.ToLower(strings.TrimSpace(d.Name))
		if ValidFormatName(name) {
			out[name] = struct{}{}
		}
	}
	return out
}

func (c FormatConfig) Definition(name string) (FormatDefinition, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, d := range c.Definitions {
		if strings.ToLower(strings.TrimSpace(d.Name)) == name && ValidFormatName(name) {
			d.Name = name
			return d, true
		}
	}
	return FormatDefinition{}, false
}

type CustomFieldsConfig struct {
	Strict      bool                    `yaml:"Strict" json:"strict" confy:"Strict"`
	Definitions []CustomFieldDefinition `yaml:"Definitions" json:"definitions" confy:"Definitions"`
}

type CustomFieldDefinition struct {
	Name      string   `yaml:"Name" json:"name" confy:"Name"`
	Label     string   `yaml:"Label" json:"label" confy:"Label"`
	Type      string   `yaml:"Type" json:"type" confy:"Type"`
	Required  bool     `yaml:"Required" json:"required" confy:"Required"`
	MaxLength int      `yaml:"MaxLength" json:"maxLength" confy:"MaxLength"`
	Values    []string `yaml:"Values" json:"values" confy:"Values"`
}

var customFieldNamePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,63}$`)

func (c CustomFieldsConfig) Validate() error {
	seen := map[string]bool{}
	for _, d := range c.Definitions {
		name := strings.TrimSpace(d.Name)
		if !customFieldNamePattern.MatchString(name) || seen[name] {
			return fmt.Errorf("invalid or duplicate custom field %q", d.Name)
		}
		seen[name] = true
		switch strings.TrimSpace(d.Type) {
		case "string", "number", "boolean", "string_array":
		case "enum":
			if len(d.Values) == 0 {
				return fmt.Errorf("enum custom field %q must declare Values", name)
			}
		default:
			return fmt.Errorf("unsupported custom field type %q", d.Type)
		}
		if d.MaxLength < 0 {
			return fmt.Errorf("custom field %q MaxLength must be >= 0", name)
		}
	}
	return nil
}

type AccessConfig struct {
	ApiKey       string                `yaml:"ApiKey" json:"-" confy:"ApiKey"`
	ApiKeySHA256 string                `yaml:"ApiKeySHA256" json:"-" confy:"ApiKeySHA256"`
	ContextHook  ContextHookConfig     `yaml:"ContextHook" json:"contextHook" confy:"ContextHook"`
	Defaults     ContextDefaultsConfig `yaml:"Defaults" json:"defaults" confy:"Defaults"`
}

func (c *AccessConfig) NormalizeCredential() error {
	raw := c.ApiKey
	digest := strings.TrimSpace(c.ApiKeySHA256)
	if raw != "" && digest != "" {
		return fmt.Errorf("configure only one of Access.ApiKey or Access.ApiKeySHA256")
	}
	if raw != "" {
		if strings.TrimSpace(raw) == "" {
			return fmt.Errorf("Access.ApiKey must not be blank")
		}
		sum := sha256.Sum256([]byte(raw))
		digest = hex.EncodeToString(sum[:])
		c.ApiKey = ""
	}
	if digest != "" {
		if _, err := access.NewAPIKeyVerifier(digest); err != nil {
			return err
		}
	}
	c.ApiKeySHA256 = digest
	return nil
}

type ContextDefaultsConfig struct {
	Owner        *string `yaml:"Owner" json:"owner,omitempty" confy:"Owner"`
	WorkspaceID  *string `yaml:"WorkspaceID" json:"workspaceId,omitempty" confy:"WorkspaceID"`
	TenantID     *string `yaml:"TenantID" json:"tenantId,omitempty" confy:"TenantID"`
	Actor        *string `yaml:"Actor" json:"actor,omitempty" confy:"Actor"`
	BusinessType *string `yaml:"BusinessType" json:"businessType,omitempty" confy:"BusinessType"`
	BusinessID   *string `yaml:"BusinessID" json:"businessId,omitempty" confy:"BusinessID"`
}

type ContextHookConfig struct {
	Endpoint       string `yaml:"Endpoint" json:"endpoint" confy:"Endpoint"`
	CAFile         string `yaml:"CAFile" json:"-" confy:"CAFile"`
	ServerName     string `yaml:"ServerName" json:"serverName" confy:"ServerName"`
	ClientCertFile string `yaml:"ClientCertFile" json:"-" confy:"ClientCertFile"`
	ClientKeyFile  string `yaml:"ClientKeyFile" json:"-" confy:"ClientKeyFile"`
}

func (c *AccessConfig) Runtime() (access.Pipeline, error) {
	if err := c.NormalizeCredential(); err != nil {
		return access.Pipeline{}, err
	}
	verifier, err := access.NewAPIKeyVerifier(c.ApiKeySHA256)
	if err != nil {
		return access.Pipeline{}, err
	}
	var hook access.ContextHook
	if endpoint := strings.TrimSpace(c.ContextHook.Endpoint); endpoint != "" {
		tlsConfig := access.TLSConfig{
			CAFile: c.ContextHook.CAFile, ServerName: c.ContextHook.ServerName,
			ClientCertFile: c.ContextHook.ClientCertFile, ClientKeyFile: c.ContextHook.ClientKeyFile,
		}
		switch {
		case strings.HasPrefix(endpoint, "http://"), strings.HasPrefix(endpoint, "https://"):
			hook, err = access.NewHTTPContextHook(endpoint, tlsConfig)
		case strings.HasPrefix(endpoint, "grpc://"), strings.HasPrefix(endpoint, "grpcs://"):
			hook, err = access.NewGRPCContextHook(endpoint, tlsConfig)
		default:
			return access.Pipeline{}, fmt.Errorf("unsupported ContextHook endpoint scheme")
		}
		if err != nil {
			return access.Pipeline{}, err
		}
	}
	return access.Pipeline{
		Verifier: verifier,
		Hook:     hook,
		Defaults: access.Context{
			Owner: c.Defaults.Owner, WorkspaceID: c.Defaults.WorkspaceID, TenantID: c.Defaults.TenantID,
			Actor: c.Defaults.Actor, BusinessType: c.Defaults.BusinessType, BusinessID: c.Defaults.BusinessID,
		},
	}, nil
}

type CORSConfig struct {
	AllowedOrigins   []string `yaml:"AllowedOrigins" json:"allowedOrigins" confy:"AllowedOrigins"`
	AllowedMethods   []string `yaml:"AllowedMethods" json:"allowedMethods" confy:"AllowedMethods"`
	AllowedHeaders   []string `yaml:"AllowedHeaders" json:"allowedHeaders" confy:"AllowedHeaders"`
	ExposedHeaders   []string `yaml:"ExposedHeaders" json:"exposedHeaders" confy:"ExposedHeaders"`
	AllowCredentials bool     `yaml:"AllowCredentials" json:"allowCredentials" confy:"AllowCredentials"`
	MaxAgeSeconds    int      `yaml:"MaxAgeSeconds" json:"maxAgeSeconds" confy:"MaxAgeSeconds"`
}

func (c CORSConfig) ToApikit() cors.Config {
	headers := splitList(c.AllowedHeaders)
	if len(headers) == 0 {
		headers = append(cors.DefaultAllowedHeaders(), "X-Media-Key")
	}
	return cors.Config{
		AllowedOrigins:   splitList(c.AllowedOrigins),
		AllowedMethods:   splitList(c.AllowedMethods),
		AllowedHeaders:   headers,
		ExposedHeaders:   splitList(c.ExposedHeaders),
		AllowCredentials: c.AllowCredentials,
		MaxAgeSeconds:    c.MaxAgeSeconds,
	}
}

func (c CORSConfig) Validate() error {
	return c.ToApikit().Validate()
}

func splitList(values []string) []string {
	var out []string
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			v := strings.TrimSpace(part)
			if v != "" {
				out = append(out, v)
			}
		}
	}
	return out
}

func (c Config) ValidateStandaloneSecurity() error {
	hasCert := strings.TrimSpace(c.CertFile) != ""
	hasKey := strings.TrimSpace(c.KeyFile) != ""
	if hasCert != hasKey {
		return fmt.Errorf("CertFile and KeyFile must both be configured or both omitted")
	}
	endpoint := strings.TrimSpace(c.Access.ContextHook.Endpoint)
	if endpoint == "" {
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid ContextHook endpoint")
	}
	switch u.Scheme {
	case "http", "https", "grpc", "grpcs":
		return nil
	default:
		return fmt.Errorf("unsupported ContextHook endpoint scheme")
	}
}

type StorageConfig struct {
	Provider string             `yaml:"Provider" json:"provider" confy:"Provider"`
	Local    LocalStorageConfig `yaml:"Local" json:"local" confy:"Local"`
	COS      COSStorageConfig   `yaml:"COS" json:"cos" confy:"COS"`
	OSS      OSSStorageConfig   `yaml:"OSS" json:"oss" confy:"OSS"`
}

type LocalStorageConfig struct {
	Root       string `yaml:"Root" json:"root" confy:"Root"`
	PublicPath string `yaml:"PublicPath" json:"publicPath" confy:"PublicPath"`
}

type COSStorageConfig struct {
	Bucket       string `yaml:"Bucket" json:"bucket" confy:"Bucket"`
	Region       string `yaml:"Region" json:"region" confy:"Region"`
	Endpoint     string `yaml:"Endpoint" json:"endpoint" confy:"Endpoint"`
	BaseURL      string `yaml:"BaseURL" json:"baseUrl" confy:"BaseURL"`
	SecretID     string `yaml:"SecretID" json:"-" confy:"SecretID"`
	SecretKey    string `yaml:"SecretKey" json:"-" confy:"SecretKey"`
	SessionToken string `yaml:"SessionToken" json:"-" confy:"SessionToken"`
}

type OSSStorageConfig struct {
	Bucket    string `yaml:"Bucket" json:"bucket" confy:"Bucket"`
	Region    string `yaml:"Region" json:"region" confy:"Region"`
	Endpoint  string `yaml:"Endpoint" json:"endpoint" confy:"Endpoint"`
	BaseURL   string `yaml:"BaseURL" json:"baseUrl" confy:"BaseURL"`
	AccessKey string `yaml:"AccessKey" json:"-" confy:"AccessKey"`
	SecretKey string `yaml:"SecretKey" json:"-" confy:"SecretKey"`
}

func (c StorageConfig) SelectedProvider() (storage.Provider, error) {
	p := storage.Provider(strings.TrimSpace(c.Provider))
	switch p {
	case "":
		return "", ErrProviderNotConfigured
	case storage.ProviderLocal, storage.ProviderTencentCOS, storage.ProviderAliyunOSS:
		return p, nil
	default:
		return "", ErrUnsupportedProvider
	}
}

func (c StorageConfig) Validate() error {
	p, err := c.SelectedProvider()
	if err != nil {
		return err
	}
	switch p {
	case storage.ProviderLocal:
		if strings.TrimSpace(c.Local.Root) == "" {
			return ErrProviderNotConfigured
		}
		if _, err := normalizeLocalPublicPath(c.Local.PublicPath); err != nil {
			return err
		}
	case storage.ProviderTencentCOS:
		if strings.TrimSpace(c.COS.Bucket) == "" || strings.TrimSpace(c.COS.Region) == "" ||
			strings.TrimSpace(c.COS.SecretID) == "" || strings.TrimSpace(c.COS.SecretKey) == "" {
			return ErrProviderNotConfigured
		}
		if err := validateOptionalHTTPURL(c.COS.Endpoint); err != nil {
			return err
		}
		if err := validateRequiredHTTPURL(c.COS.BaseURL); err != nil {
			return err
		}
	case storage.ProviderAliyunOSS:
		if strings.TrimSpace(c.OSS.Bucket) == "" || strings.TrimSpace(c.OSS.Region) == "" ||
			strings.TrimSpace(c.OSS.AccessKey) == "" || strings.TrimSpace(c.OSS.SecretKey) == "" {
			return ErrProviderNotConfigured
		}
		if err := validateOptionalHTTPURL(c.OSS.Endpoint); err != nil {
			return err
		}
		if err := validateRequiredHTTPURL(c.OSS.BaseURL); err != nil {
			return err
		}
	}
	return nil
}

func (c StorageConfig) BuildDriver(signingSecret []byte) (storage.Driver, *localstore.Engine, error) {
	if err := c.Validate(); err != nil {
		return nil, nil, err
	}
	p, _ := c.SelectedProvider()
	switch p {
	case storage.ProviderLocal:
		pubPath, _ := normalizeLocalPublicPath(c.Local.PublicPath)
		eng, err := localstore.NewEngine(localstore.Config{
			Root:       c.Local.Root,
			PublicPath: pubPath,
			Secret:     signingSecret,
		})
		if err != nil {
			return nil, nil, err
		}
		drv, err := storage.NewLocalDriver(eng)
		if err != nil {
			return nil, nil, err
		}
		return drv, eng, nil
	case storage.ProviderTencentCOS:
		drv, err := storage.NewTencentCOSDriver(storage.COSConfig{
			Bucket:       c.COS.Bucket,
			Region:       c.COS.Region,
			Endpoint:     c.COS.Endpoint,
			BaseURL:      c.COS.BaseURL,
			SecretID:     c.COS.SecretID,
			SecretKey:    c.COS.SecretKey,
			SessionToken: c.COS.SessionToken,
		})
		return drv, nil, err
	case storage.ProviderAliyunOSS:
		drv, err := storage.NewAliyunOSSDriver(storage.OSSConfig{
			Bucket:          c.OSS.Bucket,
			Region:          c.OSS.Region,
			Endpoint:        c.OSS.Endpoint,
			BaseURL:         c.OSS.BaseURL,
			AccessKeyID:     c.OSS.AccessKey,
			AccessKeySecret: c.OSS.SecretKey,
		})
		return drv, nil, err
	default:
		return nil, nil, ErrUnsupportedProvider
	}
}

func normalizeLocalPublicPath(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		value = "/v1/media/files"
	}
	if !strings.HasPrefix(value, "/v1/media/") || strings.Contains(value, "..") || strings.ContainsAny(value, "?#") {
		return "", ErrInvalidStorageConfig
	}
	normalized := strings.TrimRight(value, "/")
	if normalized == localstore.ObjectsRoutePrefix || strings.HasPrefix(normalized, localstore.ObjectsRoutePrefix+"/") {
		return "", ErrInvalidStorageConfig
	}
	return normalized, nil
}

func validateOptionalHTTPURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return validateRequiredHTTPURL(raw)
}

func validateRequiredHTTPURL(raw string) error {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ErrProviderNotConfigured
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ErrInvalidStorageConfig
	}
	return nil
}

type PostgresConfig struct {
	DSN string `yaml:"DSN" json:"dsn" confy:"DSN"`
}

func (c PostgresConfig) Enabled() bool {
	return strings.TrimSpace(c.DSN) != ""
}

type UploadConfig struct {
	MaxFileSizeBytes        int64    `yaml:"MaxFileSizeBytes" json:"maxFileSizeBytes" confy:"MaxFileSizeBytes"`
	CredentialTTLSeconds    int64    `yaml:"CredentialTTLSeconds" json:"credentialTTLSeconds" confy:"CredentialTTLSeconds"`
	MultipartThresholdBytes int64    `yaml:"MultipartThresholdBytes" json:"multipartThresholdBytes" confy:"MultipartThresholdBytes"`
	MultipartPartSizeBytes  int64    `yaml:"MultipartPartSizeBytes" json:"multipartPartSizeBytes" confy:"MultipartPartSizeBytes"`
	MinPartSizeBytes        int64    `yaml:"MinPartSizeBytes" json:"minPartSizeBytes" confy:"MinPartSizeBytes"`
	TransferTimeoutSeconds  int64    `yaml:"TransferTimeoutSeconds" json:"transferTimeoutSeconds" confy:"TransferTimeoutSeconds"`
	AllowedMIMETypes        []string `yaml:"AllowedMIMETypes" json:"allowedMimeTypes" confy:"AllowedMIMETypes"`
	BlockedMIMETypes        []string `yaml:"BlockedMIMETypes" json:"blockedMimeTypes" confy:"BlockedMIMETypes"`
	AllowedExtensions       []string `yaml:"AllowedExtensions" json:"allowedExtensions" confy:"AllowedExtensions"`
	BlockedExtensions       []string `yaml:"BlockedExtensions" json:"blockedExtensions" confy:"BlockedExtensions"`
}

func (c UploadConfig) CredentialTTL() time.Duration {
	if c.CredentialTTLSeconds <= 0 {
		return defaultUploadTTL
	}
	return time.Duration(c.CredentialTTLSeconds) * time.Second
}

func (c UploadConfig) TransferTimeout() time.Duration {
	if c.TransferTimeoutSeconds <= 0 {
		return time.Duration(defaultTransferTimeoutSec) * time.Second
	}
	return time.Duration(c.TransferTimeoutSeconds) * time.Second
}

func (c UploadConfig) MaxTransferBytes() int64 {
	maxSingle := c.MaxFileSizeBytes
	if maxSingle <= 0 {
		maxSingle = defaultMaxFileSize
	}
	partSize := c.MultipartPartSizeBytes
	if partSize <= 0 {
		partSize = defaultMultipartPartSize
	}
	if partSize > maxSingle {
		maxSingle = partSize
	}
	return maxSingle + defaultBodyPadding
}

func (c UploadConfig) EffectiveMinPartSize(provider storage.Provider) int64 {
	if c.MinPartSizeBytes > 0 {
		return c.MinPartSizeBytes
	}
	if provider == storage.ProviderLocal {
		return defaultLocalMinPartSize
	}
	return defaultCloudMinPartSize
}

func (c UploadConfig) ValidateDeclaredFile(fileName, mimeType string) error {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(fileName)))
	mime := normalizeMIME(mimeType)
	if mime == "" {
		return fmt.Errorf("mimeType is required")
	}
	for _, blockedExt := range c.BlockedExtensions {
		if ext != "" && normalizeExtPattern(blockedExt) == ext {
			return fmt.Errorf("file extension %q is blocked by security policy", ext)
		}
	}
	for _, blockedMIME := range c.BlockedMIMETypes {
		if matchMIMEPattern(blockedMIME, mime) {
			return fmt.Errorf("mimeType %q is blocked by security policy", mime)
		}
	}
	if len(c.AllowedExtensions) > 0 {
		matched := false
		for _, allowedExt := range c.AllowedExtensions {
			if ext != "" && normalizeExtPattern(allowedExt) == ext {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("file extension %q is not in allowlist", ext)
		}
	}
	if len(c.AllowedMIMETypes) > 0 {
		matched := false
		for _, allowedMIME := range c.AllowedMIMETypes {
			if matchMIMEPattern(allowedMIME, mime) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("mimeType %q is not in allowlist", mime)
		}
	}
	return nil
}

func (c UploadConfig) IsMIMEBlocked(mimeType string) bool {
	mime := normalizeMIME(mimeType)
	if mime == "" {
		return false
	}
	for _, blocked := range c.BlockedMIMETypes {
		if matchMIMEPattern(blocked, mime) {
			return true
		}
	}
	return false
}

func (c UploadConfig) SecurityWarnings() []string {
	type riskSpec struct {
		mime string
		ext  string
		note string
	}
	risky := []riskSpec{
		{mime: "text/html", ext: ".html", note: "HTML files allow stored XSS if served from the same origin"},
		{mime: "application/xhtml+xml", ext: ".xhtml", note: "XHTML files allow script execution if rendered inline"},
		{mime: "image/svg+xml", ext: ".svg", note: "SVG files may contain embedded JavaScript (<script>/onload) causing stored XSS"},
		{mime: "application/javascript", ext: ".js", note: "JavaScript uploads can hijack same-origin service workers or scripts"},
	}
	var warnings []string
	for _, item := range risky {
		mimeBlocked := c.IsMIMEBlocked(item.mime)
		extBlocked := false
		for _, b := range c.BlockedExtensions {
			if normalizeExtPattern(b) == item.ext {
				extBlocked = true
				break
			}
		}
		if mimeBlocked && extBlocked {
			continue
		}
		mimeAllowed := len(c.AllowedMIMETypes) == 0
		for _, a := range c.AllowedMIMETypes {
			if matchMIMEPattern(a, item.mime) {
				mimeAllowed = true
				break
			}
		}
		extAllowed := len(c.AllowedExtensions) == 0
		for _, a := range c.AllowedExtensions {
			if normalizeExtPattern(a) == item.ext {
				extAllowed = true
				break
			}
		}
		if mimeAllowed && extAllowed && (!mimeBlocked || !extBlocked) {
			warnings = append(warnings, fmt.Sprintf("SECURITY_RISK[%s/%s]: %s; serve media from an isolated sandbox domain and keep attachment/sandbox headers enabled", item.mime, item.ext, item.note))
		}
	}
	return warnings
}

func normalizeMIME(raw string) string {
	return strings.ToLower(strings.TrimSpace(strings.Split(raw, ";")[0]))
}

func normalizeExtPattern(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v != "" && !strings.HasPrefix(v, ".") {
		v = "." + v
	}
	return v
}

func matchMIMEPattern(pattern, mime string) bool {
	p := normalizeMIME(pattern)
	if p == "" || mime == "" {
		return false
	}
	if p == "*" || p == "*/*" {
		return true
	}
	if strings.HasSuffix(p, "/*") {
		prefix := strings.TrimSuffix(p, "*")
		return strings.HasPrefix(mime, prefix)
	}
	return p == mime
}

func Load(path string) (Config, error) {
	dir := filepath.Dir(path)
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))

	loader, err := confy.New(
		confy.WithDotEnvAuto("."),
		confy.WithPath(dir),
		confy.WithFile(base),
		confy.WithFileType(confy.YAML),
		confy.WithEnvPrefix("MEDIA"),
	)
	if err != nil {
		return Config{}, err
	}

	var cfg Config
	if err := loader.Bind(&cfg); err != nil {
		return Config{}, err
	}
	if err := cfg.Access.NormalizeCredential(); err != nil {
		return Config{}, fmt.Errorf("normalize access credential: %w", err)
	}

	applyEnvMode(&cfg, os.Getenv("GO_ENV_MODE"))
	cfg.Normalize()
	if err := cfg.Formats.Validate(); err != nil {
		return Config{}, fmt.Errorf("validate formats: %w", err)
	}
	if err := cfg.CustomFields.Validate(); err != nil {
		return Config{}, fmt.Errorf("validate custom fields: %w", err)
	}
	if err := cfg.CORS.Validate(); err != nil {
		return Config{}, fmt.Errorf("validate cors: %w", err)
	}
	return cfg, nil
}

func applyEnvMode(cfg *Config, envMode string) {
	if strings.TrimSpace(cfg.Mode) != "" {
		return
	}
	switch strings.ToLower(strings.TrimSpace(envMode)) {
	case "development", "develop", "dev":
		cfg.Mode = "dev"
	case "test", "testing":
		cfg.Mode = "test"
	case "production", "prod", "pro":
		cfg.Mode = "pro"
	}
}

func (c *Config) Normalize() {
	if strings.TrimSpace(c.Name) == "" {
		c.Name = defaultName
	}
	if strings.TrimSpace(c.Mode) == "" {
		c.Mode = defaultMode
	}
	if strings.TrimSpace(c.Host) == "" {
		c.Host = defaultHost
	}
	if c.Port <= 0 || c.Port > 65535 {
		c.Port = defaultPort
	}
	if c.Timeout <= 0 {
		c.Timeout = defaultTimeout
	}
	if c.MaxConns <= 0 {
		c.MaxConns = defaultMaxConns
	}
	if c.MaxBytes <= 0 {
		c.MaxBytes = defaultMaxBytes
	}
	if c.CpuThreshold <= 0 || c.CpuThreshold >= 1000 {
		c.CpuThreshold = defaultCPUThreshold
	}
	if c.Upload.MaxFileSizeBytes <= 0 {
		c.Upload.MaxFileSizeBytes = defaultMaxFileSize
	}
	if c.Upload.MultipartThresholdBytes <= 0 {
		c.Upload.MultipartThresholdBytes = defaultMultipartThreshold
	}
	if c.Upload.MultipartPartSizeBytes <= 0 {
		c.Upload.MultipartPartSizeBytes = defaultMultipartPartSize
	}
	if c.Upload.TransferTimeoutSeconds <= 0 {
		c.Upload.TransferTimeoutSeconds = defaultTransferTimeoutSec
	}
	if c.Upload.AllowedMIMETypes == nil {
		c.Upload.AllowedMIMETypes = append([]string(nil), defaultAllowedMIMETypes...)
	}
	if c.Upload.BlockedMIMETypes == nil {
		c.Upload.BlockedMIMETypes = append([]string(nil), defaultBlockedMIMETypes...)
	}
	if c.Upload.BlockedExtensions == nil {
		c.Upload.BlockedExtensions = append([]string(nil), defaultBlockedExtensions...)
	}
}

func (c Config) ToRestConf() rest.RestConf {
	middlewares := c.Middlewares
	middlewares.Log = false
	return rest.RestConf{
		ServiceConf: service.ServiceConf{
			Name: c.Name,
			Mode: c.Mode,
			Log:  c.Log,
		},
		Host:             c.Host,
		Port:             c.Port,
		CertFile:         c.CertFile,
		KeyFile:          c.KeyFile,
		Verbose:          c.Verbose,
		MaxConns:         c.MaxConns,
		MaxBytes:         c.MaxBytes,
		Timeout:          c.Timeout,
		CpuThreshold:     c.CpuThreshold,
		Signature:        c.Signature,
		Middlewares:      middlewares,
		TraceIgnorePaths: c.TraceIgnorePaths,
	}
}
