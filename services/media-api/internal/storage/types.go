package storage

import (
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"time"
)

type Provider string

const (
	ProviderLocal      Provider = "local"
	ProviderTencentCOS Provider = "tencent_cos"
	ProviderAliyunOSS  Provider = "aliyun_oss"
)

type Visibility string

const (
	VisibilityPublic  Visibility = "public"
	VisibilityPrivate Visibility = "private"
)

var (
	ErrObjectNotFound   = errors.New("storage object not found")
	ErrInvalidKey       = errors.New("invalid storage object key")
	ErrInvalidProvider  = errors.New("invalid or unsupported storage provider")
	ErrUploadNotFound   = errors.New("multipart upload not found")
	ErrInvalidPartOrder = errors.New("invalid or mismatched multipart parts")
)

type ObjectMeta struct {
	Key         string
	ContentType string
	Size        int64
	ETag        string
	SHA256      string
	Width       int
	Height      int
}

type PresignedTransfer struct {
	Method  string
	Path    string
	URL     string
	Headers map[string]string
}

type SignedReadURL struct {
	URL       string
	ExpiresAt time.Time
}

type SinglePutRequest struct {
	Key                string
	UploadID           string
	ItemID             string
	ContentType        string
	ContentDisposition string
	SizeBytes          int64
	TTL                time.Duration
}

type UploadPartRequest struct {
	Key              string
	ProviderUploadID string
	PartNumber       int
	SizeBytes        int64
	TTL              time.Duration
}

type UploadedPart struct {
	PartNumber int
	Size       int64
	ETag       string
}

type CompletedPart struct {
	PartNumber int
	ETag       string
}

type Driver interface {
	Provider() Provider
	BaseURL() string
	PublicURL(key string) (string, error)
	SignReadURL(ctx context.Context, key string, ttl time.Duration) (SignedReadURL, error)
	SignSinglePut(ctx context.Context, req SinglePutRequest) (PresignedTransfer, error)
	InitiateMultipart(ctx context.Context, key, contentType, contentDisposition string) (string, error)
	SignUploadPart(ctx context.Context, req UploadPartRequest) (PresignedTransfer, error)
	ListParts(ctx context.Context, key, providerUploadID string) ([]UploadedPart, error)
	CompleteMultipart(ctx context.Context, key, providerUploadID string, parts []CompletedPart) (ObjectMeta, error)
	AbortMultipart(ctx context.Context, key, providerUploadID string) error
	InspectObject(ctx context.Context, key string, headerBytes int) (ObjectMeta, []byte, error)
	GetObject(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error)
	PutObject(ctx context.Context, key, contentType string, body io.Reader, size int64) (ObjectMeta, error)
	DeleteObjects(ctx context.Context, keys []string) error
}

func BuildObjectKey(vis Visibility, objectUUID, ext string) string {
	prefix := "uploads"
	if vis == VisibilityPrivate {
		prefix = "private"
	}
	cleanExt := normalizeExt(ext)
	return prefix + "/" + objectUUID + cleanExt
}

func BuildFormatKey(vis Visibility, objectUUID, formatName, ext string) string {
	prefix := "uploads"
	if vis == VisibilityPrivate {
		prefix = "private"
	}
	cleanExt := normalizeExt(ext)
	return prefix + "/" + objectUUID + "_" + formatName + cleanExt
}

func ParseObjectKey(raw string) (Visibility, string, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "/"))
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 || parts[1] == "" || strings.HasPrefix(parts[1], ".") || strings.Contains(parts[1], "..") || path.Base(parts[1]) != parts[1] {
		return "", "", ErrInvalidKey
	}
	switch parts[0] {
	case "uploads":
		return VisibilityPublic, trimmed, nil
	case "private":
		return VisibilityPrivate, trimmed, nil
	default:
		return "", "", ErrInvalidKey
	}
}

func normalizeExt(ext string) string {
	e := strings.ToLower(strings.TrimSpace(ext))
	if e == "" {
		return ""
	}
	if !strings.HasPrefix(e, ".") {
		e = "." + e
	}
	return e
}
