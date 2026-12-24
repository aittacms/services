package formatworker

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/aittacms/services/services/media-api/internal/localstore"
	"github.com/aittacms/services/services/media-api/internal/media"
	"github.com/aittacms/services/services/media-api/internal/repository"
	"github.com/aittacms/services/services/media-api/internal/storage"
)

func TestFocalPointCoverCroppingAndWorkerLifecycle(t *testing.T) {
	// Build a 100x50 image where left half is red and right half is blue.
	img := image.NewRGBA(image.Rect(0, 0, 100, 50))
	red := color.RGBA{R: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	for y := 0; y < 50; y++ {
		for x := 0; x < 100; x++ {
			if x < 50 {
				img.Set(x, y, red)
			} else {
				img.Set(x, y, blue)
			}
		}
	}
	var srcBuf bytes.Buffer
	if err := png.Encode(&srcBuf, img); err != nil {
		t.Fatal(err)
	}

	// Focal point on right (x=0.9) should crop into the blue region
	croppedRight, w, h := resizeImageWithFocalPoint(img, 40, 40, "cover", 0.9, 0.5)
	if w != 40 || h != 40 {
		t.Fatalf("unexpected crop size %dx%d", w, h)
	}
	r, _, b, _ := croppedRight.At(20, 20).RGBA()
	if b <= r {
		t.Fatalf("expected blue pixel when focalX=0.9, got r=%d b=%d", r, b)
	}

	// Focal point on left (x=0.1) should crop into the red region
	croppedLeft, _, _ := resizeImageWithFocalPoint(img, 40, 40, "cover", 0.1, 0.5)
	r2, _, b2, _ := croppedLeft.At(20, 20).RGBA()
	if r2 <= b2 {
		t.Fatalf("expected red pixel when focalX=0.1, got r=%d b=%d", r2, b2)
	}

	// Full Worker execution against MemoryRepository + LocalDriver
	eng, err := localstore.NewEngine(localstore.Config{
		Root:       t.TempDir(),
		PublicPath: "/media",
		Secret:     bytes.Repeat([]byte("f"), 32),
	})
	if err != nil {
		t.Fatal(err)
	}
	drv, err := storage.NewLocalDriver(eng, "/media", "")
	if err != nil {
		t.Fatal(err)
	}
	sourceKey := "uploads/019f0000-0000-7000-8000-000000000101.png"
	if _, err := drv.PutObject(context.Background(), sourceKey, "image/png", bytes.NewReader(srcBuf.Bytes()), int64(srcBuf.Len())); err != nil {
		t.Fatal(err)
	}

	repo := repository.NewMemoryRepository()
	now := time.Now().UTC()
	uploadID := "019f0000-0000-7000-8000-000000000201"
	itemID := "019f0000-0000-7000-8000-000000000202"
	assetID := "019f0000-0000-7000-8000-000000000203"
	_, _, err = repo.CreateUploadOrder(context.Background(), media.UploadSessionRecord{
		ID: uploadID, Status: media.UploadStatusPending, Provider: "local", TotalCount: 1, ExpiresAt: now.Add(time.Hour),
		CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now,
	}, []media.UploadItemRecord{{
		ID: itemID, UploadID: uploadID, ItemIndex: 0, Status: media.UploadStatusPending, Provider: "local",
		Strategy: media.StrategySinglePut, Visibility: "public", StorageKey: sourceKey,
		OriginalFilename: "test.png", DeclaredMIME: "image/png", DeclaredSize: int64(srcBuf.Len()),
		ExpiresAt: now.Add(time.Hour), CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now,
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.CompleteUploadItem(context.Background(), uploadID, itemID, media.MediaAsset{
		ID: assetID, Provider: "local", Visibility: "public", StorageKey: sourceKey,
		OriginalFilename: "test.png", DisplayName: "test.png", MediaType: "image", MIMEType: "image/png", Ext: ".png",
		ByteSize: int64(srcBuf.Len()), FocalPoint: media.FocalPoint{X: 0.9, Y: 0.5}, Status: "READY", Version: 1,
		CreatedAt: now, UpdatedAt: now,
	}, []media.FormatJobSpec{{ID: "019f0000-0000-7000-8000-000000000204", Name: "thumbnail", Status: media.FormatStatusProcessing, PolicyVersion: 1}}, "u", now)
	if err != nil {
		t.Fatal(err)
	}

	worker := &Worker{
		Repo:  repo,
		Owner: "test-worker",
		Renderer: ImageRenderer{
			Driver: drv,
			Policies: map[string]media.FormatPolicy{
				"thumbnail": {Name: "thumbnail", Width: 40, Height: 40, Fit: "cover", Quality: 85, Output: "png"},
			},
		},
	}
	worked, err := worker.RunOnce(context.Background())
	if err != nil || !worked {
		t.Fatalf("worker.RunOnce: worked=%v err=%v", worked, err)
	}
	updated, err := repo.GetAsset(context.Background(), assetID, false)
	if err != nil {
		t.Fatal(err)
	}
	thumb := updated.Formats["thumbnail"]
	if thumb.Status != media.FormatStatusReady || thumb.Width != 40 || thumb.Height != 40 {
		t.Fatalf("unexpected thumbnail format: %+v", thumb)
	}
	if updated.Width != 100 || updated.Height != 50 {
		t.Fatalf("expected source dimensions backfilled, got %dx%d", updated.Width, updated.Height)
	}
}
