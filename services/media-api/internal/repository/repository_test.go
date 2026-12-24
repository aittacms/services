package repository_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/aittacms/services/services/media-api/internal/media"
	"github.com/aittacms/services/services/media-api/internal/repository"
)

func runRepositoryContractSuite(t *testing.T, repo media.Repository) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	// 1. Folder CRUD + cycle + non-empty delete protection
	f1, err := repo.CreateFolder(ctx, media.MediaFolder{
		ID: uuid.Must(uuid.NewV7()).String(), Name: "Images", Path: "/Images", Version: 1, CreatedAt: now, UpdatedAt: now,
	}, "tester")
	if err != nil {
		t.Fatalf("CreateFolder f1: %v", err)
	}
	f2, err := repo.CreateFolder(ctx, media.MediaFolder{
		ID: uuid.Must(uuid.NewV7()).String(), ParentID: f1.ID, Name: "Hero", Path: "/Images/Hero", Version: 1, CreatedAt: now, UpdatedAt: now,
	}, "tester")
	if err != nil {
		t.Fatalf("CreateFolder f2: %v", err)
	}
	if _, err := repo.CreateFolder(ctx, media.MediaFolder{
		ID: uuid.Must(uuid.NewV7()).String(), ParentID: f1.ID, Name: "hero", Path: "/Images/hero", Version: 1, CreatedAt: now, UpdatedAt: now,
	}, "tester"); err != media.ErrFolderNameConflict {
		t.Fatalf("expected ErrFolderNameConflict, got %v", err)
	}
	if _, err := repo.UpdateFolder(ctx, f1.ID, media.UpdateFolderRequest{ParentID: &f2.ID}, "tester", now); err != media.ErrFolderCycle {
		t.Fatalf("expected ErrFolderCycle, got %v", err)
	}
	if err := repo.SoftDeleteFolder(ctx, f1.ID, nil, "tester", now); err != media.ErrFolderNotEmpty {
		t.Fatalf("expected ErrFolderNotEmpty, got %v", err)
	}

	// 2. Upload Order (2 items) -> 1 completed (PARTIAL) -> Abort pending keeps completed asset
	uploadID := uuid.Must(uuid.NewV7()).String()
	item1 := uuid.Must(uuid.NewV7()).String()
	item2 := uuid.Must(uuid.NewV7()).String()
	sess := media.UploadSessionRecord{
		ID: uploadID, Status: media.UploadStatusPending, Provider: "local", TotalCount: 2, ExpiresAt: now.Add(time.Hour),
		CreatedBy: "tester", UpdatedBy: "tester", CreatedAt: now, UpdatedAt: now,
	}
	items := []media.UploadItemRecord{
		{
			ID: item1, UploadID: uploadID, ItemIndex: 0, ClientID: "a", Status: media.UploadStatusPending, Provider: "local",
			Strategy: media.StrategySinglePut, Visibility: "public", StorageKey: "uploads/" + uuid.Must(uuid.NewV7()).String() + ".png",
			OriginalFilename: "a.png", DeclaredMIME: "image/png", DeclaredSize: 10, FolderID: f2.ID,
			FocalX: 0.5, FocalY: 0.5, Tags: []string{"kv"}, CustomFields: map[string]any{"license": "cc0"},
			ExpiresAt: now.Add(time.Hour), CreatedBy: "tester", UpdatedBy: "tester", CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: item2, UploadID: uploadID, ItemIndex: 1, ClientID: "b", Status: media.UploadStatusPending, Provider: "local",
			Strategy: media.StrategySinglePut, Visibility: "public", StorageKey: "uploads/" + uuid.Must(uuid.NewV7()).String() + ".png",
			OriginalFilename: "b.png", DeclaredMIME: "image/png", DeclaredSize: 20, FolderID: f2.ID,
			FocalX: 0.5, FocalY: 0.5, Tags: []string{}, CustomFields: map[string]any{},
			ExpiresAt: now.Add(time.Hour), CreatedBy: "tester", UpdatedBy: "tester", CreatedAt: now, UpdatedAt: now,
		},
	}
	created, replayed, err := repo.CreateUploadOrder(ctx, sess, items)
	if err != nil || replayed || len(created.Items) != 2 {
		t.Fatalf("CreateUploadOrder: %v replayed=%v len=%d", err, replayed, len(created.Items))
	}

	assetID := uuid.Must(uuid.NewV7()).String()
	sha := strings.Repeat("a", 64)
	_, err = repo.CompleteUploadItem(ctx, uploadID, item1, media.MediaAsset{
		ID: assetID, FolderID: f2.ID, Provider: "local", Visibility: "public", StorageKey: items[0].StorageKey,
		OriginalFilename: "a.png", DisplayName: "Hero A", MediaType: "image", MIMEType: "image/png", Ext: ".png",
		ByteSize: 10, ChecksumSHA256: sha, Width: 1, Height: 1, FocalPoint: media.FocalPoint{X: 0.5, Y: 0.5},
		Tags: []string{"kv"}, CustomFields: map[string]any{"license": "cc0"}, Status: "READY", Version: 1,
		CreatedAt: now, UpdatedAt: now,
	}, []media.FormatJobSpec{{ID: uuid.Must(uuid.NewV7()).String(), Name: "thumbnail", Status: media.FormatStatusProcessing, PolicyVersion: 1}}, "tester", now)
	if err != nil {
		t.Fatalf("CompleteUploadItem: %v", err)
	}

	gotOrder, err := repo.GetUploadOrder(ctx, uploadID)
	if err != nil || gotOrder.Status != media.UploadStatusPartial || gotOrder.CompletedCount != 1 {
		t.Fatalf("expected PARTIAL with 1 completed, got status=%s completed=%d err=%v", gotOrder.Status, gotOrder.CompletedCount, err)
	}

	abortedOrder, err := repo.AbortPendingUploadItems(ctx, uploadID, "tester", now)
	if err != nil || abortedOrder.Status != media.UploadStatusPartial || abortedOrder.Items[0].Status != media.UploadStatusCompleted || abortedOrder.Items[1].Status != media.UploadStatusAborted {
		t.Fatalf("expected PARTIAL order preserving completed item 0 and aborting item 1, got %+v err=%v", abortedOrder, err)
	}

	// 3. Filter assets by sha256 and customFilter
	listResp, err := repo.ListAssets(ctx, media.ListAssetsRequest{
		ChecksumSHA256: sha,
		CustomFilter:   map[string]any{"license": "cc0"},
		Limit:          10,
	}, false)
	if err != nil || len(listResp.Items) != 1 || listResp.Items[0].ID != assetID {
		t.Fatalf("ListAssets filter failed: %+v err=%v", listResp, err)
	}

	// 4. Claim & complete FormatJob
	job, err := repo.ClaimFormatJob(ctx, "worker-1", now, now.Add(time.Minute))
	if err != nil || job.AssetID != assetID {
		t.Fatalf("ClaimFormatJob: %v job=%+v", err, job)
	}
	if err := repo.CompleteFormatJob(ctx, job, media.FormatCompletion{
		StorageKey: "uploads/" + uuid.Must(uuid.NewV7()).String() + "_thumbnail.png",
		MIMEType:   "image/png",
		Ext:        ".png",
		ByteSize:   42,
		Width:      64,
		Height:     64,
	}, now); err != nil {
		t.Fatalf("CompleteFormatJob: %v", err)
	}
	afterFmt, err := repo.GetAsset(ctx, assetID, false)
	if err != nil || afterFmt.Formats["thumbnail"].Status != media.FormatStatusReady {
		t.Fatalf("expected thumbnail READY, got %+v err=%v", afterFmt.Formats, err)
	}

	// 5. Soft delete asset -> f2 still has no active assets -> soft delete f2 & f1
	if err := repo.SoftDeleteAsset(ctx, assetID, nil, "tester", now); err != nil {
		t.Fatalf("SoftDeleteAsset: %v", err)
	}
	if err := repo.SoftDeleteFolder(ctx, f2.ID, nil, "tester", now); err != nil {
		t.Fatalf("SoftDeleteFolder f2: %v", err)
	}
	if err := repo.SoftDeleteFolder(ctx, f1.ID, nil, "tester", now); err != nil {
		t.Fatalf("SoftDeleteFolder f1: %v", err)
	}
}

func TestMemoryRepositoryContract(t *testing.T) {
	runRepositoryContractSuite(t, repository.NewMemoryRepository())
}

func TestPostgresRepositoryIntegration(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("MEDIA_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("MEDIA_TEST_POSTGRES_DSN not set")
	}
	repo, err := repository.NewPostgresRepository(context.Background(), dsn)
	if err != nil {
		t.Fatalf("NewPostgresRepository: %v", err)
	}
	defer repo.Close()

	// Clean tables before test
	_, err = repo.Pool().Exec(context.Background(), `TRUNCATE media_operations, media_upload_items, media_upload_sessions, media_asset_formats, media_assets, media_folders CASCADE`)
	if err != nil {
		t.Fatalf("truncate: %v", err)
	}
	runRepositoryContractSuite(t, repo)
}
