package localstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "golang.org/x/image/webp"
)

const (
	streamBufSize      = 64 << 10
	inspectHeaderLimit = 32 << 10
)

var (
	ErrInvalidKey       = errors.New("invalid storage object key")
	ErrObjectNotFound   = errors.New("storage object not found")
	ErrUploadNotFound   = errors.New("multipart upload not found")
	ErrSizeMismatch     = errors.New("uploaded object size does not match declared size")
	ErrInvalidPartOrder = errors.New("invalid or mismatched multipart parts")
	ErrUnsafePath       = errors.New("unsafe filesystem path")
)

type Config struct {
	Root          string
	PublicPath    string
	UploadBaseURL string
	Secret        []byte
	Now           func() time.Time
}

type ObjectMeta struct {
	Key                string    `json:"key"`
	ContentType        string    `json:"contentType"`
	ContentDisposition string    `json:"contentDisposition,omitempty"`
	Size               int64     `json:"size"`
	SHA256             string    `json:"sha256"`
	ETag               string    `json:"etag"`
	Width              int       `json:"width,omitempty"`
	Height             int       `json:"height,omitempty"`
	CreatedAt          time.Time `json:"createdAt"`
}

type UploadedPart struct {
	PartNumber int    `json:"partNumber"`
	Size       int64  `json:"size"`
	ETag       string `json:"etag"`
	SHA256     string `json:"sha256"`
}

type CompletedPart struct {
	PartNumber int
	ETag       string
}

type multipartManifest struct {
	ProviderUploadID   string    `json:"providerUploadId"`
	Key                string    `json:"key"`
	ContentType        string    `json:"contentType"`
	ContentDisposition string    `json:"contentDisposition,omitempty"`
	CreatedAt          time.Time `json:"createdAt"`
}

type Engine struct {
	root          string
	publicPath    string
	uploadBaseURL string
	signer        *Signer
	now           func() time.Time
}

func NewEngine(cfg Config) (*Engine, error) {
	if strings.TrimSpace(cfg.Root) == "" {
		return nil, errors.New("localstore root is required")
	}
	if err := os.MkdirAll(cfg.Root, 0o750); err != nil {
		return nil, fmt.Errorf("create localstore root: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(cfg.Root)
	if err != nil {
		return nil, fmt.Errorf("resolve localstore root: %w", err)
	}
	absRoot, err := filepath.Abs(resolved)
	if err != nil {
		return nil, fmt.Errorf("abs localstore root: %w", err)
	}
	for _, sub := range []string{"uploads", "private", ".tmp", ".meta", ".meta/uploads", ".meta/private", ".multipart"} {
		if err := os.MkdirAll(filepath.Join(absRoot, sub), 0o750); err != nil {
			return nil, fmt.Errorf("create localstore dir %s: %w", sub, err)
		}
	}
	signer, err := NewSigner(cfg.Secret)
	if err != nil {
		return nil, err
	}
	pubPath := strings.TrimSpace(cfg.PublicPath)
	if pubPath == "" {
		pubPath = "/media"
	}
	if !strings.HasPrefix(pubPath, "/") || pubPath == "/" || strings.Contains(pubPath, "..") || strings.ContainsAny(pubPath, "?#") {
		return nil, errors.New("invalid localstore publicPath")
	}
	pubPath = strings.TrimRight(pubPath, "/")

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &Engine{
		root:          absRoot,
		publicPath:    pubPath,
		uploadBaseURL: strings.TrimRight(strings.TrimSpace(cfg.UploadBaseURL), "/"),
		signer:        signer,
		now:           nowFn,
	}, nil
}

func (e *Engine) Root() string          { return e.root }
func (e *Engine) PublicPath() string    { return e.publicPath }
func (e *Engine) UploadBaseURL() string { return e.uploadBaseURL }
func (e *Engine) Signer() *Signer       { return e.signer }
func (e *Engine) Now() time.Time        { return e.now().UTC() }

func CleanKey(raw string) (visibility, filename, cleaned string, err error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "/"))
	if trimmed == "" || strings.Contains(trimmed, "\\") || strings.Contains(trimmed, "..") {
		return "", "", "", ErrInvalidKey
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 {
		return "", "", "", ErrInvalidKey
	}
	visibility, filename = parts[0], parts[1]
	if visibility != "uploads" && visibility != "private" {
		return "", "", "", ErrInvalidKey
	}
	if filename == "" || strings.HasPrefix(filename, ".") || path.Base(filename) != filename {
		return "", "", "", ErrInvalidKey
	}
	for _, r := range filename {
		if r < 32 || r == '/' || r == '\\' {
			return "", "", "", ErrInvalidKey
		}
	}
	return visibility, filename, visibility + "/" + filename, nil
}

func (e *Engine) PutSingleStream(ctx context.Context, key, contentType, contentDisposition string, body io.Reader, expectedSize int64) (ObjectMeta, error) {
	if expectedSize < 0 {
		return ObjectMeta{}, ErrSizeMismatch
	}
	return e.putStream(ctx, key, contentType, contentDisposition, body, expectedSize, true)
}

func (e *Engine) PutStream(ctx context.Context, key, contentType, contentDisposition string, body io.Reader, size int64) (ObjectMeta, error) {
	return e.putStream(ctx, key, contentType, contentDisposition, body, size, size >= 0)
}

func (e *Engine) putStream(ctx context.Context, key, contentType, contentDisposition string, body io.Reader, expectedSize int64, exactSize bool) (ObjectMeta, error) {
	if err := ctx.Err(); err != nil {
		return ObjectMeta{}, err
	}
	visibility, filename, cleaned, err := CleanKey(key)
	if err != nil {
		return ObjectMeta{}, err
	}
	targetPath, err := e.safeJoin(visibility, filename)
	if err != nil {
		return ObjectMeta{}, err
	}
	tmpFile, err := os.CreateTemp(filepath.Join(e.root, ".tmp"), "obj-*")
	if err != nil {
		return ObjectMeta{}, err
	}
	tmpName := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		_ = tmpFile.Close()
		if cleanupTmp {
			_ = os.Remove(tmpName)
		}
	}()

	src := body
	if exactSize {
		src = io.LimitReader(body, expectedSize+1)
	}
	hasher := sha256.New()
	headerBuf := &limitedBuffer{max: inspectHeaderLimit}
	mw := io.MultiWriter(tmpFile, hasher, headerBuf)

	buf := make([]byte, streamBufSize)
	written, copyErr := io.CopyBuffer(mw, src, buf)
	if copyErr != nil {
		return ObjectMeta{}, copyErr
	}
	if exactSize && written != expectedSize {
		return ObjectMeta{}, ErrSizeMismatch
	}
	if err := tmpFile.Sync(); err != nil {
		return ObjectMeta{}, err
	}
	if err := tmpFile.Close(); err != nil {
		return ObjectMeta{}, err
	}

	digest := hex.EncodeToString(hasher.Sum(nil))
	detectedMIME, width, height := inspectBytes(headerBuf.Bytes(), contentType, filename)
	if contentType == "" {
		contentType = detectedMIME
	}
	meta := ObjectMeta{
		Key:                cleaned,
		ContentType:        contentType,
		ContentDisposition: contentDisposition,
		Size:               written,
		SHA256:             digest,
		ETag:               digest,
		Width:              width,
		Height:             height,
		CreatedAt:          e.Now(),
	}
	if err := e.writeMeta(visibility, filename, meta); err != nil {
		return ObjectMeta{}, err
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		_ = os.Remove(e.metaPath(visibility, filename))
		return ObjectMeta{}, err
	}
	cleanupTmp = false
	return meta, nil
}

func (e *Engine) InitiateMultipart(ctx context.Context, key, contentType, contentDisposition string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	_, _, cleaned, err := CleanKey(key)
	if err != nil {
		return "", err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	uploadID := id.String()
	dir, err := e.multipartDir(uploadID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	manifest := multipartManifest{
		ProviderUploadID:   uploadID,
		Key:                cleaned,
		ContentType:        contentType,
		ContentDisposition: contentDisposition,
		CreatedAt:          e.Now(),
	}
	if err := writeJSONAtomic(filepath.Join(dir, "manifest.json"), manifest); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return uploadID, nil
}

func (e *Engine) PutPartStream(ctx context.Context, key, providerUploadID string, partNumber int, body io.Reader, expectedSize int64) (UploadedPart, error) {
	if err := ctx.Err(); err != nil {
		return UploadedPart{}, err
	}
	if partNumber < 1 || partNumber > 10000 || expectedSize <= 0 {
		return UploadedPart{}, ErrInvalidPartOrder
	}
	_, _, cleaned, err := CleanKey(key)
	if err != nil {
		return UploadedPart{}, err
	}
	manifest, dir, err := e.loadMultipartManifest(providerUploadID)
	if err != nil {
		return UploadedPart{}, err
	}
	if manifest.Key != cleaned {
		return UploadedPart{}, ErrUploadNotFound
	}

	tmpFile, err := os.CreateTemp(filepath.Join(e.root, ".tmp"), "part-*")
	if err != nil {
		return UploadedPart{}, err
	}
	tmpName := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		_ = tmpFile.Close()
		if cleanupTmp {
			_ = os.Remove(tmpName)
		}
	}()

	hasher := sha256.New()
	mw := io.MultiWriter(tmpFile, hasher)
	buf := make([]byte, streamBufSize)
	written, err := io.CopyBuffer(mw, io.LimitReader(body, expectedSize+1), buf)
	if err != nil {
		return UploadedPart{}, err
	}
	if written != expectedSize {
		return UploadedPart{}, ErrSizeMismatch
	}
	if err := tmpFile.Close(); err != nil {
		return UploadedPart{}, err
	}

	digest := hex.EncodeToString(hasher.Sum(nil))
	part := UploadedPart{
		PartNumber: partNumber,
		Size:       written,
		ETag:       digest,
		SHA256:     digest,
	}
	partDataPath := filepath.Join(dir, fmt.Sprintf("part-%05d.bin", partNumber))
	partMetaPath := filepath.Join(dir, fmt.Sprintf("part-%05d.json", partNumber))
	if err := os.Rename(tmpName, partDataPath); err != nil {
		return UploadedPart{}, err
	}
	cleanupTmp = false
	if err := writeJSONAtomic(partMetaPath, part); err != nil {
		return UploadedPart{}, err
	}
	return part, nil
}

func (e *Engine) ListParts(ctx context.Context, key, providerUploadID string) ([]UploadedPart, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_, _, cleaned, err := CleanKey(key)
	if err != nil {
		return nil, err
	}
	manifest, dir, err := e.loadMultipartManifest(providerUploadID)
	if err != nil {
		return nil, err
	}
	if manifest.Key != cleaned {
		return nil, ErrUploadNotFound
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var parts []UploadedPart
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "part-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		var part UploadedPart
		if err := json.Unmarshal(raw, &part); err != nil {
			return nil, err
		}
		parts = append(parts, part)
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].PartNumber < parts[j].PartNumber })
	return parts, nil
}

func (e *Engine) CompleteMultipart(ctx context.Context, key, providerUploadID string, parts []CompletedPart) (ObjectMeta, error) {
	if err := ctx.Err(); err != nil {
		return ObjectMeta{}, err
	}
	visibility, filename, cleaned, err := CleanKey(key)
	if err != nil {
		return ObjectMeta{}, err
	}
	manifest, dir, err := e.loadMultipartManifest(providerUploadID)
	if err != nil {
		return ObjectMeta{}, err
	}
	if manifest.Key != cleaned {
		return ObjectMeta{}, ErrUploadNotFound
	}
	if len(parts) == 0 {
		return ObjectMeta{}, ErrInvalidPartOrder
	}

	sorted := append([]CompletedPart(nil), parts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].PartNumber < sorted[j].PartNumber })
	for idx, p := range sorted {
		if p.PartNumber != idx+1 {
			return ObjectMeta{}, ErrInvalidPartOrder
		}
	}

	tmpFile, err := os.CreateTemp(filepath.Join(e.root, ".tmp"), "merge-*")
	if err != nil {
		return ObjectMeta{}, err
	}
	tmpName := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		_ = tmpFile.Close()
		if cleanupTmp {
			_ = os.Remove(tmpName)
		}
	}()

	hasher := sha256.New()
	headerBuf := &limitedBuffer{max: inspectHeaderLimit}
	mw := io.MultiWriter(tmpFile, hasher, headerBuf)
	buf := make([]byte, streamBufSize)
	var totalSize int64

	for _, reqPart := range sorted {
		metaRaw, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("part-%05d.json", reqPart.PartNumber)))
		if err != nil {
			return ObjectMeta{}, ErrInvalidPartOrder
		}
		var partMeta UploadedPart
		if err := json.Unmarshal(metaRaw, &partMeta); err != nil {
			return ObjectMeta{}, ErrInvalidPartOrder
		}
		reqETag := strings.Trim(strings.TrimSpace(reqPart.ETag), "\"")
		if reqETag != "" && !strings.EqualFold(reqETag, partMeta.ETag) {
			return ObjectMeta{}, ErrInvalidPartOrder
		}
		partFile, err := os.Open(filepath.Join(dir, fmt.Sprintf("part-%05d.bin", reqPart.PartNumber)))
		if err != nil {
			return ObjectMeta{}, ErrInvalidPartOrder
		}
		n, copyErr := io.CopyBuffer(mw, partFile, buf)
		_ = partFile.Close()
		if copyErr != nil {
			return ObjectMeta{}, copyErr
		}
		if n != partMeta.Size {
			return ObjectMeta{}, ErrInvalidPartOrder
		}
		totalSize += n
	}

	if err := tmpFile.Sync(); err != nil {
		return ObjectMeta{}, err
	}
	if err := tmpFile.Close(); err != nil {
		return ObjectMeta{}, err
	}

	targetPath, err := e.safeJoin(visibility, filename)
	if err != nil {
		return ObjectMeta{}, err
	}
	digest := hex.EncodeToString(hasher.Sum(nil))
	detectedMIME, width, height := inspectBytes(headerBuf.Bytes(), manifest.ContentType, filename)
	ct := manifest.ContentType
	if ct == "" {
		ct = detectedMIME
	}
	meta := ObjectMeta{
		Key:                cleaned,
		ContentType:        ct,
		ContentDisposition: manifest.ContentDisposition,
		Size:               totalSize,
		SHA256:             digest,
		ETag:               digest,
		Width:              width,
		Height:             height,
		CreatedAt:          e.Now(),
	}
	if err := e.writeMeta(visibility, filename, meta); err != nil {
		return ObjectMeta{}, err
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		_ = os.Remove(e.metaPath(visibility, filename))
		return ObjectMeta{}, err
	}
	cleanupTmp = false
	_ = os.RemoveAll(dir)
	return meta, nil
}

func (e *Engine) AbortMultipart(ctx context.Context, key, providerUploadID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, _, cleaned, err := CleanKey(key)
	if err != nil {
		return err
	}
	manifest, dir, err := e.loadMultipartManifest(providerUploadID)
	if errors.Is(err, ErrUploadNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if manifest.Key != cleaned {
		return ErrUploadNotFound
	}
	return os.RemoveAll(dir)
}

func (e *Engine) Inspect(ctx context.Context, key string, headerBytes int) (ObjectMeta, []byte, error) {
	if err := ctx.Err(); err != nil {
		return ObjectMeta{}, nil, err
	}
	visibility, filename, cleaned, err := CleanKey(key)
	if err != nil {
		return ObjectMeta{}, nil, err
	}
	objPath, err := e.safeExistingPath(visibility, filename)
	if err != nil {
		return ObjectMeta{}, nil, err
	}
	stat, err := os.Stat(objPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ObjectMeta{}, nil, ErrObjectNotFound
		}
		return ObjectMeta{}, nil, err
	}
	if !stat.Mode().IsRegular() {
		return ObjectMeta{}, nil, ErrUnsafePath
	}

	meta, err := e.readMeta(visibility, filename)
	if err != nil {
		meta = ObjectMeta{
			Key:       cleaned,
			Size:      stat.Size(),
			CreatedAt: stat.ModTime().UTC(),
		}
	}
	if headerBytes <= 0 {
		return meta, nil, nil
	}
	f, err := os.Open(objPath)
	if err != nil {
		return ObjectMeta{}, nil, err
	}
	defer f.Close()
	hdr, err := io.ReadAll(io.LimitReader(f, int64(headerBytes)))
	if err != nil {
		return ObjectMeta{}, nil, err
	}
	return meta, hdr, nil
}

func (e *Engine) Open(ctx context.Context, key string) (*os.File, ObjectMeta, error) {
	if err := ctx.Err(); err != nil {
		return nil, ObjectMeta{}, err
	}
	visibility, filename, cleaned, err := CleanKey(key)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	objPath, err := e.safeExistingPath(visibility, filename)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	stat, err := os.Stat(objPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ObjectMeta{}, ErrObjectNotFound
		}
		return nil, ObjectMeta{}, err
	}
	if !stat.Mode().IsRegular() {
		return nil, ObjectMeta{}, ErrUnsafePath
	}
	meta, err := e.readMeta(visibility, filename)
	if err != nil {
		meta = ObjectMeta{
			Key:       cleaned,
			Size:      stat.Size(),
			CreatedAt: stat.ModTime().UTC(),
		}
	}
	f, err := os.Open(objPath)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	return f, meta, nil
}

func (e *Engine) Delete(ctx context.Context, keys []string) error {
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		visibility, filename, _, err := CleanKey(key)
		if err != nil {
			continue
		}
		if err := os.Remove(filepath.Join(e.root, visibility, filename)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Remove(e.metaPath(visibility, filename)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (e *Engine) safeJoin(visibility, filename string) (string, error) {
	target := filepath.Join(e.root, visibility, filename)
	rel, err := filepath.Rel(e.root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrUnsafePath
	}
	return target, nil
}

func (e *Engine) safeExistingPath(visibility, filename string) (string, error) {
	target, err := e.safeJoin(visibility, filename)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrObjectNotFound
		}
		return "", err
	}
	rel, err := filepath.Rel(e.root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrUnsafePath
	}
	return resolved, nil
}

func (e *Engine) metaPath(visibility, filename string) string {
	return filepath.Join(e.root, ".meta", visibility, filename+".json")
}

func (e *Engine) writeMeta(visibility, filename string, meta ObjectMeta) error {
	return writeJSONAtomic(e.metaPath(visibility, filename), meta)
}

func (e *Engine) readMeta(visibility, filename string) (ObjectMeta, error) {
	raw, err := os.ReadFile(e.metaPath(visibility, filename))
	if err != nil {
		return ObjectMeta{}, err
	}
	var meta ObjectMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return ObjectMeta{}, err
	}
	return meta, nil
}

func (e *Engine) multipartDir(uploadID string) (string, error) {
	if _, err := uuid.Parse(uploadID); err != nil {
		return "", ErrUploadNotFound
	}
	return filepath.Join(e.root, ".multipart", uploadID), nil
}

func (e *Engine) loadMultipartManifest(uploadID string) (multipartManifest, string, error) {
	dir, err := e.multipartDir(uploadID)
	if err != nil {
		return multipartManifest{}, "", err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return multipartManifest{}, "", ErrUploadNotFound
		}
		return multipartManifest{}, "", err
	}
	var manifest multipartManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return multipartManifest{}, "", err
	}
	return manifest, dir, nil
}

func writeJSONAtomic(dest string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".meta-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return err
	}
	cleanup = false
	return nil
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len() < b.max {
		take := len(p)
		if take > b.max-b.buf.Len() {
			take = b.max - b.buf.Len()
		}
		_, _ = b.buf.Write(p[:take])
	}
	return len(p), nil
}

func (b *limitedBuffer) Bytes() []byte { return b.buf.Bytes() }

func inspectBytes(header []byte, declaredMIME, filename string) (mime string, width, height int) {
	mime = http.DetectContentType(header)
	if strings.HasPrefix(mime, "image/") {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(header)); err == nil {
			width, height = cfg.Width, cfg.Height
		}
	}
	if mime == "application/octet-stream" && declaredMIME != "" {
		mime = declaredMIME
	}
	_ = filename
	return mime, width, height
}

func IsDangerousInlineType(contentType, filename string) bool {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	switch ct {
	case "text/html", "application/xhtml+xml", "image/svg+xml", "text/xml", "application/xml", "text/javascript", "application/javascript":
		return true
	}
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".html", ".htm", ".svg", ".xml", ".xhtml", ".js", ".mjs":
		return true
	}
	return false
}

func ParseContentLengthHeader(raw string) (int64, bool) {
	if strings.TrimSpace(raw) == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}
