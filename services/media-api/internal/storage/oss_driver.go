package storage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type OSSConfig struct {
	Bucket          string
	Region          string
	Endpoint        string
	BaseURL         string
	AccessKeyID     string
	AccessKeySecret string
	HTTPClient      *http.Client
	Now             func() time.Time
}

type AliyunOSSDriver struct {
	bucket          string
	region          string
	endpointURL     *url.URL
	publicBase      string
	accessKeyID     string
	accessKeySecret string
	client          *http.Client
	now             func() time.Time
}

func NewAliyunOSSDriver(cfg OSSConfig) (*AliyunOSSDriver, error) {
	bucket := strings.TrimSpace(cfg.Bucket)
	region := strings.TrimSpace(cfg.Region)
	ak := strings.TrimSpace(cfg.AccessKeyID)
	sk := strings.TrimSpace(cfg.AccessKeySecret)
	if bucket == "" || region == "" || ak == "" || sk == "" {
		return nil, errors.New("aliyun oss bucket, region, accessKey and secretKey are required")
	}

	rawEndpoint := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if rawEndpoint == "" {
		rawEndpoint = fmt.Sprintf("https://%s.oss-%s.aliyuncs.com", bucket, region)
	}
	parsed, err := url.Parse(rawEndpoint)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid oss endpoint %q", rawEndpoint)
	}
	pubBase := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if pubBase == "" {
		pubBase = strings.TrimRight(parsed.String(), "/")
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &AliyunOSSDriver{
		bucket:          bucket,
		region:          region,
		endpointURL:     parsed,
		publicBase:      pubBase,
		accessKeyID:     ak,
		accessKeySecret: sk,
		client:          hc,
		now:             nowFn,
	}, nil
}

func (d *AliyunOSSDriver) Provider() Provider { return ProviderAliyunOSS }
func (d *AliyunOSSDriver) BaseURL() string    { return strings.TrimRight(d.endpointURL.String(), "/") }

func (d *AliyunOSSDriver) PublicURL(key string) (string, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return "", err
	}
	return d.publicBase + "/" + cleaned, nil
}

func (d *AliyunOSSDriver) SignReadURL(_ context.Context, key string, ttl time.Duration) (SignedReadURL, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return SignedReadURL{}, err
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	expiresAt := d.now().UTC().Add(ttl)
	u := d.presignV1URL(http.MethodGet, cleaned, "", nil, expiresAt.Unix())
	return SignedReadURL{URL: u.String(), ExpiresAt: expiresAt}, nil
}

func (d *AliyunOSSDriver) SignSinglePut(_ context.Context, req SinglePutRequest) (PresignedTransfer, error) {
	_, cleaned, err := ParseObjectKey(req.Key)
	if err != nil {
		return PresignedTransfer{}, err
	}
	if req.TTL <= 0 {
		req.TTL = 15 * time.Minute
	}
	expires := d.now().UTC().Add(req.TTL).Unix()
	u := d.presignV1URL(http.MethodPut, cleaned, req.ContentType, nil, expires)
	headers := map[string]string{"Content-Type": req.ContentType}
	return PresignedTransfer{
		Method:  http.MethodPut,
		Path:    u.RequestURI(),
		URL:     u.String(),
		Headers: headers,
	}, nil
}

type ossInitiateMultipartResult struct {
	Bucket   string `xml:"Bucket"`
	Key      string `xml:"Key"`
	UploadID string `xml:"UploadId"`
}

func (d *AliyunOSSDriver) InitiateMultipart(ctx context.Context, key, contentType, contentDisposition string) (string, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return "", err
	}
	hdr := http.Header{}
	if contentType != "" {
		hdr.Set("Content-Type", contentType)
	}
	if contentDisposition != "" {
		hdr.Set("Content-Disposition", contentDisposition)
	}
	resp, body, err := d.doSigned(ctx, http.MethodPost, cleaned, "uploads", hdr, nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("oss initiate multipart status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed ossInitiateMultipartResult
	if err := xml.Unmarshal(body, &parsed); err != nil {
		return "", err
	}
	return parsed.UploadID, nil
}

func (d *AliyunOSSDriver) SignUploadPart(_ context.Context, req UploadPartRequest) (PresignedTransfer, error) {
	_, cleaned, err := ParseObjectKey(req.Key)
	if err != nil {
		return PresignedTransfer{}, err
	}
	if req.TTL <= 0 {
		req.TTL = 15 * time.Minute
	}
	expires := d.now().UTC().Add(req.TTL).Unix()
	q := url.Values{
		"partNumber": {strconv.Itoa(req.PartNumber)},
		"uploadId":   {req.ProviderUploadID},
	}
	u := d.presignV1URL(http.MethodPut, cleaned, "", q, expires)
	return PresignedTransfer{
		Method:  http.MethodPut,
		Path:    u.RequestURI(),
		URL:     u.String(),
		Headers: map[string]string{},
	}, nil
}

type ossListPartsResult struct {
	IsTruncated          bool `xml:"IsTruncated"`
	NextPartNumberMarker int  `xml:"NextPartNumberMarker"`
	Parts                []struct {
		PartNumber int    `xml:"PartNumber"`
		ETag       string `xml:"ETag"`
		Size       int64  `xml:"Size"`
	} `xml:"Part"`
}

func (d *AliyunOSSDriver) ListParts(ctx context.Context, key, providerUploadID string) ([]UploadedPart, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return nil, err
	}
	var out []UploadedPart
	marker := ""
	for {
		sub := "uploadId=" + url.QueryEscape(providerUploadID)
		rawQuery := sub + "&max-parts=1000"
		if marker != "" {
			rawQuery += "&part-number-marker=" + url.QueryEscape(marker)
		}
		resp, body, err := d.doSignedWithQuery(ctx, http.MethodGet, cleaned, sub, rawQuery, nil, nil)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, ErrUploadNotFound
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("oss list parts status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var parsed ossListPartsResult
		if err := xml.Unmarshal(body, &parsed); err != nil {
			return nil, err
		}
		for _, p := range parsed.Parts {
			out = append(out, UploadedPart{
				PartNumber: p.PartNumber,
				Size:       p.Size,
				ETag:       strings.Trim(p.ETag, `"`),
			})
		}
		if !parsed.IsTruncated || parsed.NextPartNumberMarker <= 0 {
			break
		}
		marker = strconv.Itoa(parsed.NextPartNumberMarker)
	}
	return out, nil
}

type ossCompleteMultipartRequest struct {
	XMLName xml.Name          `xml:"CompleteMultipartUpload"`
	Parts   []ossCompletePart `xml:"Part"`
}

type ossCompletePart struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
}

type ossCompleteMultipartResult struct {
	ETag string `xml:"ETag"`
}

func (d *AliyunOSSDriver) CompleteMultipart(ctx context.Context, key, providerUploadID string, parts []CompletedPart) (ObjectMeta, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return ObjectMeta{}, err
	}
	payload := ossCompleteMultipartRequest{Parts: make([]ossCompletePart, len(parts))}
	for i, p := range parts {
		payload.Parts[i] = ossCompletePart{
			PartNumber: p.PartNumber,
			ETag:       `"` + strings.Trim(p.ETag, `"`) + `"`,
		}
	}
	xmlBytes, err := xml.Marshal(payload)
	if err != nil {
		return ObjectMeta{}, err
	}
	hdr := http.Header{}
	hdr.Set("Content-Type", "application/xml")
	sub := "uploadId=" + url.QueryEscape(providerUploadID)
	resp, body, err := d.doSigned(ctx, http.MethodPost, cleaned, sub, hdr, xmlBytes)
	if err != nil {
		return ObjectMeta{}, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return ObjectMeta{}, ErrUploadNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ObjectMeta{}, fmt.Errorf("oss complete multipart status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed ossCompleteMultipartResult
	_ = xml.Unmarshal(body, &parsed)
	meta, _, headErr := d.InspectObject(ctx, cleaned, 0)
	if headErr != nil {
		return ObjectMeta{Key: cleaned, ETag: strings.Trim(parsed.ETag, `"`)}, nil
	}
	return meta, nil
}

func (d *AliyunOSSDriver) AbortMultipart(ctx context.Context, key, providerUploadID string) error {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return err
	}
	sub := "uploadId=" + url.QueryEscape(providerUploadID)
	resp, body, err := d.doSigned(ctx, http.MethodDelete, cleaned, sub, nil, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	return fmt.Errorf("oss abort multipart status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
}

func (d *AliyunOSSDriver) InspectObject(ctx context.Context, key string, headerBytes int) (ObjectMeta, []byte, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return ObjectMeta{}, nil, err
	}
	resp, _, err := d.doSigned(ctx, http.MethodHead, cleaned, "", nil, nil)
	if err != nil {
		return ObjectMeta{}, nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return ObjectMeta{}, nil, ErrObjectNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ObjectMeta{}, nil, fmt.Errorf("oss head status %d", resp.StatusCode)
	}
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
	hdr := http.Header{}
	hdr.Set("Range", fmt.Sprintf("bytes=0-%d", end))
	getResp, body, err := d.doSigned(ctx, http.MethodGet, cleaned, "", hdr, nil)
	if err != nil {
		return ObjectMeta{}, nil, err
	}
	if getResp.StatusCode != http.StatusOK && getResp.StatusCode != http.StatusPartialContent {
		return ObjectMeta{}, nil, fmt.Errorf("oss range get status %d", getResp.StatusCode)
	}
	if len(body) > headerBytes {
		body = body[:headerBytes]
	}
	return meta, body, nil
}

func (d *AliyunOSSDriver) GetObject(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	req, err := d.newSignedRequest(ctx, http.MethodGet, cleaned, "", "", nil, nil)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, ObjectMeta{}, ErrObjectNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, ObjectMeta{}, fmt.Errorf("oss get status %d", resp.StatusCode)
	}
	return resp.Body, ObjectMeta{
		Key:         cleaned,
		ContentType: resp.Header.Get("Content-Type"),
		Size:        resp.ContentLength,
		ETag:        strings.Trim(resp.Header.Get("ETag"), `"`),
	}, nil
}

func (d *AliyunOSSDriver) PutObject(ctx context.Context, key, contentType string, body io.Reader, size int64) (ObjectMeta, error) {
	_, cleaned, err := ParseObjectKey(key)
	if err != nil {
		return ObjectMeta{}, err
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return ObjectMeta{}, err
	}
	if size >= 0 && int64(len(data)) != size {
		return ObjectMeta{}, fmt.Errorf("oss put size mismatch: got %d want %d", len(data), size)
	}
	hdr := http.Header{}
	if contentType != "" {
		hdr.Set("Content-Type", contentType)
	}
	resp, respBody, err := d.doSigned(ctx, http.MethodPut, cleaned, "", hdr, data)
	if err != nil {
		return ObjectMeta{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ObjectMeta{}, fmt.Errorf("oss put status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return ObjectMeta{
		Key:         cleaned,
		ContentType: contentType,
		Size:        int64(len(data)),
		ETag:        strings.Trim(resp.Header.Get("ETag"), `"`),
	}, nil
}

type ossDeleteRequest struct {
	XMLName xml.Name          `xml:"Delete"`
	Quiet   bool              `xml:"Quiet"`
	Objects []ossDeleteObject `xml:"Object"`
}

type ossDeleteObject struct {
	Key string `xml:"Key"`
}

func (d *AliyunOSSDriver) DeleteObjects(ctx context.Context, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	reqPayload := ossDeleteRequest{Quiet: true}
	for _, key := range keys {
		_, cleaned, err := ParseObjectKey(key)
		if err != nil {
			continue
		}
		reqPayload.Objects = append(reqPayload.Objects, ossDeleteObject{Key: cleaned})
	}
	if len(reqPayload.Objects) == 0 {
		return nil
	}
	xmlBytes, err := xml.Marshal(reqPayload)
	if err != nil {
		return err
	}
	sum := md5.Sum(xmlBytes)
	hdr := http.Header{}
	hdr.Set("Content-Type", "application/xml")
	hdr.Set("Content-MD5", base64.StdEncoding.EncodeToString(sum[:]))
	resp, body, err := d.doSigned(ctx, http.MethodPost, "", "delete", hdr, xmlBytes)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("oss delete multi status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (d *AliyunOSSDriver) presignV1URL(method, key, contentType string, extraQuery url.Values, expiresUnix int64) *url.URL {
	sub := canonicalSubresource(extraQuery)
	canonicalResource := "/" + d.bucket + "/" + strings.TrimLeft(key, "/")
	if sub != "" {
		canonicalResource += "?" + sub
	}
	stringToSign := strings.Join([]string{
		method,
		"",
		contentType,
		strconv.FormatInt(expiresUnix, 10),
		canonicalResource,
	}, "\n")
	sig := d.signHmacSHA1(stringToSign)

	u := *d.endpointURL
	u.Path = strings.TrimRight(d.endpointURL.Path, "/") + "/" + strings.TrimLeft(key, "/")
	q := url.Values{}
	for k, vals := range extraQuery {
		for _, v := range vals {
			q.Add(k, v)
		}
	}
	q.Set("OSSAccessKeyId", d.accessKeyID)
	q.Set("Expires", strconv.FormatInt(expiresUnix, 10))
	q.Set("Signature", sig)
	u.RawQuery = q.Encode()
	return &u
}

func (d *AliyunOSSDriver) doSigned(ctx context.Context, method, key, subresource string, hdr http.Header, body []byte) (*http.Response, []byte, error) {
	return d.doSignedWithQuery(ctx, method, key, subresource, subresource, hdr, body)
}

func (d *AliyunOSSDriver) doSignedWithQuery(ctx context.Context, method, key, subresource, rawQuery string, hdr http.Header, body []byte) (*http.Response, []byte, error) {
	req, err := d.newSignedRequest(ctx, method, key, subresource, rawQuery, hdr, body)
	if err != nil {
		return nil, nil, err
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	return resp, respBody, err
}

func (d *AliyunOSSDriver) newSignedRequest(ctx context.Context, method, key, subresource, rawQuery string, hdr http.Header, body []byte) (*http.Request, error) {
	u := *d.endpointURL
	if key == "" {
		u.Path = "/"
	} else {
		u.Path = strings.TrimRight(d.endpointURL.Path, "/") + "/" + strings.TrimLeft(key, "/")
	}
	u.RawQuery = rawQuery

	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
	if err != nil {
		return nil, err
	}
	for k, vals := range hdr {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	dateStr := d.now().UTC().Format(http.TimeFormat)
	req.Header.Set("Date", dateStr)
	if body != nil {
		req.ContentLength = int64(len(body))
	}

	contentMD5 := req.Header.Get("Content-MD5")
	contentType := req.Header.Get("Content-Type")
	canonicalHeaders := canonicalizeOSSHeaders(req.Header)
	canonicalResource := "/" + d.bucket + "/" + strings.TrimLeft(key, "/")
	if subresource != "" {
		canonicalResource += "?" + subresource
	}
	stringToSign := method + "\n" + contentMD5 + "\n" + contentType + "\n" + dateStr + "\n" + canonicalHeaders + canonicalResource
	req.Header.Set("Authorization", "OSS "+d.accessKeyID+":"+d.signHmacSHA1(stringToSign))
	return req, nil
}

func (d *AliyunOSSDriver) signHmacSHA1(data string) string {
	m := hmac.New(sha1.New, []byte(d.accessKeySecret))
	_, _ = m.Write([]byte(data))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

func canonicalizeOSSHeaders(h http.Header) string {
	var keys []string
	for k := range h {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-oss-") {
			keys = append(keys, lk)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, lk := range keys {
		b.WriteString(lk)
		b.WriteByte(':')
		b.WriteString(strings.Join(h.Values(lk), ","))
		b.WriteByte('\n')
	}
	return b.String()
}

func canonicalSubresource(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	allowed := map[string]bool{
		"partNumber": true,
		"uploadId":   true,
		"uploads":    true,
		"delete":     true,
	}
	var keys []string
	for k := range q {
		if allowed[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		v := q.Get(k)
		if v == "" {
			parts = append(parts, k)
		} else {
			parts = append(parts, k+"="+v)
		}
	}
	return strings.Join(parts, "&")
}
