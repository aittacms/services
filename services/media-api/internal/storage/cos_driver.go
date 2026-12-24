package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tencentyun/cos-go-sdk-v5"
)

type COSConfig struct {
	Bucket       string
	Region       string
	Endpoint     string
	BaseURL      string
	SecretID     string
	SecretKey    string
	SessionToken string
	HTTPClient   *http.Client
	Now          func() time.Time
}

type TencentCOSDriver struct {
	bucket       string
	region       string
	endpointURL  string
	publicBase   string
	secretID     string
	secretKey    string
	sessionToken string
	client       *cos.Client
	now          func() time.Time
}

func NewTencentCOSDriver(cfg COSConfig) (*TencentCOSDriver, error) {
	bucket := strings.TrimSpace(cfg.Bucket)
	region := strings.TrimSpace(cfg.Region)
	secretID := strings.TrimSpace(cfg.SecretID)
	secretKey := strings.TrimSpace(cfg.SecretKey)
	if bucket == "" || region == "" || secretID == "" || secretKey == "" {
		return nil, errors.New("tencent cos bucket, region, secretId and secretKey are required")
	}

	endpoint := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if endpoint == "" {
		endpoint = fmt.Sprintf("https://%s.cos.%s.myqcloud.com", bucket, region)
	}
	parsedBucketURL, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("parse cos endpoint: %w", err)
	}
	serviceURL, _ := url.Parse(fmt.Sprintf("%s://cos.%s.myqcloud.com", parsedBucketURL.Scheme, region))

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 60 * time.Second}
	}
	transport := httpClient.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	authedHTTP := &http.Client{
		Timeout: httpClient.Timeout,
		Transport: &cos.AuthorizationTransport{
			SecretID:     secretID,
			SecretKey:    secretKey,
			SessionToken: strings.TrimSpace(cfg.SessionToken),
			Transport:    transport,
		},
	}

	client := cos.NewClient(&cos.BaseURL{
		BucketURL:  parsedBucketURL,
		ServiceURL: serviceURL,
	}, authedHTTP)

	pubBase := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if pubBase == "" {
		pubBase = endpoint
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &TencentCOSDriver{
		bucket:       bucket,
		region:       region,
		endpointURL:  endpoint,
		publicBase:   pubBase,
		secretID:     secretID,
		secretKey:    secretKey,
		sessionToken: strings.TrimSpace(cfg.SessionToken),
		client:       client,
		now:          nowFn,
	}, nil
}

func (d *TencentCOSDriver) Provider() Provider { return ProviderTencentCOS }
func (d *TencentCOSDriver) BaseURL() string    { return d.endpointURL }

func (d *TencentCOSDriver) PublicURL(key string) (string, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return "", err
	}
	return d.publicBase + "/" + cleaned, nil
}

func (d *TencentCOSDriver) SignReadURL(ctx context.Context, key string, ttl time.Duration) (SignedReadURL, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return SignedReadURL{}, err
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	var opt *cos.PresignedURLOptions
	if d.sessionToken != "" {
		opt = &cos.PresignedURLOptions{
			Query: &url.Values{"x-cos-security-token": {d.sessionToken}},
		}
	}
	u, err := d.client.Object.GetPresignedURL(ctx, http.MethodGet, cleaned, d.secretID, d.secretKey, ttl, opt)
	if err != nil {
		return SignedReadURL{}, err
	}
	return SignedReadURL{URL: u.String(), ExpiresAt: d.now().UTC().Add(ttl)}, nil
}

func (d *TencentCOSDriver) SignSinglePut(ctx context.Context, req SinglePutRequest) (PresignedTransfer, error) {
	_, cleaned, err := ParseObjectKey(req.Key)
	if err != nil {
		return PresignedTransfer{}, err
	}
	if req.TTL <= 0 {
		req.TTL = 15 * time.Minute
	}
	headers := map[string]string{
		"Content-Type": req.ContentType,
	}
	hdr := http.Header{}
	hdr.Set("Content-Type", req.ContentType)
	if req.ContentDisposition != "" {
		hdr.Set("Content-Disposition", req.ContentDisposition)
		headers["Content-Disposition"] = req.ContentDisposition
	}
	var q url.Values
	if d.sessionToken != "" {
		q = url.Values{"x-cos-security-token": {d.sessionToken}}
	}
	u, err := d.client.Object.GetPresignedURL(ctx, http.MethodPut, cleaned, d.secretID, d.secretKey, req.TTL, &cos.PresignedURLOptions{
		Header: &hdr,
		Query:  &q,
	})
	if err != nil {
		return PresignedTransfer{}, err
	}
	return PresignedTransfer{
		Method:  http.MethodPut,
		Path:    u.RequestURI(),
		URL:     u.String(),
		Headers: headers,
	}, nil
}

func (d *TencentCOSDriver) InitiateMultipart(ctx context.Context, key, contentType, contentDisposition string) (string, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return "", err
	}
	opt := &cos.InitiateMultipartUploadOptions{
		ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{
			ContentType:        contentType,
			ContentDisposition: contentDisposition,
		},
	}
	res, _, err := d.client.Object.InitiateMultipartUpload(ctx, cleaned, opt)
	if err != nil {
		return "", err
	}
	return res.UploadID, nil
}

func (d *TencentCOSDriver) SignUploadPart(ctx context.Context, req UploadPartRequest) (PresignedTransfer, error) {
	_, cleaned, err := ParseObjectKey(req.Key)
	if err != nil {
		return PresignedTransfer{}, err
	}
	if req.TTL <= 0 {
		req.TTL = 15 * time.Minute
	}
	q := url.Values{
		"uploadId":   {req.ProviderUploadID},
		"partNumber": {strconv.Itoa(req.PartNumber)},
	}
	if d.sessionToken != "" {
		q.Set("x-cos-security-token", d.sessionToken)
	}
	u, err := d.client.Object.GetPresignedURL(ctx, http.MethodPut, cleaned, d.secretID, d.secretKey, req.TTL, &cos.PresignedURLOptions{
		Query: &q,
	})
	if err != nil {
		return PresignedTransfer{}, err
	}
	return PresignedTransfer{
		Method:  http.MethodPut,
		Path:    u.RequestURI(),
		URL:     u.String(),
		Headers: map[string]string{},
	}, nil
}

func (d *TencentCOSDriver) ListParts(ctx context.Context, key, providerUploadID string) ([]UploadedPart, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return nil, err
	}
	var out []UploadedPart
	marker := ""
	for {
		res, resp, err := d.client.Object.ListParts(ctx, cleaned, providerUploadID, &cos.ObjectListPartsOptions{
			PartNumberMarker: marker,
			MaxParts:         "1000",
		})
		if err != nil {
			if isCOSNotFound(resp, err) {
				return nil, ErrUploadNotFound
			}
			return nil, err
		}
		for _, p := range res.Parts {
			out = append(out, UploadedPart{
				PartNumber: p.PartNumber,
				Size:       p.Size,
				ETag:       strings.Trim(p.ETag, `"`),
			})
		}
		if !res.IsTruncated || res.NextPartNumberMarker == "" {
			break
		}
		marker = res.NextPartNumberMarker
	}
	return out, nil
}

func (d *TencentCOSDriver) CompleteMultipart(ctx context.Context, key, providerUploadID string, parts []CompletedPart) (ObjectMeta, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return ObjectMeta{}, err
	}
	cosParts := make([]cos.Object, len(parts))
	for i, p := range parts {
		cosParts[i] = cos.Object{
			PartNumber: p.PartNumber,
			ETag:       `"` + strings.Trim(p.ETag, `"`) + `"`,
		}
	}
	res, resp, err := d.client.Object.CompleteMultipartUpload(ctx, cleaned, providerUploadID, &cos.CompleteMultipartUploadOptions{
		Parts: cosParts,
	})
	if err != nil {
		if isCOSNotFound(resp, err) {
			return ObjectMeta{}, ErrUploadNotFound
		}
		return ObjectMeta{}, err
	}
	headResp, err := d.client.Object.Head(ctx, cleaned, nil)
	if err != nil {
		return ObjectMeta{Key: cleaned, ETag: strings.Trim(res.ETag, `"`)}, nil
	}
	defer headResp.Body.Close()
	return ObjectMeta{
		Key:         cleaned,
		ContentType: headResp.Header.Get("Content-Type"),
		Size:        headResp.ContentLength,
		ETag:        strings.Trim(headResp.Header.Get("ETag"), `"`),
	}, nil
}

func (d *TencentCOSDriver) AbortMultipart(ctx context.Context, key, providerUploadID string) error {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return err
	}
	resp, err := d.client.Object.AbortMultipartUpload(ctx, cleaned, providerUploadID)
	if err != nil && isCOSNotFound(resp, err) {
		return nil
	}
	return err
}

func (d *TencentCOSDriver) InspectObject(ctx context.Context, key string, headerBytes int) (ObjectMeta, []byte, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return ObjectMeta{}, nil, err
	}
	resp, err := d.client.Object.Head(ctx, cleaned, nil)
	if err != nil {
		if isCOSNotFound(resp, err) {
			return ObjectMeta{}, nil, ErrObjectNotFound
		}
		return ObjectMeta{}, nil, err
	}
	_ = resp.Body.Close()
	meta := ObjectMeta{
		Key:         cleaned,
		ContentType: resp.Header.Get("Content-Type"),
		Size:        resp.ContentLength,
		ETag:        strings.Trim(resp.Header.Get("ETag"), `"`),
	}
	if headerBytes <= 0 || meta.Size <= 0 {
		return meta, nil, nil
	}
	end := int64(headerBytes) - 1
	if meta.Size-1 < end {
		end = meta.Size - 1
	}
	getResp, err := d.client.Object.Get(ctx, cleaned, &cos.ObjectGetOptions{
		Range: fmt.Sprintf("bytes=0-%d", end),
	})
	if err != nil {
		return ObjectMeta{}, nil, err
	}
	defer getResp.Body.Close()
	hdr, err := io.ReadAll(io.LimitReader(getResp.Body, int64(headerBytes)))
	if err != nil {
		return ObjectMeta{}, nil, err
	}
	return meta, hdr, nil
}

func (d *TencentCOSDriver) GetObject(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	resp, err := d.client.Object.Get(ctx, cleaned, nil)
	if err != nil {
		if isCOSNotFound(resp, err) {
			return nil, ObjectMeta{}, ErrObjectNotFound
		}
		return nil, ObjectMeta{}, err
	}
	return resp.Body, ObjectMeta{
		Key:         cleaned,
		ContentType: resp.Header.Get("Content-Type"),
		Size:        resp.ContentLength,
		ETag:        strings.Trim(resp.Header.Get("ETag"), `"`),
	}, nil
}

func (d *TencentCOSDriver) PutObject(ctx context.Context, key, contentType string, body io.Reader, size int64) (ObjectMeta, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return ObjectMeta{}, err
	}
	opt := &cos.ObjectPutOptions{
		ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{
			ContentType:   contentType,
			ContentLength: size,
		},
	}
	resp, err := d.client.Object.Put(ctx, cleaned, body, opt)
	if err != nil {
		return ObjectMeta{}, err
	}
	_ = resp.Body.Close()
	return ObjectMeta{
		Key:         cleaned,
		ContentType: contentType,
		Size:        size,
		ETag:        strings.Trim(resp.Header.Get("ETag"), `"`),
	}, nil
}

func (d *TencentCOSDriver) DeleteObjects(ctx context.Context, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	objs := make([]cos.Object, 0, len(keys))
	for _, key := range keys {
		_, cleaned, err := ParseObjectKey(key)
		if err != nil {
			continue
		}
		objs = append(objs, cos.Object{Key: cleaned})
	}
	if len(objs) == 0 {
		return nil
	}
	_, _, err := d.client.Object.DeleteMulti(ctx, &cos.ObjectDeleteMultiOptions{
		Objects: objs,
		Quiet:   true,
	})
	return err
}

func isCOSNotFound(resp *cos.Response, err error) bool {
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return true
	}
	var cosErr *cos.ErrorResponse
	if errors.As(err, &cosErr) && cosErr.Response != nil && cosErr.Response.StatusCode == http.StatusNotFound {
		return true
	}
	return false
}
