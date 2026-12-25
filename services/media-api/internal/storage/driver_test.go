package storage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aittacms/services/services/media-api/internal/localstore"
)

func TestLocalDriverFullContract(t *testing.T) {
	fixedNow := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	eng, err := localstore.NewEngine(localstore.Config{
		Root:       t.TempDir(),
		PublicPath: "/v1/media/files",
		Secret:     bytes.Repeat([]byte("s"), 32),
		Now:        func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, localstore.ObjectsRoutePrefix+"/") {
			localstore.ObjectPutHandler(eng)(w, r)
			return
		}
		localstore.PublicReadHandler(eng).ServeHTTP(w, r)
	}))
	defer srv.Close()

	drv, err := NewLocalDriver(eng)
	if err != nil {
		t.Fatal(err)
	}
	if drv.Provider() != ProviderLocal || drv.BaseURL() != "" {
		t.Fatalf("unexpected provider/baseURL: %s %q", drv.Provider(), drv.BaseURL())
	}

	// Single PUT
	key := BuildObjectKey(VisibilityPublic, "019f0000-0000-7000-8000-000000000010", ".txt")
	body := []byte("hello local driver")
	transfer, err := drv.SignSinglePut(context.Background(), SinglePutRequest{
		Key:         key,
		UploadID:    "u1",
		ItemID:      "i1",
		ContentType: "text/plain",
		SizeBytes:   int64(len(body)),
		TTL:         5 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(transfer.URL, localstore.ObjectsRoutePrefix+"/") {
		t.Fatalf("expected root-relative upload URL, got %q", transfer.URL)
	}
	req, _ := http.NewRequest(transfer.Method, srv.URL+transfer.URL, bytes.NewReader(body))
	for k, v := range transfer.Headers {
		req.Header.Set(k, v)
	}
	resp, err := srv.Client().Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("presigned put failed: %v status=%v", err, resp)
	}
	_ = resp.Body.Close()

	meta, hdr, err := drv.InspectObject(context.Background(), key, 64)
	if err != nil || meta.Size != int64(len(body)) || !bytes.Equal(hdr, body) {
		t.Fatalf("InspectObject failed: meta=%+v err=%v", meta, err)
	}

	// Multipart
	mpKey := BuildObjectKey(VisibilityPrivate, "019f0000-0000-7000-8000-000000000011", ".bin")
	upID, err := drv.InitiateMultipart(context.Background(), mpKey, "application/octet-stream", "")
	if err != nil {
		t.Fatal(err)
	}
	p1, p2 := bytes.Repeat([]byte("1"), 128), bytes.Repeat([]byte("2"), 64)
	for i, partData := range [][]byte{p1, p2} {
		pt, err := drv.SignUploadPart(context.Background(), UploadPartRequest{
			Key: mpKey, ProviderUploadID: upID, PartNumber: i + 1, SizeBytes: int64(len(partData)), TTL: 5 * time.Minute,
		})
		if err != nil {
			t.Fatal(err)
		}
		preq, _ := http.NewRequest(pt.Method, srv.URL+pt.URL, bytes.NewReader(partData))
		presp, err := srv.Client().Do(preq)
		if err != nil || presp.StatusCode != http.StatusOK {
			t.Fatalf("part put failed: %v", err)
		}
		_ = presp.Body.Close()
	}
	listed, err := drv.ListParts(context.Background(), mpKey, upID)
	if err != nil || len(listed) != 2 {
		t.Fatalf("ListParts: %v len=%d", err, len(listed))
	}
	mergedMeta, err := drv.CompleteMultipart(context.Background(), mpKey, upID, []CompletedPart{
		{PartNumber: 1, ETag: listed[0].ETag},
		{PartNumber: 2, ETag: listed[1].ETag},
	})
	if err != nil || mergedMeta.Size != 192 {
		t.Fatalf("CompleteMultipart: %+v err=%v", mergedMeta, err)
	}

	readSigned, err := drv.SignReadURL(context.Background(), mpKey, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(readSigned.URL, "/v1/media/files/") {
		t.Fatalf("expected root-relative read URL, got %q", readSigned.URL)
	}
	getResp, err := srv.Client().Get(srv.URL + readSigned.URL)
	if err != nil || getResp.StatusCode != http.StatusOK {
		t.Fatalf("signed private read failed: %v", err)
	}
	_ = getResp.Body.Close()

	if err := drv.DeleteObjects(context.Background(), []string{key, mpKey}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := drv.InspectObject(context.Background(), key, 0); err != ErrObjectNotFound {
		t.Fatalf("expected ErrObjectNotFound after delete, got %v", err)
	}
}

func TestTencentCOSDriverContract(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}
	partStore := map[string]map[int][]byte{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/")
		q := r.URL.Query()
		mu.Lock()
		defer mu.Unlock()

		switch {
		case r.Method == http.MethodPost && q.Has("uploads"):
			partStore["cos-upload-1"] = map[int][]byte{}
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<InitiateMultipartUploadResult><Bucket>b</Bucket><Key>` + key + `</Key><UploadId>cos-upload-1</UploadId></InitiateMultipartUploadResult>`))
		case r.Method == http.MethodPut && q.Get("uploadId") != "":
			data, _ := io.ReadAll(r.Body)
			pnum := 1
			if q.Get("partNumber") == "2" {
				pnum = 2
			}
			partStore[q.Get("uploadId")][pnum] = data
			w.Header().Set("ETag", `"etag-part"`)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && q.Get("uploadId") != "":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<ListPartsResult><IsTruncated>false</IsTruncated><Part><PartNumber>1</PartNumber><ETag>"etag-1"</ETag><Size>4</Size></Part><Part><PartNumber>2</PartNumber><ETag>"etag-2"</ETag><Size>3</Size></Part></ListPartsResult>`))
		case r.Method == http.MethodPost && q.Get("uploadId") != "":
			objects[key] = append(append([]byte{}, partStore[q.Get("uploadId")][1]...), partStore[q.Get("uploadId")][2]...)
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<CompleteMultipartUploadResult><ETag>"etag-merged"</ETag></CompleteMultipartUploadResult>`))
		case r.Method == http.MethodDelete && q.Get("uploadId") != "":
			delete(partStore, q.Get("uploadId"))
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && q.Has("delete"):
			var req struct {
				Objects []struct {
					Key string `xml:"Key"`
				} `xml:"Object"`
			}
			raw, _ := io.ReadAll(r.Body)
			_ = xml.Unmarshal(raw, &req)
			for _, o := range req.Objects {
				delete(objects, o.Key)
			}
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<DeleteResult></DeleteResult>`))
		case r.Method == http.MethodPut:
			data, _ := io.ReadAll(r.Body)
			objects[key] = data
			w.Header().Set("ETag", `"etag-single"`)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodHead:
			data, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("ETag", `"etag-single"`)
			w.Header().Set("Content-Length", "11")
			_ = data
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet:
			data, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			if r.Header.Get("Range") == "bytes=0-3" && len(data) >= 4 {
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[:4])
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		}
	}))
	defer srv.Close()

	drv, err := NewTencentCOSDriver(COSConfig{
		Bucket:     "test-1250000000",
		Region:     "ap-shanghai",
		Endpoint:   srv.URL,
		BaseURL:    "https://cdn.example.com",
		SecretID:   "AKID_TEST",
		SecretKey:  "SK_TEST",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	key := "uploads/019f0000-0000-7000-8000-000000000020.png"
	pubURL, err := drv.PublicURL(key)
	if err != nil || pubURL != "https://cdn.example.com/"+key {
		t.Fatalf("unexpected PublicURL: %q err=%v", pubURL, err)
	}

	tr, err := drv.SignSinglePut(context.Background(), SinglePutRequest{
		Key: key, ContentType: "image/png", SizeBytes: 11, TTL: 5 * time.Minute,
	})
	if err != nil || !strings.Contains(tr.URL, "q-signature=") {
		t.Fatalf("SignSinglePut failed: %+v err=%v", tr, err)
	}
	putReq, _ := http.NewRequest(tr.Method, tr.URL, bytes.NewReader([]byte("cos-payload")))
	putReq.Header.Set("Content-Type", "image/png")
	putResp, err := srv.Client().Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("presigned COS put failed: %v", err)
	}
	_ = putResp.Body.Close()

	meta, hdr, err := drv.InspectObject(context.Background(), key, 32768)
	if err != nil || meta.Size != 11 || string(hdr) != "cos-payload" {
		t.Fatalf("InspectObject failed: meta=%+v hdr=%q err=%v", meta, hdr, err)
	}

	// Multipart
	mpKey := "uploads/019f0000-0000-7000-8000-000000000021.bin"
	upID, err := drv.InitiateMultipart(context.Background(), mpKey, "application/octet-stream", "")
	if err != nil || upID != "cos-upload-1" {
		t.Fatalf("InitiateMultipart: %q %v", upID, err)
	}
	partTr, err := drv.SignUploadPart(context.Background(), UploadPartRequest{
		Key: mpKey, ProviderUploadID: upID, PartNumber: 1, SizeBytes: 4, TTL: 5 * time.Minute,
	})
	if err != nil || !strings.Contains(partTr.URL, "partNumber=1") || !strings.Contains(partTr.URL, "uploadId=cos-upload-1") {
		t.Fatalf("SignUploadPart: %+v %v", partTr, err)
	}
	parts, err := drv.ListParts(context.Background(), mpKey, upID)
	if err != nil || len(parts) != 2 {
		t.Fatalf("ListParts: %v", err)
	}
	if _, err := drv.CompleteMultipart(context.Background(), mpKey, upID, []CompletedPart{{PartNumber: 1, ETag: "etag-1"}, {PartNumber: 2, ETag: "etag-2"}}); err != nil {
		t.Fatalf("CompleteMultipart: %v", err)
	}
	if err := drv.DeleteObjects(context.Background(), []string{key, mpKey}); err != nil {
		t.Fatalf("DeleteObjects: %v", err)
	}
}

func TestAliyunOSSDriverContract(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}
	partStore := map[string]map[int][]byte{}
	bucket := "media-oss-bucket"
	secret := "oss-secret-key"

	verifyQuerySig := func(r *http.Request, key, contentType string) bool {
		q := r.URL.Query()
		sig := q.Get("Signature")
		expires := q.Get("Expires")
		if sig == "" || expires == "" {
			return false
		}
		res := "/" + bucket + "/" + key
		if q.Has("uploadId") && q.Has("partNumber") {
			res += "?partNumber=" + q.Get("partNumber") + "&uploadId=" + q.Get("uploadId")
		}
		strToSign := r.Method + "\n\n" + contentType + "\n" + expires + "\n" + res
		m := hmac.New(sha1.New, []byte(secret))
		_, _ = m.Write([]byte(strToSign))
		expected := base64.StdEncoding.EncodeToString(m.Sum(nil))
		return sig == expected
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/")
		q := r.URL.Query()
		mu.Lock()
		defer mu.Unlock()

		switch {
		case r.Method == http.MethodPost && q.Has("uploads"):
			partStore["oss-up-1"] = map[int][]byte{}
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<InitiateMultipartUploadResult><Bucket>` + bucket + `</Bucket><Key>` + key + `</Key><UploadId>oss-up-1</UploadId></InitiateMultipartUploadResult>`))
		case r.Method == http.MethodPut && q.Get("uploadId") != "":
			if !verifyQuerySig(r, key, "") {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			data, _ := io.ReadAll(r.Body)
			pnum := 1
			if q.Get("partNumber") == "2" {
				pnum = 2
			}
			partStore[q.Get("uploadId")][pnum] = data
			w.Header().Set("ETag", `"oss-etag-part"`)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && q.Get("uploadId") != "":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<ListPartsResult><IsTruncated>false</IsTruncated><Part><PartNumber>1</PartNumber><ETag>"oss-p1"</ETag><Size>5</Size></Part><Part><PartNumber>2</PartNumber><ETag>"oss-p2"</ETag><Size>6</Size></Part></ListPartsResult>`))
		case r.Method == http.MethodPost && q.Get("uploadId") != "":
			objects[key] = append(append([]byte{}, partStore[q.Get("uploadId")][1]...), partStore[q.Get("uploadId")][2]...)
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<CompleteMultipartUploadResult><ETag>"oss-merged"</ETag></CompleteMultipartUploadResult>`))
		case r.Method == http.MethodDelete && q.Get("uploadId") != "":
			delete(partStore, q.Get("uploadId"))
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && q.Has("delete"):
			var req ossDeleteRequest
			raw, _ := io.ReadAll(r.Body)
			_ = xml.Unmarshal(raw, &req)
			for _, o := range req.Objects {
				delete(objects, o.Key)
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut:
			if q.Has("Signature") && !verifyQuerySig(r, key, r.Header.Get("Content-Type")) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			data, _ := io.ReadAll(r.Body)
			objects[key] = data
			w.Header().Set("ETag", `"oss-single"`)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodHead:
			data, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("ETag", `"oss-single"`)
			w.Header().Set("Content-Length", "11")
			_ = data
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet:
			data, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if r.Header.Get("Range") == "bytes=0-10" || len(data) <= 32768 {
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		}
	}))
	defer srv.Close()

	fixedNow := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	drv, err := NewAliyunOSSDriver(OSSConfig{
		Bucket:          bucket,
		Region:          "cn-hangzhou",
		Endpoint:        srv.URL,
		BaseURL:         "https://oss-cdn.example.com",
		AccessKeyID:     "OSS_AK",
		AccessKeySecret: secret,
		HTTPClient:      srv.Client(),
		Now:             func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatal(err)
	}

	key := "uploads/019f0000-0000-7000-8000-000000000030.jpg"
	tr, err := drv.SignSinglePut(context.Background(), SinglePutRequest{
		Key: key, ContentType: "image/jpeg", SizeBytes: 11, TTL: 5 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(tr.Method, tr.URL, bytes.NewReader([]byte("oss-payload")))
	req.Header.Set("Content-Type", "image/jpeg")
	resp, err := srv.Client().Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("presigned OSS put failed: %v status=%v", err, resp)
	}
	_ = resp.Body.Close()

	meta, hdr, err := drv.InspectObject(context.Background(), key, 32768)
	if err != nil || meta.Size != 11 || string(hdr) != "oss-payload" {
		t.Fatalf("InspectObject failed: meta=%+v hdr=%q err=%v", meta, hdr, err)
	}

	// Multipart
	mpKey := "uploads/019f0000-0000-7000-8000-000000000031.bin"
	upID, err := drv.InitiateMultipart(context.Background(), mpKey, "application/octet-stream", "")
	if err != nil || upID != "oss-up-1" {
		t.Fatalf("InitiateMultipart: %q %v", upID, err)
	}
	for i, partBytes := range [][]byte{[]byte("hello"), []byte("-world")} {
		pt, err := drv.SignUploadPart(context.Background(), UploadPartRequest{
			Key: mpKey, ProviderUploadID: upID, PartNumber: i + 1, SizeBytes: int64(len(partBytes)), TTL: 5 * time.Minute,
		})
		if err != nil {
			t.Fatal(err)
		}
		preq, _ := http.NewRequest(pt.Method, pt.URL, bytes.NewReader(partBytes))
		presp, err := srv.Client().Do(preq)
		if err != nil || presp.StatusCode != http.StatusOK {
			t.Fatalf("OSS part put failed: %v status=%v", err, presp)
		}
		_ = presp.Body.Close()
	}
	parts, err := drv.ListParts(context.Background(), mpKey, upID)
	if err != nil || len(parts) != 2 {
		t.Fatalf("ListParts: %v", err)
	}
	merged, err := drv.CompleteMultipart(context.Background(), mpKey, upID, []CompletedPart{
		{PartNumber: 1, ETag: parts[0].ETag},
		{PartNumber: 2, ETag: parts[1].ETag},
	})
	if err != nil || merged.Size != 11 {
		t.Fatalf("CompleteMultipart: %+v err=%v", merged, err)
	}

	signedRead, err := drv.SignReadURL(context.Background(), key, 5*time.Minute)
	if err != nil || !strings.Contains(signedRead.URL, "Signature=") {
		t.Fatalf("SignReadURL: %+v err=%v", signedRead, err)
	}

	if err := drv.DeleteObjects(context.Background(), []string{key, mpKey}); err != nil {
		t.Fatalf("DeleteObjects: %v", err)
	}
}

func TestNewLocalDriverRejectsNil(t *testing.T) {
	if _, err := NewLocalDriver(nil); err == nil {
		t.Fatal("expected error for nil engine")
	}
	u, _ := url.Parse("https://example.com")
	_ = u
}
