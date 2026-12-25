package localstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestEngine(t *testing.T, nowFn func() time.Time) *Engine {
	t.Helper()
	secret := bytes.Repeat([]byte("k"), 32)
	eng, err := NewEngine(Config{
		Root:       t.TempDir(),
		PublicPath: "/v1/media/files",
		Secret:     secret,
		Now:        nowFn,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	return eng
}

func TestSinglePutHTTPAndPublicRangeRead(t *testing.T) {
	fixedNow := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	eng := newTestEngine(t, func() time.Time { return fixedNow })

	pngBytes, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pngBytes)
	expectedHex := hex.EncodeToString(sum[:])

	key := "uploads/019f0000-0000-7000-8000-000000000001.png"
	q := eng.Signer().SignSinglePut(SinglePutClaims{
		Key:         key,
		UploadID:    "019f0000-0000-7000-8000-000000000010",
		ItemID:      "019f0000-0000-7000-8000-000000000011",
		SizeBytes:   int64(len(pngBytes)),
		ContentType: "image/png",
		ExpiresAt:   fixedNow.Add(10 * time.Minute).Unix(),
	})

	putReq := httptest.NewRequest(http.MethodPut, ObjectsRoutePrefix+"/"+key+"?"+q.Encode(), bytes.NewReader(pngBytes))
	putReq.Header.Set("Content-Type", "image/png")
	putRec := httptest.NewRecorder()
	ObjectPutHandler(eng).ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", putRec.Code, putRec.Body.String())
	}
	if got := strings.Trim(putRec.Header().Get("ETag"), `"`); got != expectedHex {
		t.Fatalf("expected ETag %s, got %q", expectedHex, got)
	}

	// Tampered size must fail 403
	badQ := eng.Signer().SignSinglePut(SinglePutClaims{
		Key: key, UploadID: "u1", ItemID: "i1", SizeBytes: int64(len(pngBytes)), ContentType: "image/png", ExpiresAt: fixedNow.Add(time.Minute).Unix(),
	})
	badQ.Set("X-Media-Size", "999")
	badReq := httptest.NewRequest(http.MethodPut, ObjectsRoutePrefix+"/"+key+"?"+badQ.Encode(), bytes.NewReader(pngBytes))
	badRec := httptest.NewRecorder()
	ObjectPutHandler(eng).ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for tampered signature, got %d", badRec.Code)
	}

	// Oversize body rejected with 400
	overReq := httptest.NewRequest(http.MethodPut, ObjectsRoutePrefix+"/"+key+"?"+q.Encode(), bytes.NewReader(append(append([]byte{}, pngBytes...), 'x')))
	overReq.Header.Set("Content-Type", "image/png")
	overRec := httptest.NewRecorder()
	ObjectPutHandler(eng).ServeHTTP(overRec, overReq)
	if overRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for oversize body, got %d", overRec.Code)
	}

	// Public Range GET
	getReq := httptest.NewRequest(http.MethodGet, eng.PublicPath()+"/"+key, nil)
	getReq.Header.Set("Range", "bytes=0-7")
	getRec := httptest.NewRecorder()
	PublicReadHandler(eng).ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", getRec.Code)
	}
	if len(getRec.Body.Bytes()) != 8 || !bytes.Equal(getRec.Body.Bytes(), pngBytes[:8]) {
		t.Fatalf("unexpected range bytes")
	}

	// Inspect returns dimensions
	meta, hdr, err := eng.Inspect(context.Background(), key, 32768)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if meta.Width != 1 || meta.Height != 1 || meta.SHA256 != expectedHex || !bytes.Equal(hdr, pngBytes) {
		t.Fatalf("unexpected inspect result: %+v", meta)
	}
}

func TestMultipartPutListCompleteAndAbort(t *testing.T) {
	fixedNow := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	eng := newTestEngine(t, func() time.Time { return fixedNow })

	key := "uploads/019f0000-0000-7000-8000-000000000002.bin"
	uploadID, err := eng.InitiateMultipart(context.Background(), key, "application/octet-stream", "")
	if err != nil {
		t.Fatalf("InitiateMultipart: %v", err)
	}

	part1 := bytes.Repeat([]byte("A"), 1024)
	part2 := bytes.Repeat([]byte("B"), 500)
	full := append(append([]byte{}, part1...), part2...)
	fullSum := sha256.Sum256(full)
	expectedFullHex := hex.EncodeToString(fullSum[:])

	for idx, data := range [][]byte{part1, part2} {
		q := eng.Signer().SignPartPut(PartPutClaims{
			Key:              key,
			ProviderUploadID: uploadID,
			PartNumber:       idx + 1,
			SizeBytes:        int64(len(data)),
			ExpiresAt:        fixedNow.Add(10 * time.Minute).Unix(),
		})
		req := httptest.NewRequest(http.MethodPut, ObjectsRoutePrefix+"/"+key+"?"+q.Encode(), bytes.NewReader(data))
		rec := httptest.NewRecorder()
		ObjectPutHandler(eng).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("part %d failed: %d %s", idx+1, rec.Code, rec.Body.String())
		}
	}

	parts, err := eng.ListParts(context.Background(), key, uploadID)
	if err != nil || len(parts) != 2 {
		t.Fatalf("ListParts: %v len=%d", err, len(parts))
	}

	meta, err := eng.CompleteMultipart(context.Background(), key, uploadID, []CompletedPart{
		{PartNumber: 2, ETag: parts[1].ETag},
		{PartNumber: 1, ETag: parts[0].ETag},
	})
	if err != nil {
		t.Fatalf("CompleteMultipart: %v", err)
	}
	if meta.Size != int64(len(full)) || meta.SHA256 != expectedFullHex {
		t.Fatalf("merged mismatch: size=%d sha=%s want=%s", meta.Size, meta.SHA256, expectedFullHex)
	}

	f, _, err := eng.Open(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gotBytes, _ := io.ReadAll(f)
	if !bytes.Equal(gotBytes, full) {
		t.Fatal("merged object content mismatch")
	}

	// Abort non-existent/already completed upload is idempotent
	if err := eng.AbortMultipart(context.Background(), key, uploadID); err != nil {
		t.Fatalf("AbortMultipart after complete should be nil, got %v", err)
	}
}

func TestPrivateSignedReadAndDangerousXSSHeaders(t *testing.T) {
	fixedNow := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	eng := newTestEngine(t, func() time.Time { return fixedNow })

	// Private SVG (dangerous type)
	key := "private/019f0000-0000-7000-8000-000000000003.svg"
	svgBody := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if _, err := eng.PutStream(context.Background(), key, "image/svg+xml", "", bytes.NewReader(svgBody), int64(len(svgBody))); err != nil {
		t.Fatalf("PutStream: %v", err)
	}

	// Unsigned private read must return 403
	unauthReq := httptest.NewRequest(http.MethodGet, eng.PublicPath()+"/"+key, nil)
	unauthRec := httptest.NewRecorder()
	PublicReadHandler(eng).ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on unsigned private read, got %d", unauthRec.Code)
	}

	// Signed private read returns 200 with sandbox CSP and attachment disposition
	q := eng.Signer().SignRead(ReadClaims{
		Key:       key,
		ExpiresAt: fixedNow.Add(5 * time.Minute).Unix(),
	})
	authReq := httptest.NewRequest(http.MethodGet, eng.PublicPath()+"/"+key+"?"+q.Encode(), nil)
	authRec := httptest.NewRecorder()
	PublicReadHandler(eng).ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on signed private read, got %d", authRec.Code)
	}
	if csp := authRec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Fatalf("expected sandbox CSP on svg, got %q", csp)
	}
	if disp := authRec.Header().Get("Content-Disposition"); !strings.HasPrefix(disp, "attachment") {
		t.Fatalf("expected attachment Content-Disposition on svg, got %q", disp)
	}
	if authRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected nosniff header")
	}

	// Internal directories must never be served
	_ = os.WriteFile(filepath.Join(eng.Root(), ".tmp", "secret.txt"), []byte("secret"), 0o600)
	dotReq := httptest.NewRequest(http.MethodGet, eng.PublicPath()+"/.tmp/secret.txt", nil)
	dotRec := httptest.NewRecorder()
	PublicReadHandler(eng).ServeHTTP(dotRec, dotReq)
	if dotRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for .tmp path, got %d", dotRec.Code)
	}
}
