package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	_ "golang.org/x/image/webp"

	"github.com/aittacms/services/services/media-api/internal/localstore"
	"github.com/aittacms/services/services/media-api/internal/storage"
)

var sha256HexPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (s *Service) CreateUploads(ctx context.Context, principal Principal, idempotencyKey string, req CreateUploadsRequest) (UploadOrder, error) {
	if len(req.Items) == 0 || len(req.Items) > 100 {
		return UploadOrder{}, fmt.Errorf("%w: items must contain 1..100 entries", ErrInvalidArgument)
	}
	defaultVis, err := parseVisibility(req.Visibility)
	if err != nil {
		return UploadOrder{}, err
	}
	if strings.TrimSpace(req.FolderID) != "" {
		if _, err := uuid.Parse(req.FolderID); err != nil {
			return UploadOrder{}, fmt.Errorf("%w: invalid folderId", ErrInvalidArgument)
		}
		if _, err := s.repo.GetFolder(ctx, req.FolderID, false); err != nil {
			return UploadOrder{}, ErrFolderNotFound
		}
	}
	defaultTags, err := NormalizeTags(req.Tags)
	if err != nil {
		return UploadOrder{}, err
	}
	defaultCustom, err := ValidateCustomFields(s.cfg.CustomFields, req.CustomFields, false)
	if err != nil {
		return UploadOrder{}, err
	}

	reqDigest, err := digestPayload(struct {
		Owner string               `json:"owner"`
		Req   CreateUploadsRequest `json:"req"`
	}{Owner: principal.Owner, Req: req})
	if err != nil {
		return UploadOrder{}, err
	}
	var idemHash string
	if strings.TrimSpace(idempotencyKey) != "" {
		idemHash = hashKey(idempotencyKey)
	}

	now := s.now()
	ttl := s.cfg.Upload.CredentialTTL()
	expiresAt := now.Add(ttl)
	uploadID := s.newID()
	actor := principal.EffectiveActor()
	provider := s.driver.Provider()
	minPartSize := s.cfg.Upload.EffectiveMinPartSize(provider)

	sessionRec := UploadSessionRecord{
		ID:                 uploadID,
		Owner:              principal.Owner,
		Status:             UploadStatusPending,
		Provider:           string(provider),
		TotalCount:         len(req.Items),
		IdempotencyKeyHash: idemHash,
		RequestDigest:      reqDigest,
		ContextJSON: map[string]any{
			"workspaceId":  principal.WorkspaceID,
			"tenantId":     principal.TenantID,
			"businessType": principal.BusinessType,
			"businessId":   principal.BusinessID,
		},
		ExpiresAt: expiresAt,
		CreatedBy: actor,
		UpdatedBy: actor,
		CreatedAt: now,
		UpdatedAt: now,
	}

	itemRecords := make([]UploadItemRecord, 0, len(req.Items))
	transfers := make(map[string]*UploadTransfer, len(req.Items))
	var initiatedMultiparts []struct{ key, id string }
	cleanupMultiparts := func() {
		for _, m := range initiatedMultiparts {
			_ = s.driver.AbortMultipart(ctx, m.key, m.id)
		}
	}

	seenClientIDs := make(map[string]bool, len(req.Items))
	for idx, item := range req.Items {
		if strings.TrimSpace(item.FileName) == "" {
			cleanupMultiparts()
			return UploadOrder{}, fmt.Errorf("%w: items[%d].fileName is required", ErrInvalidFile, idx)
		}
		if item.SizeBytes <= 0 || item.SizeBytes > s.cfg.Upload.MaxFileSizeBytes {
			cleanupMultiparts()
			return UploadOrder{}, fmt.Errorf("%w: items[%d].sizeBytes out of range (1..%d)", ErrInvalidFile, idx, s.cfg.Upload.MaxFileSizeBytes)
		}
		if err := s.cfg.Upload.ValidateDeclaredFile(item.FileName, item.MimeType); err != nil {
			cleanupMultiparts()
			return UploadOrder{}, fmt.Errorf("%w: %v", ErrInvalidFile, err)
		}
		sha := strings.ToLower(strings.TrimSpace(item.ChecksumSHA256))
		if sha != "" && !sha256HexPattern.MatchString(sha) {
			cleanupMultiparts()
			return UploadOrder{}, fmt.Errorf("%w: invalid checksumSha256", ErrValidationFailed)
		}
		clientID := strings.TrimSpace(item.ClientID)
		if clientID != "" {
			if seenClientIDs[clientID] {
				cleanupMultiparts()
				return UploadOrder{}, fmt.Errorf("%w: duplicate clientId %q", ErrInvalidArgument, clientID)
			}
			seenClientIDs[clientID] = true
		}

		vis := defaultVis
		if strings.TrimSpace(item.Visibility) != "" {
			vis, err = parseVisibility(item.Visibility)
			if err != nil {
				cleanupMultiparts()
				return UploadOrder{}, err
			}
		}

		folderID := strings.TrimSpace(req.FolderID)
		if strings.TrimSpace(item.FolderID) != "" {
			if _, err := uuid.Parse(item.FolderID); err != nil {
				cleanupMultiparts()
				return UploadOrder{}, fmt.Errorf("%w: invalid item folderId", ErrInvalidArgument)
			}
			if _, err := s.repo.GetFolder(ctx, item.FolderID, false); err != nil {
				cleanupMultiparts()
				return UploadOrder{}, ErrFolderNotFound
			}
			folderID = strings.TrimSpace(item.FolderID)
		}

		fp, err := resolveFocalPoint(item.FocalPoint)
		if err != nil {
			cleanupMultiparts()
			return UploadOrder{}, err
		}

		mergedTags := append([]string(nil), defaultTags...)
		if len(item.Tags) > 0 {
			mergedTags, err = NormalizeTags(item.Tags)
			if err != nil {
				cleanupMultiparts()
				return UploadOrder{}, err
			}
		}
		mergedCustom := mergeAnyMaps(defaultCustom, item.CustomFields)
		mergedCustom, err = ValidateCustomFields(s.cfg.CustomFields, mergedCustom, false)
		if err != nil {
			cleanupMultiparts()
			return UploadOrder{}, err
		}

		displayName := strings.TrimSpace(item.DisplayName)
		if displayName == "" {
			displayName = safeDisplayName(item.FileName)
		}

		itemID := s.newID()
		objectUUID := s.newID()
		ext := safeExtension(item.FileName, item.MimeType)
		storageKey := storage.BuildObjectKey(vis, objectUUID, ext)
		disposition := ""
		if localstore.IsDangerousInlineType(item.MimeType, item.FileName) {
			disposition = fmt.Sprintf("attachment; filename=%q", safeDisplayName(item.FileName))
		}

		useMultipart := item.Multipart || item.SizeBytes > s.cfg.Upload.MultipartThresholdBytes
		// A tiny file <= minPartSize cannot be split into multiple parts on cloud;
		// if multipart requested on a file smaller than minPartSize, keep 1 part.
		strategy := StrategySinglePut
		var providerUploadID string
		var partSize int64
		var partCount int
		var transfer *UploadTransfer

		if useMultipart {
			strategy = StrategyMultipart
			partSize, partCount = computePartPlan(item.SizeBytes, s.cfg.Upload.MultipartPartSizeBytes, minPartSize)
			providerUploadID, err = s.driver.InitiateMultipart(ctx, storageKey, item.MimeType, disposition)
			if err != nil {
				cleanupMultiparts()
				return UploadOrder{}, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
			}
			initiatedMultiparts = append(initiatedMultiparts, struct{ key, id string }{storageKey, providerUploadID})
			parts := make([]UploadPartTransfer, 0, partCount)
			for pn := 1; pn <= partCount; pn++ {
				offset, pLen := partByteRange(item.SizeBytes, partSize, partCount, pn)
				signed, signErr := s.driver.SignUploadPart(ctx, storage.UploadPartRequest{
					Key:              storageKey,
					ProviderUploadID: providerUploadID,
					PartNumber:       pn,
					SizeBytes:        pLen,
					TTL:              ttl,
				})
				if signErr != nil {
					cleanupMultiparts()
					return UploadOrder{}, signErr
				}
				parts = append(parts, UploadPartTransfer{
					PartNumber:  pn,
					OffsetBytes: offset,
					SizeBytes:   pLen,
					Method:      signed.Method,
					Path:        signed.Path,
					URL:         s.resolveTransferURL(ctx, signed.URL, signed.Path),
					Headers:     signed.Headers,
				})
			}
			transfer = &UploadTransfer{
				PartSizeBytes: partSize,
				PartCount:     partCount,
				Parts:         parts,
			}
		} else {
			signed, signErr := s.driver.SignSinglePut(ctx, storage.SinglePutRequest{
				Key:                storageKey,
				UploadID:           uploadID,
				ItemID:             itemID,
				ContentType:        item.MimeType,
				ContentDisposition: disposition,
				SizeBytes:          item.SizeBytes,
				TTL:                ttl,
			})
			if signErr != nil {
				cleanupMultiparts()
				return UploadOrder{}, signErr
			}
			transfer = &UploadTransfer{
				Method:  signed.Method,
				Path:    signed.Path,
				URL:     s.resolveTransferURL(ctx, signed.URL, signed.Path),
				Headers: signed.Headers,
			}
		}

		transfers[itemID] = transfer
		itemRecords = append(itemRecords, UploadItemRecord{
			ID:               itemID,
			Owner:            principal.Owner,
			UploadID:         uploadID,
			ItemIndex:        idx,
			ClientID:         clientID,
			Status:           UploadStatusPending,
			Provider:         string(provider),
			Strategy:         strategy,
			Visibility:       string(vis),
			StorageKey:       storageKey,
			ProviderUploadID: providerUploadID,
			PartSizeBytes:    partSize,
			PartCount:        partCount,
			OriginalFilename: safeDisplayName(item.FileName),
			DeclaredMIME:     item.MimeType,
			DeclaredSize:     item.SizeBytes,
			DeclaredSHA256:   sha,
			FolderID:         folderID,
			DisplayName:      displayName,
			Alt:              strings.TrimSpace(item.Alt),
			Caption:          strings.TrimSpace(item.Caption),
			FocalX:           fp.X,
			FocalY:           fp.Y,
			Tags:             mergedTags,
			CustomFields:     mergedCustom,
			ExpiresAt:        expiresAt,
			CreatedBy:        actor,
			UpdatedBy:        actor,
			CreatedAt:        now,
			UpdatedAt:        now,
		})
	}

	stored, replayed, err := s.repo.CreateUploadOrder(ctx, sessionRec, itemRecords)
	if err != nil {
		cleanupMultiparts()
		return UploadOrder{}, err
	}
	if replayed {
		cleanupMultiparts()
		// Re-sign fresh transfers for idempotent replay of an active order if still PENDING/PARTIAL.
		if err := s.attachFreshTransfers(ctx, &stored, transfers); err != nil {
			return UploadOrder{}, err
		}
	}
	return s.projectOrder(ctx, stored, transfers, false), nil
}

func (s *Service) attachFreshTransfers(ctx context.Context, sess *UploadSessionRecord, transfers map[string]*UploadTransfer) error {
	ttl := time.Until(sess.ExpiresAt)
	if ttl <= 0 {
		return nil
	}
	for _, item := range sess.Items {
		if item.Status != UploadStatusPending {
			continue
		}
		if item.Strategy == StrategyMultipart {
			parts := make([]UploadPartTransfer, 0, item.PartCount)
			for pn := 1; pn <= item.PartCount; pn++ {
				offset, pLen := partByteRange(item.DeclaredSize, item.PartSizeBytes, item.PartCount, pn)
				signed, err := s.driver.SignUploadPart(ctx, storage.UploadPartRequest{
					Key: item.StorageKey, ProviderUploadID: item.ProviderUploadID, PartNumber: pn, SizeBytes: pLen, TTL: ttl,
				})
				if err != nil {
					return err
				}
				parts = append(parts, UploadPartTransfer{
					PartNumber: pn, OffsetBytes: offset, SizeBytes: pLen,
					Method: signed.Method, Path: signed.Path, URL: s.resolveTransferURL(ctx, signed.URL, signed.Path), Headers: signed.Headers,
				})
			}
			transfers[item.ID] = &UploadTransfer{PartSizeBytes: item.PartSizeBytes, PartCount: item.PartCount, Parts: parts}
		} else {
			disp := ""
			if localstore.IsDangerousInlineType(item.DeclaredMIME, item.OriginalFilename) {
				disp = fmt.Sprintf("attachment; filename=%q", item.OriginalFilename)
			}
			signed, err := s.driver.SignSinglePut(ctx, storage.SinglePutRequest{
				Key: item.StorageKey, UploadID: sess.ID, ItemID: item.ID, ContentType: item.DeclaredMIME, ContentDisposition: disp, SizeBytes: item.DeclaredSize, TTL: ttl,
			})
			if err != nil {
				return err
			}
			transfers[item.ID] = &UploadTransfer{
				Method: signed.Method, Path: signed.Path, URL: s.resolveTransferURL(ctx, signed.URL, signed.Path), Headers: signed.Headers,
			}
		}
	}
	return nil
}

func (s *Service) SignUploadParts(ctx context.Context, principal Principal, uploadID string, req SignUploadPartsRequest) (SignUploadPartsResponse, error) {
	if _, err := uuid.Parse(uploadID); err != nil {
		return SignUploadPartsResponse{}, ErrUploadNotFound
	}
	if _, err := uuid.Parse(req.ItemID); err != nil {
		return SignUploadPartsResponse{}, fmt.Errorf("%w: invalid itemId", ErrInvalidArgument)
	}
	if len(req.PartNumbers) == 0 || len(req.PartNumbers) > 1000 {
		return SignUploadPartsResponse{}, fmt.Errorf("%w: partNumbers must contain 1..1000 entries", ErrInvalidArgument)
	}

	sess, err := s.repo.GetUploadOrder(ctx, uploadID)
	if err != nil {
		return SignUploadPartsResponse{}, err
	}
	if !checkOwnerAccess(principal, sess.Owner) {
		return SignUploadPartsResponse{}, ErrUploadNotFound
	}
	if sess.Status == UploadStatusAborted || sess.Status == UploadStatusCompleted || sess.Status == UploadStatusFailed {
		return SignUploadPartsResponse{}, ErrUploadStateConflict
	}
	now := s.now()
	if sess.Status == UploadStatusExpired || now.After(sess.ExpiresAt) {
		return SignUploadPartsResponse{}, ErrUploadExpired
	}

	var target *UploadItemRecord
	for i := range sess.Items {
		if sess.Items[i].ID == req.ItemID {
			target = &sess.Items[i]
			break
		}
	}
	if target == nil || target.UploadID != uploadID {
		return SignUploadPartsResponse{}, fmt.Errorf("%w: itemId does not belong to uploadId", ErrInvalidArgument)
	}
	if target.Strategy != StrategyMultipart || target.Status != UploadStatusPending {
		return SignUploadPartsResponse{}, ErrUploadStateConflict
	}
	if now.After(target.ExpiresAt) {
		return SignUploadPartsResponse{}, ErrUploadExpired
	}

	ttl := time.Until(target.ExpiresAt)
	if maxTTL := s.cfg.Upload.CredentialTTL(); ttl > maxTTL {
		ttl = maxTTL
	}
	seenParts := make(map[int]bool, len(req.PartNumbers))
	uniqueNums := make([]int, 0, len(req.PartNumbers))
	for _, pn := range req.PartNumbers {
		if pn < 1 || pn > target.PartCount {
			return SignUploadPartsResponse{}, fmt.Errorf("%w: partNumber %d out of range 1..%d", ErrInvalidArgument, pn, target.PartCount)
		}
		if !seenParts[pn] {
			seenParts[pn] = true
			uniqueNums = append(uniqueNums, pn)
		}
	}
	sort.Ints(uniqueNums)

	parts := make([]UploadPartTransfer, 0, len(uniqueNums))
	for _, pn := range uniqueNums {
		offset, pLen := partByteRange(target.DeclaredSize, target.PartSizeBytes, target.PartCount, pn)
		signed, err := s.driver.SignUploadPart(ctx, storage.UploadPartRequest{
			Key:              target.StorageKey,
			ProviderUploadID: target.ProviderUploadID,
			PartNumber:       pn,
			SizeBytes:        pLen,
			TTL:              ttl,
		})
		if err != nil {
			return SignUploadPartsResponse{}, err
		}
		parts = append(parts, UploadPartTransfer{
			PartNumber:  pn,
			OffsetBytes: offset,
			SizeBytes:   pLen,
			Method:      signed.Method,
			Path:        signed.Path,
			URL:         s.resolveTransferURL(ctx, signed.URL, signed.Path),
			Headers:     signed.Headers,
		})
	}
	return SignUploadPartsResponse{
		UploadID:  uploadID,
		ItemID:    target.ID,
		ExpiresAt: now.Add(ttl),
		Parts:     parts,
	}, nil
}

func (s *Service) CompleteUploads(ctx context.Context, principal Principal, uploadID string, req CompleteUploadsRequest) (UploadOrder, error) {
	if _, err := uuid.Parse(uploadID); err != nil {
		return UploadOrder{}, ErrUploadNotFound
	}
	sess, err := s.repo.GetUploadOrder(ctx, uploadID)
	if err != nil {
		return UploadOrder{}, err
	}
	if !checkOwnerAccess(principal, sess.Owner) {
		return UploadOrder{}, ErrUploadNotFound
	}

	itemByID := make(map[string]UploadItemRecord, len(sess.Items))
	for _, it := range sess.Items {
		itemByID[it.ID] = it
	}

	var targets []CompleteUploadItemInput
	if len(req.Items) == 0 {
		for _, it := range sess.Items {
			if it.Status == UploadStatusPending {
				targets = append(targets, CompleteUploadItemInput{ItemID: it.ID})
			}
		}
	} else {
		seen := make(map[string]bool, len(req.Items))
		for _, reqItem := range req.Items {
			if _, err := uuid.Parse(reqItem.ItemID); err != nil {
				return UploadOrder{}, fmt.Errorf("%w: invalid itemId %q", ErrInvalidArgument, reqItem.ItemID)
			}
			if seen[reqItem.ItemID] {
				return UploadOrder{}, fmt.Errorf("%w: duplicate itemId %q", ErrInvalidArgument, reqItem.ItemID)
			}
			seen[reqItem.ItemID] = true
			if _, ok := itemByID[reqItem.ItemID]; !ok {
				return UploadOrder{}, fmt.Errorf("%w: itemId %q does not belong to uploadId %q", ErrInvalidArgument, reqItem.ItemID, uploadID)
			}
			targets = append(targets, reqItem)
		}
	}

	now := s.now()
	if sess.CompletedCount == 0 {
		if sess.Status == UploadStatusAborted {
			return UploadOrder{}, ErrUploadStateConflict
		}
		if sess.Status == UploadStatusExpired {
			return UploadOrder{}, ErrUploadExpired
		}
		if now.After(sess.ExpiresAt) {
			var expiredIDs []string
			for _, it := range sess.Items {
				if it.Status == UploadStatusPending {
					if it.Strategy == StrategyMultipart && it.ProviderUploadID != "" {
						_ = s.driver.AbortMultipart(ctx, it.StorageKey, it.ProviderUploadID)
					}
					_ = s.driver.DeleteObjects(ctx, []string{it.StorageKey})
					expiredIDs = append(expiredIDs, it.ID)
				}
			}
			if len(expiredIDs) > 0 {
				_ = s.repo.MarkUploadItemsExpired(ctx, expiredIDs, now)
			}
			return UploadOrder{}, ErrUploadExpired
		}
	}

	actor := principal.EffectiveActor()
	transientErrors := map[string]*ItemError{}
	var errMu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	for _, reqItem := range targets {
		rec := itemByID[reqItem.ItemID]
		if rec.Status != UploadStatusPending {
			continue
		}
		if now.After(rec.ExpiresAt) {
			if rec.Strategy == StrategyMultipart && rec.ProviderUploadID != "" {
				_ = s.driver.AbortMultipart(ctx, rec.StorageKey, rec.ProviderUploadID)
			}
			_ = s.driver.DeleteObjects(ctx, []string{rec.StorageKey})
			_ = s.repo.MarkUploadItemsExpired(ctx, []string{rec.ID}, now)
			continue
		}

		wg.Add(1)
		sem <- struct{}{}
		go func(item UploadItemRecord, override CompleteUploadItemInput) {
			defer wg.Done()
			defer func() { <-sem }()

			itemErr := s.completeSingleItem(ctx, principal, item, override, actor, now)
			if itemErr != nil {
				errMu.Lock()
				transientErrors[item.ID] = itemErr
				errMu.Unlock()
			}
		}(rec, reqItem)
	}
	wg.Wait()

	updated, err := s.repo.RefreshUploadSessionStatus(ctx, uploadID, actor, now)
	if err != nil {
		return UploadOrder{}, err
	}
	order := s.projectOrder(ctx, updated, nil, true)
	for i := range order.Items {
		if te, ok := transientErrors[order.Items[i].ItemID]; ok && order.Items[i].Status == UploadStatusPending {
			order.Items[i].Error = te
		}
	}
	return order, nil
}

func (s *Service) completeSingleItem(ctx context.Context, principal Principal, item UploadItemRecord, override CompleteUploadItemInput, actor string, now time.Time) *ItemError {
	if item.Strategy == StrategyMultipart {
		completedParts, partErr := s.resolveMultipartParts(ctx, item, override.Parts)
		if partErr != nil {
			return partErr
		}
		if _, err := s.driver.CompleteMultipart(ctx, item.StorageKey, item.ProviderUploadID, completedParts); err != nil {
			if errors.Is(err, storage.ErrInvalidPartOrder) || errors.Is(err, storage.ErrUploadNotFound) {
				return &ItemError{Code: "UPLOAD_OBJECT_NOT_READY", Message: "分片尚未全部上传完成", Retryable: true}
			}
			return &ItemError{Code: "UPLOAD_OBJECT_NOT_READY", Message: err.Error(), Retryable: true}
		}
	}

	meta, headerBytes, err := s.driver.InspectObject(ctx, item.StorageKey, 32768)
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotFound) {
			return &ItemError{Code: "UPLOAD_OBJECT_NOT_READY", Message: "待确认的存储对象尚未上传完成", Retryable: true}
		}
		return &ItemError{Code: "UPLOAD_OBJECT_NOT_READY", Message: err.Error(), Retryable: true}
	}

	if meta.Size != item.DeclaredSize {
		_ = s.driver.DeleteObjects(ctx, []string{item.StorageKey})
		_ = s.repo.FailUploadItem(ctx, item.UploadID, item.ID, UploadStatusFailed, "UPLOAD_CONTENT_MISMATCH", "上传文件大小与签发声明不一致", actor, now)
		return nil
	}

	actualSHA := meta.SHA256
	if actualSHA == "" && int64(len(headerBytes)) == meta.Size {
		sum := sha256.Sum256(headerBytes)
		actualSHA = hex.EncodeToString(sum[:])
	}
	if item.DeclaredSHA256 != "" && actualSHA != "" && !strings.EqualFold(actualSHA, item.DeclaredSHA256) {
		_ = s.driver.DeleteObjects(ctx, []string{item.StorageKey})
		_ = s.repo.FailUploadItem(ctx, item.UploadID, item.ID, UploadStatusFailed, "UPLOAD_CONTENT_MISMATCH", "上传文件摘要与签发声明不一致", actor, now)
		return nil
	}

	sniffedMIME := SniffContentMIME(headerBytes, item.DeclaredMIME)
	if s.cfg.Upload.IsMIMEBlocked(sniffedMIME) || !isMediaCategoryCompatible(item.DeclaredMIME, sniffedMIME) {
		_ = s.driver.DeleteObjects(ctx, []string{item.StorageKey})
		_ = s.repo.FailUploadItem(ctx, item.UploadID, item.ID, UploadStatusFailed, "UPLOAD_CONTENT_MISMATCH", "上传文件真实内容类型与声明不符或命中安全黑名单", actor, now)
		return nil
	}

	width, height := meta.Width, meta.Height
	if (width == 0 || height == 0) && strings.HasPrefix(sniffedMIME, "image/") && len(headerBytes) > 0 {
		if cfg, _, decErr := image.DecodeConfig(bytes.NewReader(headerBytes)); decErr == nil {
			width, height = cfg.Width, cfg.Height
		}
	}

	finalFolderID := item.FolderID
	if override.FolderID != nil {
		trimmed := strings.TrimSpace(*override.FolderID)
		if trimmed != "" {
			if _, err := uuid.Parse(trimmed); err != nil {
				return &ItemError{Code: "COMMON_INVALID_ARGUMENT", Message: "folderId 无效", Retryable: false}
			}
			if _, err := s.repo.GetFolder(ctx, trimmed, false); err != nil {
				return &ItemError{Code: "FOLDER_NOT_FOUND", Message: "目录不存在", Retryable: false}
			}
		}
		finalFolderID = trimmed
	}
	finalDisplayName := item.DisplayName
	if override.DisplayName != nil && strings.TrimSpace(*override.DisplayName) != "" {
		finalDisplayName = strings.TrimSpace(*override.DisplayName)
	}
	finalAlt := item.Alt
	if override.Alt != nil {
		finalAlt = strings.TrimSpace(*override.Alt)
	}
	finalCaption := item.Caption
	if override.Caption != nil {
		finalCaption = strings.TrimSpace(*override.Caption)
	}
	fp := FocalPoint{X: item.FocalX, Y: item.FocalY}
	if override.FocalPoint != nil {
		resolvedFP, fpErr := resolveFocalPoint(override.FocalPoint)
		if fpErr != nil {
			return &ItemError{Code: "COMMON_VALIDATION_FAILED", Message: "focalPoint 坐标必须在 [0,1] 范围内", Retryable: false}
		}
		fp = resolvedFP
	}
	finalTags := item.Tags
	if override.HasTags || len(override.Tags) > 0 {
		normTags, tagErr := NormalizeTags(override.Tags)
		if tagErr != nil {
			return &ItemError{Code: "COMMON_VALIDATION_FAILED", Message: tagErr.Error(), Retryable: false}
		}
		finalTags = normTags
	}
	mergedCustom := mergeAnyMaps(item.CustomFields, override.CustomFields)
	validatedCustom, cfErr := ValidateCustomFields(s.cfg.CustomFields, mergedCustom, true)
	if cfErr != nil {
		return &ItemError{Code: "COMMON_VALIDATION_FAILED", Message: cfErr.Error(), Retryable: false}
	}

	finalMIME := item.DeclaredMIME
	if sniffedMIME != "" && sniffedMIME != "application/octet-stream" {
		finalMIME = sniffedMIME
	}
	ext := safeExtension(item.OriginalFilename, finalMIME)
	assetID := s.newID()
	asset := MediaAsset{
		ID:               assetID,
		Owner:            item.Owner,
		FolderID:         finalFolderID,
		Provider:         item.Provider,
		Visibility:       item.Visibility,
		StorageKey:       item.StorageKey,
		OriginalFilename: item.OriginalFilename,
		DisplayName:      finalDisplayName,
		Alt:              finalAlt,
		Caption:          finalCaption,
		MediaType:        mediaTypeOfMIME(finalMIME),
		MIMEType:         finalMIME,
		Ext:              ext,
		ByteSize:         meta.Size,
		ETag:             meta.ETag,
		ChecksumSHA256:   actualSHA,
		Width:            width,
		Height:           height,
		FocalPoint:       fp,
		Tags:             finalTags,
		CustomFields:     validatedCustom,
		Status:           "READY",
		Version:          1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	policies := s.FormatPolicies()
	formatJobs := make([]FormatJobSpec, 0, len(policies))
	isRasterImage := isRasterImageMIME(finalMIME)
	for name := range policies {
		st := FormatStatusSkipped
		if isRasterImage {
			st = FormatStatusProcessing
		}
		formatJobs = append(formatJobs, FormatJobSpec{
			ID:            s.newID(),
			Name:          name,
			Status:        st,
			PolicyVersion: maxInt64(1, s.cfg.Formats.Version),
		})
	}

	if _, err := s.repo.CompleteUploadItem(ctx, item.UploadID, item.ID, asset, formatJobs, actor, now); err != nil {
		return &ItemError{Code: "MEDIA_ASSET_SAVE_FAILED", Message: "媒体记录保存失败", Retryable: true}
	}
	return nil
}

func (s *Service) resolveMultipartParts(ctx context.Context, item UploadItemRecord, provided []CompletedPartInput) ([]storage.CompletedPart, *ItemError) {
	if len(provided) > 0 {
		if len(provided) != item.PartCount {
			return nil, &ItemError{Code: "UPLOAD_OBJECT_NOT_READY", Message: "分片数量与签发计划不一致", Retryable: true}
		}
		sorted := append([]CompletedPartInput(nil), provided...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].PartNumber < sorted[j].PartNumber })
		out := make([]storage.CompletedPart, len(sorted))
		for idx, p := range sorted {
			if p.PartNumber != idx+1 || strings.TrimSpace(p.ETag) == "" {
				return nil, &ItemError{Code: "UPLOAD_OBJECT_NOT_READY", Message: "分片序号不连续或缺少 ETag", Retryable: true}
			}
			out[idx] = storage.CompletedPart{PartNumber: p.PartNumber, ETag: p.ETag}
		}
		return out, nil
	}

	listed, err := s.driver.ListParts(ctx, item.StorageKey, item.ProviderUploadID)
	if err != nil {
		return nil, &ItemError{Code: "UPLOAD_OBJECT_NOT_READY", Message: "无法读取已上传分片列表", Retryable: true}
	}
	byNum := make(map[int]storage.UploadedPart, len(listed))
	for _, p := range listed {
		byNum[p.PartNumber] = p
	}
	out := make([]storage.CompletedPart, 0, item.PartCount)
	var sumSize int64
	for pn := 1; pn <= item.PartCount; pn++ {
		part, ok := byNum[pn]
		if !ok {
			return nil, &ItemError{Code: "UPLOAD_OBJECT_NOT_READY", Message: fmt.Sprintf("分片 %d 尚未上传", pn), Retryable: true}
		}
		_, expectedLen := partByteRange(item.DeclaredSize, item.PartSizeBytes, item.PartCount, pn)
		if part.Size != expectedLen {
			return nil, &ItemError{Code: "UPLOAD_OBJECT_NOT_READY", Message: fmt.Sprintf("分片 %d 大小不匹配", pn), Retryable: true}
		}
		sumSize += part.Size
		out = append(out, storage.CompletedPart{PartNumber: pn, ETag: part.ETag})
	}
	if sumSize != item.DeclaredSize {
		return nil, &ItemError{Code: "UPLOAD_OBJECT_NOT_READY", Message: "分片总大小与声明不一致", Retryable: true}
	}
	return out, nil
}

func (s *Service) GetUpload(ctx context.Context, principal Principal, uploadID string) (UploadOrder, error) {
	if _, err := uuid.Parse(uploadID); err != nil {
		return UploadOrder{}, ErrUploadNotFound
	}
	sess, err := s.repo.GetUploadOrder(ctx, uploadID)
	if err != nil {
		return UploadOrder{}, err
	}
	if !checkOwnerAccess(principal, sess.Owner) {
		return UploadOrder{}, ErrUploadNotFound
	}
	return s.projectOrder(ctx, sess, nil, true), nil
}

func (s *Service) AbortUpload(ctx context.Context, principal Principal, uploadID string) (UploadOrder, error) {
	if _, err := uuid.Parse(uploadID); err != nil {
		return UploadOrder{}, ErrUploadNotFound
	}
	sess, err := s.repo.GetUploadOrder(ctx, uploadID)
	if err != nil {
		return UploadOrder{}, err
	}
	if !checkOwnerAccess(principal, sess.Owner) {
		return UploadOrder{}, ErrUploadNotFound
	}
	if sess.Status == UploadStatusCompleted {
		return UploadOrder{}, ErrUploadStateConflict
	}
	if sess.Status == UploadStatusAborted {
		return s.projectOrder(ctx, sess, nil, true), nil
	}

	var keysToDelete []string
	for _, it := range sess.Items {
		if it.Status == UploadStatusPending || it.Status == UploadStatusFailed {
			if it.Strategy == StrategyMultipart && it.ProviderUploadID != "" {
				_ = s.driver.AbortMultipart(ctx, it.StorageKey, it.ProviderUploadID)
			}
			keysToDelete = append(keysToDelete, it.StorageKey)
		}
	}
	if len(keysToDelete) > 0 {
		_ = s.driver.DeleteObjects(ctx, keysToDelete)
	}

	updated, err := s.repo.AbortPendingUploadItems(ctx, uploadID, principal.EffectiveActor(), s.now())
	if err != nil {
		return UploadOrder{}, err
	}
	return s.projectOrder(ctx, updated, nil, true), nil
}

func (s *Service) projectOrder(ctx context.Context, sess UploadSessionRecord, transfers map[string]*UploadTransfer, includeAssets bool) UploadOrder {
	summary := UploadSummary{Total: len(sess.Items)}
	items := make([]UploadOrderItem, 0, len(sess.Items))
	for _, rec := range sess.Items {
		switch rec.Status {
		case UploadStatusCompleted:
			summary.Completed++
		case UploadStatusPending:
			summary.Pending++
		case UploadStatusFailed:
			summary.Failed++
		case UploadStatusAborted:
			summary.Aborted++
		case UploadStatusExpired:
			summary.Expired++
		}
		item := UploadOrderItem{
			ItemID:     rec.ID,
			ClientID:   rec.ClientID,
			Status:     rec.Status,
			Strategy:   rec.Strategy,
			Visibility: rec.Visibility,
			ObjectKey:  rec.StorageKey,
			MimeType:   rec.DeclaredMIME,
			SizeBytes:  rec.DeclaredSize,
			ExpiresAt:  rec.ExpiresAt,
			AssetID:    rec.AssetID,
		}
		if transfers != nil {
			if tr, ok := transfers[rec.ID]; ok {
				item.Upload = tr
			}
		}
		if includeAssets && rec.Status == UploadStatusCompleted && rec.AssetID != "" {
			if asset, err := s.repo.GetAsset(ctx, rec.AssetID, false); err == nil {
				projected := s.projectAsset(ctx, asset)
				item.Asset = &projected
			}
		}
		if rec.ErrorCode != "" {
			item.Error = &ItemError{
				Code:      rec.ErrorCode,
				Message:   rec.ErrorMessage,
				Retryable: rec.ErrorCode == "UPLOAD_OBJECT_NOT_READY",
			}
		}
		items = append(items, item)
	}
	return UploadOrder{
		UploadID:  sess.ID,
		Status:    sess.Status,
		Provider:  sess.Provider,
		BaseURL:   s.effectiveBaseURL(ctx),
		ExpiresAt: sess.ExpiresAt,
		Summary:   summary,
		Items:     items,
		CreatedAt: sess.CreatedAt,
		UpdatedAt: sess.UpdatedAt,
	}
}

func (s *Service) resolveTransferURL(ctx context.Context, rawURL, reqPath string) string {
	if strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") {
		return rawURL
	}
	base := s.effectiveBaseURL(ctx)
	if base == "" {
		return reqPath
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(reqPath, "/")
}

func parseVisibility(raw string) (storage.Visibility, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "public":
		return storage.VisibilityPublic, nil
	case "private":
		return storage.VisibilityPrivate, nil
	default:
		return "", fmt.Errorf("%w: visibility must be public or private", ErrInvalidArgument)
	}
}

func resolveFocalPoint(fp *FocalPoint) (FocalPoint, error) {
	if fp == nil {
		return FocalPoint{X: 0.5, Y: 0.5}, nil
	}
	if fp.X < 0 || fp.X > 1 || fp.Y < 0 || fp.Y > 1 {
		return FocalPoint{}, fmt.Errorf("%w: focalPoint coordinates must be between 0 and 1", ErrValidationFailed)
	}
	return *fp, nil
}

func computePartPlan(totalSize, configuredPartSize, minPartSize int64) (int64, int) {
	if minPartSize <= 0 {
		minPartSize = 64 << 10
	}
	partSize := configuredPartSize
	if partSize < minPartSize {
		partSize = minPartSize
	}
	if totalSize <= partSize {
		return totalSize, 1
	}
	count := int((totalSize + partSize - 1) / partSize)
	if count > 10000 {
		partSize = (totalSize + 9999) / 10000
		count = int((totalSize + partSize - 1) / partSize)
	}
	return partSize, count
}

func partByteRange(totalSize, partSize int64, partCount, partNumber int) (offset, length int64) {
	offset = int64(partNumber-1) * partSize
	if partNumber == partCount {
		length = totalSize - offset
	} else {
		length = partSize
	}
	return offset, length
}

func safeDisplayName(name string) string {
	n := filepath.Base(strings.TrimSpace(name))
	n = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r < 32 {
			return '_'
		}
		return r
	}, n)
	if strings.TrimSpace(n) == "" || n == "." || n == ".." {
		return "upload.bin"
	}
	return n
}

func safeExtension(fileName, mimeType string) string {
	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(fileName)))
	if ext != "" && len(ext) <= 16 && !strings.ContainsAny(ext, `/\ `) {
		return ext
	}
	switch strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0])) {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/svg+xml":
		return ".svg"
	case "application/pdf":
		return ".pdf"
	case "video/mp4":
		return ".mp4"
	case "audio/mpeg":
		return ".mp3"
	default:
		return ".bin"
	}
}

func SniffContentMIME(header []byte, declaredMIME string) string {
	if len(header) == 0 {
		return strings.ToLower(strings.TrimSpace(strings.Split(declaredMIME, ";")[0]))
	}
	// Strip UTF-8 BOM and leading whitespace for markup/script sniffing.
	trimmed := bytes.TrimPrefix(header, []byte{0xEF, 0xBB, 0xBF})
	lowerPrefix := strings.ToLower(strings.TrimSpace(string(trimmed[:minInt(len(trimmed), 512)])))
	switch {
	case strings.HasPrefix(lowerPrefix, "<!doctype html"), strings.HasPrefix(lowerPrefix, "<html"), strings.Contains(lowerPrefix, "<script"):
		return "text/html"
	case strings.HasPrefix(lowerPrefix, "<svg"), (strings.HasPrefix(lowerPrefix, "<?xml") && strings.Contains(lowerPrefix, "<svg")):
		return "image/svg+xml"
	}
	detected := strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(header), ";")[0]))
	if detected == "application/octet-stream" && declaredMIME != "" {
		return strings.ToLower(strings.TrimSpace(strings.Split(declaredMIME, ";")[0]))
	}
	return detected
}

func isMediaCategoryCompatible(declaredMIME, sniffedMIME string) bool {
	dec := strings.ToLower(strings.TrimSpace(strings.Split(declaredMIME, ";")[0]))
	snf := strings.ToLower(strings.TrimSpace(strings.Split(sniffedMIME, ";")[0]))
	if dec == "application/octet-stream" || snf == "" || snf == "application/octet-stream" {
		return true
	}
	if dec == snf {
		return true
	}
	// Allow image/* with image/* (e.g., jpg vs png vs webp), EXCEPT svg+xml vs raster
	if strings.HasPrefix(dec, "image/") && dec != "image/svg+xml" {
		return strings.HasPrefix(snf, "image/") && snf != "image/svg+xml"
	}
	if strings.HasPrefix(dec, "video/") {
		return strings.HasPrefix(snf, "video/") || snf == "application/octet-stream"
	}
	if strings.HasPrefix(dec, "audio/") {
		return strings.HasPrefix(snf, "audio/") || snf == "application/octet-stream"
	}
	if strings.HasPrefix(dec, "text/") && (snf == "text/plain" || strings.HasPrefix(snf, "text/")) && snf != "text/html" {
		return true
	}
	return dec == snf
}

func mediaTypeOfMIME(mime string) string {
	if idx := strings.IndexByte(mime, '/'); idx > 0 {
		return mime[:idx]
	}
	return "unknown"
}

func isRasterImageMIME(mime string) bool {
	switch strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0])) {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
