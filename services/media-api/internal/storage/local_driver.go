package storage

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/aittacms/services/services/media-api/internal/localstore"
)

type LocalDriver struct {
	engine        *localstore.Engine
	publicBaseURL string
	uploadBaseURL string
}

func NewLocalDriver(engine *localstore.Engine, publicBaseURL, uploadBaseURL string) (*LocalDriver, error) {
	if engine == nil {
		return nil, errors.New("localstore engine is required")
	}
	pub := strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	if pub == "" {
		pub = engine.PublicPath()
	}
	up := strings.TrimRight(strings.TrimSpace(uploadBaseURL), "/")
	if up == "" {
		up = engine.UploadBaseURL()
	}
	return &LocalDriver{
		engine:        engine,
		publicBaseURL: pub,
		uploadBaseURL: up,
	}, nil
}

func (d *LocalDriver) Provider() Provider { return ProviderLocal }
func (d *LocalDriver) BaseURL() string    { return d.uploadBaseURL }

func (d *LocalDriver) PublicURL(key string) (string, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return "", err
	}
	return d.publicBaseURL + "/" + cleaned, nil
}

func (d *LocalDriver) SignReadURL(_ context.Context, key string, ttl time.Duration) (SignedReadURL, error) {
	vis, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return SignedReadURL{}, err
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	expiresAt := d.engine.Now().Add(ttl)
	if vis == VisibilityPublic {
		return SignedReadURL{URL: d.publicBaseURL + "/" + cleaned, ExpiresAt: expiresAt}, nil
	}
	q := d.engine.Signer().SignRead(localstore.ReadClaims{
		Key:       cleaned,
		ExpiresAt: expiresAt.Unix(),
	})
	return SignedReadURL{
		URL:       d.publicBaseURL + "/" + cleaned + "?" + q.Encode(),
		ExpiresAt: expiresAt,
	}, nil
}

func (d *LocalDriver) SignSinglePut(_ context.Context, req SinglePutRequest) (PresignedTransfer, error) {
	_, cleaned, err := ParseObjectKey(req.Key)
	if err != nil {
		return PresignedTransfer{}, err
	}
	if req.TTL <= 0 {
		req.TTL = 15 * time.Minute
	}
	expiresAt := d.engine.Now().Add(req.TTL).Unix()
	q := d.engine.Signer().SignSinglePut(localstore.SinglePutClaims{
		Key:                cleaned,
		UploadID:           req.UploadID,
		ItemID:             req.ItemID,
		SizeBytes:          req.SizeBytes,
		ContentType:        req.ContentType,
		ContentDisposition: req.ContentDisposition,
		ExpiresAt:          expiresAt,
	})
	reqPath := localstore.ObjectsRoutePrefix + "/" + cleaned + "?" + q.Encode()
	return PresignedTransfer{
		Method:  "PUT",
		Path:    reqPath,
		URL:     joinURL(d.uploadBaseURL, reqPath),
		Headers: map[string]string{"Content-Type": req.ContentType},
	}, nil
}

func (d *LocalDriver) InitiateMultipart(ctx context.Context, key, contentType, contentDisposition string) (string, error) {
	id, err := d.engine.InitiateMultipart(ctx, key, contentType, contentDisposition)
	if err != nil {
		return "", mapLocalError(err)
	}
	return id, nil
}

func (d *LocalDriver) SignUploadPart(_ context.Context, req UploadPartRequest) (PresignedTransfer, error) {
	_, cleaned, err := ParseObjectKey(req.Key)
	if err != nil {
		return PresignedTransfer{}, err
	}
	if req.TTL <= 0 {
		req.TTL = 15 * time.Minute
	}
	expiresAt := d.engine.Now().Add(req.TTL).Unix()
	q := d.engine.Signer().SignPartPut(localstore.PartPutClaims{
		Key:              cleaned,
		ProviderUploadID: req.ProviderUploadID,
		PartNumber:       req.PartNumber,
		SizeBytes:        req.SizeBytes,
		ExpiresAt:        expiresAt,
	})
	reqPath := localstore.ObjectsRoutePrefix + "/" + cleaned + "?" + q.Encode()
	return PresignedTransfer{
		Method:  "PUT",
		Path:    reqPath,
		URL:     joinURL(d.uploadBaseURL, reqPath),
		Headers: map[string]string{},
	}, nil
}

func (d *LocalDriver) ListParts(ctx context.Context, key, providerUploadID string) ([]UploadedPart, error) {
	parts, err := d.engine.ListParts(ctx, key, providerUploadID)
	if err != nil {
		return nil, mapLocalError(err)
	}
	out := make([]UploadedPart, len(parts))
	for i, p := range parts {
		out[i] = UploadedPart{PartNumber: p.PartNumber, Size: p.Size, ETag: p.ETag}
	}
	return out, nil
}

func (d *LocalDriver) CompleteMultipart(ctx context.Context, key, providerUploadID string, parts []CompletedPart) (ObjectMeta, error) {
	converted := make([]localstore.CompletedPart, len(parts))
	for i, p := range parts {
		converted[i] = localstore.CompletedPart{PartNumber: p.PartNumber, ETag: p.ETag}
	}
	meta, err := d.engine.CompleteMultipart(ctx, key, providerUploadID, converted)
	if err != nil {
		return ObjectMeta{}, mapLocalError(err)
	}
	return toStorageMeta(meta), nil
}

func (d *LocalDriver) AbortMultipart(ctx context.Context, key, providerUploadID string) error {
	return mapLocalError(d.engine.AbortMultipart(ctx, key, providerUploadID))
}

func (d *LocalDriver) InspectObject(ctx context.Context, key string, headerBytes int) (ObjectMeta, []byte, error) {
	meta, hdr, err := d.engine.Inspect(ctx, key, headerBytes)
	if err != nil {
		return ObjectMeta{}, nil, mapLocalError(err)
	}
	return toStorageMeta(meta), hdr, nil
}

func (d *LocalDriver) GetObject(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	f, meta, err := d.engine.Open(ctx, key)
	if err != nil {
		return nil, ObjectMeta{}, mapLocalError(err)
	}
	return f, toStorageMeta(meta), nil
}

func (d *LocalDriver) PutObject(ctx context.Context, key, contentType string, body io.Reader, size int64) (ObjectMeta, error) {
	meta, err := d.engine.PutStream(ctx, key, contentType, "", body, size)
	if err != nil {
		return ObjectMeta{}, mapLocalError(err)
	}
	return toStorageMeta(meta), nil
}

func (d *LocalDriver) DeleteObjects(ctx context.Context, keys []string) error {
	return mapLocalError(d.engine.Delete(ctx, keys))
}

func toStorageMeta(m localstore.ObjectMeta) ObjectMeta {
	return ObjectMeta{
		Key:         m.Key,
		ContentType: m.ContentType,
		Size:        m.Size,
		ETag:        m.ETag,
		SHA256:      m.SHA256,
		Width:       m.Width,
		Height:      m.Height,
	}
}

func mapLocalError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, localstore.ErrObjectNotFound):
		return ErrObjectNotFound
	case errors.Is(err, localstore.ErrInvalidKey):
		return ErrInvalidKey
	case errors.Is(err, localstore.ErrUploadNotFound):
		return ErrUploadNotFound
	case errors.Is(err, localstore.ErrInvalidPartOrder):
		return ErrInvalidPartOrder
	default:
		return err
	}
}

func joinURL(base, rel string) string {
	if base == "" {
		return rel
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(rel, "/")
}
