package media_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aittacms/services/services/media-api/internal/config"
	"github.com/aittacms/services/services/media-api/internal/localstore"
	"github.com/aittacms/services/services/media-api/internal/media"
	"github.com/aittacms/services/services/media-api/internal/repository"
	"github.com/aittacms/services/services/media-api/internal/storage"
)

func newTestService(t *testing.T, mutateCfg func(*config.Config)) (*media.Service, *httptest.Server, *time.Time) {
	t.Helper()
	now := time.Date(2026, 11, 30, 14, 0, 0, 0, time.UTC)
	eng, err := localstore.NewEngine(localstore.Config{
		Root:       t.TempDir(),
		PublicPath: "/v1/media/files",
		Secret:     bytes.Repeat([]byte("m"), 32),
		Now:        func() time.Time { return now },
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
	t.Cleanup(srv.Close)

	drv, err := storage.NewLocalDriver(eng)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Upload: config.UploadConfig{
			MaxFileSizeBytes:        10 << 20,
			CredentialTTLSeconds:    900,
			MultipartThresholdBytes: 1 << 20,
			MultipartPartSizeBytes:  128 << 10,
			MinPartSizeBytes:        64 << 10,
		},
		Formats: config.FormatConfig{
			Version: 1,
			Definitions: []config.FormatDefinition{
				{Name: "thumbnail", Width: 64, Height: 64, Fit: "cover", Quality: 85, Output: "png"},
			},
		},
		CustomFields: config.CustomFieldsConfig{
			Strict: false,
			Definitions: []config.CustomFieldDefinition{
				{Name: "license", Label: "License", Type: "enum", Values: []string{"cc0", "commercial"}},
			},
		},
	}
	cfg.Normalize()
	if mutateCfg != nil {
		mutateCfg(&cfg)
	}
	svc, err := media.NewService(repository.NewMemoryRepository(), drv, cfg)
	if err != nil {
		t.Fatal(err)
	}
	svc.WithClock(func() time.Time { return now })
	return svc, srv, &now
}

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestOrderPartialSuccessAbortPreservesCompletedAndDeduplicatesBySHA(t *testing.T) {
	svc, srv, _ := newTestService(t, nil)
	ctx := context.Background()
	p := media.Principal{Owner: "user-1", Actor: "agent"}
	png := tinyPNG(t)
	sum := sha256.Sum256(png)
	shaHex := hex.EncodeToString(sum[:])

	order, err := svc.CreateUploads(ctx, p, "idem-order-1", media.CreateUploadsRequest{
		CustomFields: map[string]any{"license": "cc0"},
		Tags:         []string{"hero", "summer"},
		Items: []media.CreateUploadItemInput{
			{ClientID: "first", FileName: "one.png", MimeType: "image/png", SizeBytes: int64(len(png)), ChecksumSHA256: shaHex},
			{ClientID: "second", FileName: "two.png", MimeType: "image/png", SizeBytes: int64(len(png))},
		},
	})
	if err != nil {
		t.Fatalf("CreateUploads: %v", err)
	}
	if order.Status != media.UploadStatusPending || order.Summary.Total != 2 || order.BaseURL != "" {
		t.Fatalf("unexpected created order: %+v", order)
	}

	// Upload ONLY the first item
	req, _ := http.NewRequest(order.Items[0].Upload.Method, srv.URL+order.Items[0].Upload.URL, bytes.NewReader(png))
	req.Header.Set("Content-Type", "image/png")
	resp, err := srv.Client().Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("put item 0 failed: %v", err)
	}
	_ = resp.Body.Close()

	// Complete whole order -> PARTIAL (1 COMPLETED, 1 PENDING with UPLOAD_OBJECT_NOT_READY)
	partial, err := svc.CompleteUploads(ctx, p, order.UploadID, media.CompleteUploadsRequest{})
	if err != nil {
		t.Fatalf("CompleteUploads: %v", err)
	}
	if partial.Status != media.UploadStatusPartial || partial.Summary.Completed != 1 || partial.Summary.Pending != 1 {
		t.Fatalf("expected PARTIAL(1,1), got %+v", partial.Summary)
	}
	if partial.Items[0].Asset == nil || partial.Items[0].Asset.ChecksumSHA256 != shaHex {
		t.Fatalf("expected completed asset with sha256, got %+v", partial.Items[0].Asset)
	}
	if partial.Items[1].Error == nil || partial.Items[1].Error.Code != "UPLOAD_OBJECT_NOT_READY" {
		t.Fatalf("expected UPLOAD_OBJECT_NOT_READY on item 1, got %+v", partial.Items[1].Error)
	}

	// Cross-order itemId must be rejected
	if _, err := svc.CompleteUploads(ctx, p, order.UploadID, media.CompleteUploadsRequest{
		Items: []media.CompleteUploadItemInput{{ItemID: "019f0000-0000-7000-8000-000000009999"}},
	}); !errors.Is(err, media.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for foreign itemId, got %v", err)
	}

	// Abort partial order -> keeps item 0 COMPLETED, aborts item 1
	aborted, err := svc.AbortUpload(ctx, p, order.UploadID)
	if err != nil {
		t.Fatalf("AbortUpload: %v", err)
	}
	if aborted.Status != media.UploadStatusPartial || aborted.Items[0].Status != media.UploadStatusCompleted || aborted.Items[1].Status != media.UploadStatusAborted {
		t.Fatalf("unexpected aborted partial order: %+v", aborted)
	}

	// Deduplication query by checksumSha256 finds the surviving asset
	found, err := svc.ListAssets(ctx, p, media.ListAssetsRequest{ChecksumSHA256: shaHex})
	if err != nil || len(found.Items) != 1 || found.Items[0].ID != partial.Items[0].AssetID {
		t.Fatalf("sha256 lookup failed: %+v err=%v", found, err)
	}
}

func TestMultipartOrderPartResignAndAutoListPartsComplete(t *testing.T) {
	svc, srv, _ := newTestService(t, func(cfg *config.Config) {
		cfg.Upload.MultipartThresholdBytes = 100 << 10 // 100KB
		cfg.Upload.MultipartPartSizeBytes = 64 << 10   // 64KB
		cfg.Upload.MinPartSizeBytes = 64 << 10
		cfg.Upload.AllowedMIMETypes = append(cfg.Upload.AllowedMIMETypes, "application/octet-stream")
	})
	ctx := context.Background()
	p := media.Principal{Owner: "user-1", Actor: "agent"}

	payload := bytes.Repeat([]byte("M"), 150<<10) // 150KB -> 3 parts (64KB, 64KB, 22KB)
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])

	order, err := svc.CreateUploads(ctx, p, "", media.CreateUploadsRequest{
		Items: []media.CreateUploadItemInput{
			{ClientID: "big", FileName: "big.bin", MimeType: "application/octet-stream", SizeBytes: int64(len(payload)), ChecksumSHA256: shaHex},
		},
	})
	if err != nil {
		t.Fatalf("CreateUploads multipart: %v", err)
	}
	item := order.Items[0]
	if item.Strategy != media.StrategyMultipart || item.Upload.PartCount != 3 {
		t.Fatalf("expected 3-part multipart, got %+v", item.Upload)
	}

	// Re-sign part 2 explicitly with itemId
	resigned, err := svc.SignUploadParts(ctx, p, order.UploadID, media.SignUploadPartsRequest{
		ItemID:      item.ItemID,
		PartNumbers: []int{2},
	})
	if err != nil || len(resigned.Parts) != 1 || resigned.Parts[0].PartNumber != 2 {
		t.Fatalf("SignUploadParts: %+v err=%v", resigned, err)
	}

	// Upload parts (using resigned URL for part 2)
	for _, pt := range item.Upload.Parts {
		uploadURL := srv.URL + pt.URL
		if pt.PartNumber == 2 {
			uploadURL = srv.URL + resigned.Parts[0].URL
		}
		chunk := payload[pt.OffsetBytes : pt.OffsetBytes+pt.SizeBytes]
		req, _ := http.NewRequest(pt.Method, uploadURL, bytes.NewReader(chunk))
		resp, err := srv.Client().Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("part %d upload failed: %v", pt.PartNumber, err)
		}
		_ = resp.Body.Close()
	}

	// Complete without supplying parts -> server auto-ListParts & merges!
	completed, err := svc.CompleteUploads(ctx, p, order.UploadID, media.CompleteUploadsRequest{})
	if err != nil {
		t.Fatalf("CompleteUploads multipart: %v", err)
	}
	if completed.Status != media.UploadStatusCompleted || completed.Items[0].Asset == nil || completed.Items[0].Asset.ChecksumSHA256 != shaHex {
		t.Fatalf("unexpected multipart complete: %+v", completed)
	}
}

func TestSecurityAllowBlockAndDisguisedHTMLRejection(t *testing.T) {
	svc, srv, _ := newTestService(t, nil)
	ctx := context.Background()
	p := media.Principal{Owner: "user-1"}

	// Blocked SVG rejected at CreateUploads
	if _, err := svc.CreateUploads(ctx, p, "", media.CreateUploadsRequest{
		Items: []media.CreateUploadItemInput{{FileName: "xss.svg", MimeType: "image/svg+xml", SizeBytes: 100}},
	}); !errors.Is(err, media.ErrInvalidFile) {
		t.Fatalf("expected ErrInvalidFile for blocked svg, got %v", err)
	}

	// Disguised HTML uploaded as .jpg -> rejected at CompleteUploads and deleted from storage
	htmlPayload := []byte("<html><body><script>alert(1)</script></body></html>")
	order, err := svc.CreateUploads(ctx, p, "", media.CreateUploadsRequest{
		Items: []media.CreateUploadItemInput{{FileName: "evil.jpg", MimeType: "image/jpeg", SizeBytes: int64(len(htmlPayload))}},
	})
	if err != nil {
		t.Fatalf("CreateUploads: %v", err)
	}
	req, _ := http.NewRequest(order.Items[0].Upload.Method, srv.URL+order.Items[0].Upload.URL, bytes.NewReader(htmlPayload))
	req.Header.Set("Content-Type", "image/jpeg")
	resp, err := srv.Client().Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("put disguised html failed: %v", err)
	}
	_ = resp.Body.Close()

	completed, err := svc.CompleteUploads(ctx, p, order.UploadID, media.CompleteUploadsRequest{})
	if err != nil {
		t.Fatalf("CompleteUploads: %v", err)
	}
	if completed.Status != media.UploadStatusFailed || completed.Items[0].Status != media.UploadStatusFailed || completed.Items[0].Error.Code != "UPLOAD_CONTENT_MISMATCH" {
		t.Fatalf("expected UPLOAD_CONTENT_MISMATCH failure, got %+v", completed)
	}
	if _, _, err := svc.Driver().InspectObject(ctx, order.Items[0].ObjectKey, 0); !errors.Is(err, storage.ErrObjectNotFound) {
		t.Fatalf("expected malicious object deleted from storage, got %v", err)
	}
}

func TestExpiryGCOnlyCleansPendingAndPurgeWorkerDeletesStorage(t *testing.T) {
	svc, srv, nowPtr := newTestService(t, nil)
	ctx := context.Background()
	p := media.Principal{Owner: "user-1"}
	png := tinyPNG(t)

	order, err := svc.CreateUploads(ctx, p, "", media.CreateUploadsRequest{
		Items: []media.CreateUploadItemInput{
			{ClientID: "done", FileName: "done.png", MimeType: "image/png", SizeBytes: int64(len(png))},
			{ClientID: "orphan", FileName: "orphan.png", MimeType: "image/png", SizeBytes: int64(len(png))},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Upload both objects, complete ONLY the first
	for _, it := range order.Items {
		req, _ := http.NewRequest(it.Upload.Method, srv.URL+it.Upload.URL, bytes.NewReader(png))
		req.Header.Set("Content-Type", "image/png")
		resp, _ := srv.Client().Do(req)
		_ = resp.Body.Close()
	}
	partial, err := svc.CompleteUploads(ctx, p, order.UploadID, media.CompleteUploadsRequest{
		Items: []media.CompleteUploadItemInput{{ItemID: order.Items[0].ItemID}},
	})
	if err != nil || partial.Status != media.UploadStatusPartial {
		t.Fatalf("expected PARTIAL, got %+v err=%v", partial, err)
	}

	// Advance time past TTL -> GC should delete ONLY item 1 object, mark item 1 EXPIRED, keep session PARTIAL & item 0 asset intact
	*nowPtr = nowPtr.Add(20 * time.Minute)
	worked, err := svc.RunUploadGCOnce(ctx)
	if err != nil || !worked {
		t.Fatalf("RunUploadGCOnce: worked=%v err=%v", worked, err)
	}
	afterGC, err := svc.GetUpload(ctx, p, order.UploadID)
	if err != nil || afterGC.Status != media.UploadStatusPartial || afterGC.Items[0].Status != media.UploadStatusCompleted || afterGC.Items[1].Status != media.UploadStatusExpired {
		t.Fatalf("unexpected order after GC: %+v err=%v", afterGC, err)
	}
	if _, _, err := svc.Driver().InspectObject(ctx, order.Items[0].ObjectKey, 0); err != nil {
		t.Fatalf("completed asset object must NOT be deleted by GC: %v", err)
	}
	if _, _, err := svc.Driver().InspectObject(ctx, order.Items[1].ObjectKey, 0); !errors.Is(err, storage.ErrObjectNotFound) {
		t.Fatalf("expired orphan object should be deleted by GC: %v", err)
	}

	// Soft-delete & permanent purge asset 0
	if err := svc.DeleteAsset(ctx, p, partial.Items[0].AssetID, nil); err != nil {
		t.Fatal(err)
	}
	op, err := svc.PurgeTrashAsset(ctx, p, partial.Items[0].AssetID, "purge-1")
	if err != nil {
		t.Fatal(err)
	}
	purged, err := svc.RunPurgeOnce(ctx, "worker-1")
	if err != nil || !purged {
		t.Fatalf("RunPurgeOnce: %v %v", purged, err)
	}
	opDone, err := svc.GetOperation(ctx, p, op.ID)
	if err != nil || opDone.Status != media.OpStatusSucceeded {
		t.Fatalf("expected SUCCEEDED op, got %+v err=%v", opDone, err)
	}
	if _, _, err := svc.Driver().InspectObject(ctx, order.Items[0].ObjectKey, 0); !errors.Is(err, storage.ErrObjectNotFound) {
		t.Fatalf("purged asset object still exists: %v", err)
	}
}
