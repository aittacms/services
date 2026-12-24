package repository

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aittacms/services/services/media-api/internal/media"
)

type MemoryRepository struct {
	mu       sync.RWMutex
	folders  map[string]media.MediaFolder
	assets   map[string]media.MediaAsset
	formats  map[string]map[string]memFormatRow // assetID -> formatName -> row
	sessions map[string]media.UploadSessionRecord
	items    map[string]media.UploadItemRecord
	ops      map[string]media.MediaOperation
	opIdem   map[string]idemEntry
	sessIdem map[string]idemEntry
}

type memFormatRow struct {
	media.MediaFormat
	AssetID       string
	Owner         string
	PolicyVersion int64
	LeaseOwner    string
	LeaseUntil    *time.Time
	Attempts      int
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

type idemEntry struct {
	ID     string
	Digest string
}

func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{
		folders:  map[string]media.MediaFolder{},
		assets:   map[string]media.MediaAsset{},
		formats:  map[string]map[string]memFormatRow{},
		sessions: map[string]media.UploadSessionRecord{},
		items:    map[string]media.UploadItemRecord{},
		ops:      map[string]media.MediaOperation{},
		opIdem:   map[string]idemEntry{},
		sessIdem: map[string]idemEntry{},
	}
}

func (r *MemoryRepository) Ping(context.Context) error { return nil }

func (r *MemoryRepository) CreateUploadOrder(_ context.Context, session media.UploadSessionRecord, items []media.UploadItemRecord) (media.UploadSessionRecord, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if session.IdempotencyKeyHash != "" {
		if existing, ok := r.sessIdem[session.IdempotencyKeyHash]; ok {
			if existing.Digest != session.RequestDigest {
				return media.UploadSessionRecord{}, false, media.ErrIdempotencyKeyReused
			}
			return r.assembleSessionLocked(existing.ID), true, nil
		}
	}
	r.sessions[session.ID] = session
	for _, it := range items {
		r.items[it.ID] = it
	}
	if session.IdempotencyKeyHash != "" {
		r.sessIdem[session.IdempotencyKeyHash] = idemEntry{ID: session.ID, Digest: session.RequestDigest}
	}
	return r.assembleSessionLocked(session.ID), false, nil
}

func (r *MemoryRepository) GetUploadOrder(_ context.Context, uploadID string) (media.UploadSessionRecord, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if _, ok := r.sessions[uploadID]; !ok {
		return media.UploadSessionRecord{}, media.ErrUploadNotFound
	}
	return r.assembleSessionLocked(uploadID), nil
}

func (r *MemoryRepository) CompleteUploadItem(_ context.Context, uploadID, itemID string, asset media.MediaAsset, formats []media.FormatJobSpec, actor string, now time.Time) (media.MediaAsset, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	it, ok := r.items[itemID]
	if !ok || it.UploadID != uploadID {
		return media.MediaAsset{}, media.ErrUploadNotFound
	}
	if it.Status == media.UploadStatusCompleted && it.AssetID != "" {
		return r.assembleAssetLocked(it.AssetID), nil
	}
	if asset.Tags == nil {
		asset.Tags = []string{}
	}
	if asset.CustomFields == nil {
		asset.CustomFields = map[string]any{}
	}
	asset.Formats = map[string]media.MediaFormat{}
	r.assets[asset.ID] = asset
	r.formats[asset.ID] = map[string]memFormatRow{}
	for _, spec := range formats {
		r.formats[asset.ID][spec.Name] = memFormatRow{
			MediaFormat: media.MediaFormat{
				ID:     spec.ID,
				Name:   spec.Name,
				Status: spec.Status,
			},
			AssetID:       asset.ID,
			Owner:         asset.Owner,
			PolicyVersion: spec.PolicyVersion,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
	}

	it.Status = media.UploadStatusCompleted
	it.AssetID = asset.ID
	it.ErrorCode = ""
	it.ErrorMessage = ""
	it.UpdatedBy = actor
	it.UpdatedAt = now
	r.items[itemID] = it

	r.recomputeSessionLocked(uploadID, actor, now)
	return r.assembleAssetLocked(asset.ID), nil
}

func (r *MemoryRepository) FailUploadItem(_ context.Context, uploadID, itemID, status, errCode, errMsg, actor string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	it, ok := r.items[itemID]
	if !ok || it.UploadID != uploadID {
		return media.ErrUploadNotFound
	}
	it.Status = status
	it.ErrorCode = errCode
	it.ErrorMessage = errMsg
	it.UpdatedBy = actor
	it.UpdatedAt = now
	r.items[itemID] = it
	r.recomputeSessionLocked(uploadID, actor, now)
	return nil
}

func (r *MemoryRepository) AbortPendingUploadItems(_ context.Context, uploadID, actor string, now time.Time) (media.UploadSessionRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.sessions[uploadID]; !ok {
		return media.UploadSessionRecord{}, media.ErrUploadNotFound
	}
	for id, it := range r.items {
		if it.UploadID == uploadID && (it.Status == media.UploadStatusPending || it.Status == media.UploadStatusFailed) {
			it.Status = media.UploadStatusAborted
			it.UpdatedBy = actor
			it.UpdatedAt = now
			r.items[id] = it
		}
	}
	r.recomputeSessionLocked(uploadID, actor, now)
	return r.assembleSessionLocked(uploadID), nil
}

func (r *MemoryRepository) RefreshUploadSessionStatus(_ context.Context, uploadID, actor string, now time.Time) (media.UploadSessionRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.sessions[uploadID]; !ok {
		return media.UploadSessionRecord{}, media.ErrUploadNotFound
	}
	r.recomputeSessionLocked(uploadID, actor, now)
	return r.assembleSessionLocked(uploadID), nil
}

func (r *MemoryRepository) FindExpiredPendingItems(_ context.Context, now time.Time, limit int) ([]media.UploadItemRecord, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var out []media.UploadItemRecord
	for _, it := range r.items {
		if it.Status == media.UploadStatusPending && now.After(it.ExpiresAt) {
			out = append(out, it)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (r *MemoryRepository) MarkUploadItemsExpired(_ context.Context, itemIDs []string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	touched := map[string]bool{}
	for _, id := range itemIDs {
		it, ok := r.items[id]
		if !ok || it.Status != media.UploadStatusPending {
			continue
		}
		it.Status = media.UploadStatusExpired
		it.ErrorCode = "UPLOAD_EXPIRED"
		it.ErrorMessage = "上传会话已过期"
		it.UpdatedBy = "service:media-api/gc"
		it.UpdatedAt = now
		r.items[id] = it
		touched[it.UploadID] = true
	}
	for uploadID := range touched {
		r.recomputeSessionLocked(uploadID, "service:media-api/gc", now)
	}
	return nil
}

func (r *MemoryRepository) recomputeSessionLocked(uploadID, actor string, now time.Time) {
	sess, ok := r.sessions[uploadID]
	if !ok {
		return
	}
	var total, completed, pending, failed, aborted, expired int
	for _, it := range r.items {
		if it.UploadID != uploadID {
			continue
		}
		total++
		switch it.Status {
		case media.UploadStatusCompleted:
			completed++
		case media.UploadStatusPending:
			pending++
		case media.UploadStatusFailed:
			failed++
		case media.UploadStatusAborted:
			aborted++
		case media.UploadStatusExpired:
			expired++
		}
	}
	sess.TotalCount = total
	sess.CompletedCount = completed
	sess.FailedCount = failed
	switch {
	case total > 0 && completed == total:
		sess.Status = media.UploadStatusCompleted
	case completed > 0:
		sess.Status = media.UploadStatusPartial
	case pending > 0:
		sess.Status = media.UploadStatusPending
	case expired > 0 && failed == 0 && aborted == 0:
		sess.Status = media.UploadStatusExpired
	case aborted > 0 && failed == 0:
		sess.Status = media.UploadStatusAborted
	default:
		sess.Status = media.UploadStatusFailed
	}
	sess.UpdatedBy = actor
	sess.UpdatedAt = now
	r.sessions[uploadID] = sess
}

func (r *MemoryRepository) assembleSessionLocked(uploadID string) media.UploadSessionRecord {
	sess := r.sessions[uploadID]
	var items []media.UploadItemRecord
	for _, it := range r.items {
		if it.UploadID == uploadID {
			items = append(items, it)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ItemIndex < items[j].ItemIndex })
	sess.Items = items
	return sess
}

func (r *MemoryRepository) assembleAssetLocked(assetID string) media.MediaAsset {
	a := r.assets[assetID]
	outFormats := map[string]media.MediaFormat{}
	for name, row := range r.formats[assetID] {
		outFormats[name] = row.MediaFormat
	}
	a.Formats = outFormats
	return a
}

func (r *MemoryRepository) GetAsset(_ context.Context, assetID string, includeDeleted bool) (media.MediaAsset, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	a, ok := r.assets[assetID]
	if !ok || (!includeDeleted && a.DeletedAt != nil) {
		return media.MediaAsset{}, media.ErrNotFound
	}
	return r.assembleAssetLocked(assetID), nil
}

func (r *MemoryRepository) ListAssets(_ context.Context, req media.ListAssetsRequest, trash bool) (media.ListAssetsResponse, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var filtered []media.MediaAsset
	for id, a := range r.assets {
		if trash {
			if a.DeletedAt == nil {
				continue
			}
		} else if a.DeletedAt != nil {
			continue
		}
		if req.RootOnly && a.FolderID != "" {
			continue
		}
		if req.FolderID != "" && a.FolderID != req.FolderID {
			continue
		}
		if req.MediaType != "" && a.MediaType != req.MediaType {
			continue
		}
		if req.MIMEType != "" && a.MIMEType != req.MIMEType {
			continue
		}
		if req.Visibility != "" && a.Visibility != req.Visibility {
			continue
		}
		if req.ChecksumSHA256 != "" && !strings.EqualFold(a.ChecksumSHA256, req.ChecksumSHA256) {
			continue
		}
		if req.Tag != "" && !containsString(a.Tags, req.Tag) {
			continue
		}
		if req.Query != "" {
			q := strings.ToLower(req.Query)
			if !strings.Contains(strings.ToLower(a.DisplayName), q) && !strings.Contains(strings.ToLower(a.OriginalFilename), q) {
				continue
			}
		}
		if len(req.CustomFilter) > 0 && !jsonContains(a.CustomFields, req.CustomFilter) {
			continue
		}
		filtered = append(filtered, r.assembleAssetLocked(id))
	}

	sortOrder := strings.ToLower(req.SortOrder)
	asc := sortOrder == "asc"
	sort.Slice(filtered, func(i, j int) bool {
		var less bool
		switch req.SortBy {
		case "updatedAt":
			if !filtered[i].UpdatedAt.Equal(filtered[j].UpdatedAt) {
				less = filtered[i].UpdatedAt.Before(filtered[j].UpdatedAt)
			} else {
				less = filtered[i].ID < filtered[j].ID
			}
		case "displayName":
			if filtered[i].DisplayName != filtered[j].DisplayName {
				less = filtered[i].DisplayName < filtered[j].DisplayName
			} else {
				less = filtered[i].ID < filtered[j].ID
			}
		default:
			if !filtered[i].CreatedAt.Equal(filtered[j].CreatedAt) {
				less = filtered[i].CreatedAt.Before(filtered[j].CreatedAt)
			} else {
				less = filtered[i].ID < filtered[j].ID
			}
		}
		if asc {
			return less
		}
		return !less
	})

	offset := decodeOffsetCursor(req.Cursor)
	if offset > len(filtered) {
		offset = len(filtered)
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	end := offset + limit
	hasMore := end < len(filtered)
	if end > len(filtered) {
		end = len(filtered)
	}
	var nextCursor string
	if hasMore {
		nextCursor = encodeOffsetCursor(end)
	}
	return media.ListAssetsResponse{
		Items:      filtered[offset:end],
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

func (r *MemoryRepository) UpdateAsset(_ context.Context, assetID string, req media.UpdateAssetRequest, resolvedCustomFields map[string]any, resolvedTags []string, requeueFormats []string, _ string, now time.Time) (media.MediaAsset, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	a, ok := r.assets[assetID]
	if !ok || a.DeletedAt != nil {
		return media.MediaAsset{}, media.ErrNotFound
	}
	if req.IfMatch != nil && *req.IfMatch != a.Version {
		return media.MediaAsset{}, media.ErrVersionMismatch
	}
	if req.DisplayName != nil {
		a.DisplayName = strings.TrimSpace(*req.DisplayName)
	}
	if req.Alt != nil {
		a.Alt = strings.TrimSpace(*req.Alt)
	}
	if req.Caption != nil {
		a.Caption = strings.TrimSpace(*req.Caption)
	}
	if req.FolderID != nil {
		a.FolderID = strings.TrimSpace(*req.FolderID)
	}
	if req.FocalPoint != nil {
		a.FocalPoint = *req.FocalPoint
	}
	if req.HasTags {
		a.Tags = resolvedTags
	}
	if req.CustomFields != nil {
		a.CustomFields = resolvedCustomFields
	}
	a.Version++
	a.UpdatedAt = now
	r.assets[assetID] = a

	if len(requeueFormats) > 0 {
		if fmts, exists := r.formats[assetID]; exists {
			for _, name := range requeueFormats {
				if row, ok := fmts[name]; ok {
					row.Status = media.FormatStatusProcessing
					row.LeaseOwner = ""
					row.LeaseUntil = nil
					row.Attempts = 0
					row.ErrorMessage = ""
					row.UpdatedAt = now
					fmts[name] = row
				}
			}
		}
	}
	return r.assembleAssetLocked(assetID), nil
}

func (r *MemoryRepository) SoftDeleteAsset(_ context.Context, assetID string, expectedVersion *int64, _ string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	a, ok := r.assets[assetID]
	if !ok || a.DeletedAt != nil {
		return media.ErrNotFound
	}
	if expectedVersion != nil && *expectedVersion != a.Version {
		return media.ErrVersionMismatch
	}
	a.DeletedAt = &now
	a.Version++
	a.UpdatedAt = now
	r.assets[assetID] = a
	return nil
}

func (r *MemoryRepository) RestoreAsset(_ context.Context, assetID string, targetFolderID *string, _ string, now time.Time) (media.MediaAsset, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	a, ok := r.assets[assetID]
	if !ok || a.DeletedAt == nil {
		return media.MediaAsset{}, media.ErrNotFound
	}
	if targetFolderID != nil {
		a.FolderID = *targetFolderID
	}
	a.DeletedAt = nil
	a.Version++
	a.UpdatedAt = now
	r.assets[assetID] = a
	return r.assembleAssetLocked(assetID), nil
}

func (r *MemoryRepository) CreateFolder(_ context.Context, folder media.MediaFolder, _ string) (media.MediaFolder, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, f := range r.folders {
		if f.DeletedAt == nil && f.ParentID == folder.ParentID && strings.EqualFold(f.Name, folder.Name) {
			return media.MediaFolder{}, media.ErrFolderNameConflict
		}
	}
	r.folders[folder.ID] = folder
	return folder, nil
}

func (r *MemoryRepository) GetFolder(_ context.Context, folderID string, includeDeleted bool) (media.MediaFolder, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	f, ok := r.folders[folderID]
	if !ok || (!includeDeleted && f.DeletedAt != nil) {
		return media.MediaFolder{}, media.ErrFolderNotFound
	}
	return f, nil
}

func (r *MemoryRepository) ListFolders(_ context.Context, req media.ListFoldersRequest, trash bool) (media.ListFoldersResponse, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var filtered []media.MediaFolder
	for _, f := range r.folders {
		if trash {
			if f.DeletedAt == nil {
				continue
			}
		} else if f.DeletedAt != nil {
			continue
		}
		if req.RootOnly && f.ParentID != "" {
			continue
		}
		if req.ParentID != "" && f.ParentID != req.ParentID {
			continue
		}
		if req.Query != "" && !strings.Contains(strings.ToLower(f.Name), strings.ToLower(req.Query)) {
			continue
		}
		filtered = append(filtered, f)
	}
	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].Path != filtered[j].Path {
			return filtered[i].Path < filtered[j].Path
		}
		return filtered[i].ID < filtered[j].ID
	})
	offset := decodeOffsetCursor(req.Cursor)
	if offset > len(filtered) {
		offset = len(filtered)
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 50
	}
	end := offset + limit
	hasMore := end < len(filtered)
	if end > len(filtered) {
		end = len(filtered)
	}
	var nextCursor string
	if hasMore {
		nextCursor = encodeOffsetCursor(end)
	}
	return media.ListFoldersResponse{Items: filtered[offset:end], NextCursor: nextCursor, HasMore: hasMore}, nil
}

func (r *MemoryRepository) ListAllActiveFolders(_ context.Context) ([]media.MediaFolder, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var out []media.MediaFolder
	for _, f := range r.folders {
		if f.DeletedAt == nil {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (r *MemoryRepository) UpdateFolder(_ context.Context, folderID string, req media.UpdateFolderRequest, _ string, now time.Time) (media.MediaFolder, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	f, ok := r.folders[folderID]
	if !ok || f.DeletedAt != nil {
		return media.MediaFolder{}, media.ErrFolderNotFound
	}
	if req.IfMatch != nil && *req.IfMatch != f.Version {
		return media.MediaFolder{}, media.ErrVersionMismatch
	}
	newName := f.Name
	if req.Name != nil {
		newName = *req.Name
	}
	newParent := f.ParentID
	if req.ParentID != nil {
		newParent = *req.ParentID
	}
	if newParent != "" {
		// Cycle check
		cur := newParent
		for cur != "" {
			if cur == folderID {
				return media.MediaFolder{}, media.ErrFolderCycle
			}
			p, exists := r.folders[cur]
			if !exists || p.DeletedAt != nil {
				return media.MediaFolder{}, media.ErrFolderNotFound
			}
			cur = p.ParentID
		}
	}
	for id, sib := range r.folders {
		if id != folderID && sib.DeletedAt == nil && sib.ParentID == newParent && strings.EqualFold(sib.Name, newName) {
			return media.MediaFolder{}, media.ErrFolderNameConflict
		}
	}

	oldPath := f.Path
	parentPath := ""
	if newParent != "" {
		parentPath = r.folders[newParent].Path
	}
	newPath := strings.TrimRight(parentPath, "/") + "/" + newName
	f.Name = newName
	f.ParentID = newParent
	f.Path = newPath
	f.Version++
	f.UpdatedAt = now
	r.folders[folderID] = f

	if oldPath != newPath {
		for id, child := range r.folders {
			if id != folderID && strings.HasPrefix(child.Path, oldPath+"/") {
				child.Path = newPath + strings.TrimPrefix(child.Path, oldPath)
				child.UpdatedAt = now
				r.folders[id] = child
			}
		}
	}
	return f, nil
}

func (r *MemoryRepository) SoftDeleteFolder(_ context.Context, folderID string, expectedVersion *int64, _ string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	f, ok := r.folders[folderID]
	if !ok || f.DeletedAt != nil {
		return media.ErrFolderNotFound
	}
	if expectedVersion != nil && *expectedVersion != f.Version {
		return media.ErrVersionMismatch
	}
	for _, child := range r.folders {
		if child.DeletedAt == nil && child.ParentID == folderID {
			return media.ErrFolderNotEmpty
		}
	}
	for _, a := range r.assets {
		if a.DeletedAt == nil && a.FolderID == folderID {
			return media.ErrFolderNotEmpty
		}
	}
	f.DeletedAt = &now
	f.Version++
	f.UpdatedAt = now
	r.folders[folderID] = f
	return nil
}

func (r *MemoryRepository) RestoreFolder(_ context.Context, folderID string, targetParentID *string, _ string, now time.Time) (media.MediaFolder, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	f, ok := r.folders[folderID]
	if !ok || f.DeletedAt == nil {
		return media.MediaFolder{}, media.ErrFolderNotFound
	}
	newParent := f.ParentID
	if targetParentID != nil {
		newParent = *targetParentID
	}
	parentPath := ""
	if newParent != "" {
		p, ok := r.folders[newParent]
		if !ok || p.DeletedAt != nil {
			return media.MediaFolder{}, media.ErrFolderNotFound
		}
		parentPath = p.Path
	}
	for id, sib := range r.folders {
		if id != folderID && sib.DeletedAt == nil && sib.ParentID == newParent && strings.EqualFold(sib.Name, f.Name) {
			return media.MediaFolder{}, media.ErrFolderNameConflict
		}
	}
	f.ParentID = newParent
	f.Path = strings.TrimRight(parentPath, "/") + "/" + f.Name
	f.DeletedAt = nil
	f.Version++
	f.UpdatedAt = now
	r.folders[folderID] = f
	return f, nil
}

func (r *MemoryRepository) ClaimFormatJob(_ context.Context, workerID string, now, leaseUntil time.Time) (media.FormatJobRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for assetID, fmts := range r.formats {
		a, ok := r.assets[assetID]
		if !ok || a.DeletedAt != nil {
			continue
		}
		for name, row := range fmts {
			if row.Status != media.FormatStatusProcessing {
				continue
			}
			if row.LeaseUntil != nil && row.LeaseUntil.After(now) {
				continue
			}
			row.LeaseOwner = workerID
			row.LeaseUntil = &leaseUntil
			row.Attempts++
			row.UpdatedAt = now
			fmts[name] = row
			return media.FormatJobRecord{
				ID:            row.ID,
				AssetID:       assetID,
				Owner:         a.Owner,
				Name:          row.Name,
				Status:        row.Status,
				Visibility:    a.Visibility,
				SourceKey:     a.StorageKey,
				SourceSHA256:  a.ChecksumSHA256,
				SourceSize:    a.ByteSize,
				FocalX:        a.FocalPoint.X,
				FocalY:        a.FocalPoint.Y,
				PolicyVersion: row.PolicyVersion,
				Attempts:      row.Attempts,
			}, nil
		}
	}
	return media.FormatJobRecord{}, media.ErrNotFound
}

func (r *MemoryRepository) CompleteFormatJob(_ context.Context, job media.FormatJobRecord, result media.FormatCompletion, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	fmts, ok := r.formats[job.AssetID]
	if !ok {
		return media.ErrNotFound
	}
	row, ok := fmts[job.Name]
	if !ok {
		return media.ErrNotFound
	}
	row.Status = media.FormatStatusReady
	row.StorageKey = result.StorageKey
	row.MIMEType = result.MIMEType
	row.Ext = result.Ext
	row.ByteSize = result.ByteSize
	row.Width = result.Width
	row.Height = result.Height
	row.ErrorMessage = ""
	row.LeaseOwner = ""
	row.LeaseUntil = nil
	row.UpdatedAt = now
	fmts[job.Name] = row

	if a, ok := r.assets[job.AssetID]; ok {
		changed := false
		if a.Width == 0 && result.SourceWidth > 0 {
			a.Width = result.SourceWidth
			a.Height = result.SourceHeight
			changed = true
		}
		if a.ChecksumSHA256 == "" && result.SourceSHA256 != "" {
			a.ChecksumSHA256 = result.SourceSHA256
			changed = true
		}
		if changed {
			a.UpdatedAt = now
			r.assets[job.AssetID] = a
		}
	}
	return nil
}

func (r *MemoryRepository) FailFormatJob(_ context.Context, job media.FormatJobRecord, errMsg string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	fmts, ok := r.formats[job.AssetID]
	if !ok {
		return media.ErrNotFound
	}
	row, ok := fmts[job.Name]
	if !ok {
		return media.ErrNotFound
	}
	row.Status = media.FormatStatusFailed
	row.ErrorMessage = errMsg
	row.LeaseOwner = ""
	row.LeaseUntil = nil
	row.UpdatedAt = now
	fmts[job.Name] = row
	return nil
}

func (r *MemoryRepository) CreateOperation(_ context.Context, op media.MediaOperation, idempotencyKeyHash, requestDigest, _ string) (media.MediaOperation, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if idempotencyKeyHash != "" {
		if existing, ok := r.opIdem[idempotencyKeyHash]; ok {
			if existing.Digest != requestDigest {
				return media.MediaOperation{}, false, media.ErrIdempotencyKeyReused
			}
			return r.ops[existing.ID], true, nil
		}
	}
	r.ops[op.ID] = op
	if idempotencyKeyHash != "" {
		r.opIdem[idempotencyKeyHash] = idemEntry{ID: op.ID, Digest: requestDigest}
	}
	return op, false, nil
}

func (r *MemoryRepository) GetOperation(_ context.Context, operationID string) (media.MediaOperation, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	op, ok := r.ops[operationID]
	if !ok {
		return media.MediaOperation{}, media.ErrNotFound
	}
	return op, nil
}

func (r *MemoryRepository) ClaimOperation(_ context.Context, _ string, now, _ time.Time) (media.MediaOperation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for id, op := range r.ops {
		if op.Status == media.OpStatusPending {
			op.Status = media.OpStatusRunning
			op.UpdatedAt = now
			r.ops[id] = op
			return op, nil
		}
	}
	return media.MediaOperation{}, media.ErrNotFound
}

func (r *MemoryRepository) CompleteOperation(_ context.Context, operationID, status string, result map[string]any, errCode, errMsg string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	op, ok := r.ops[operationID]
	if !ok {
		return media.ErrNotFound
	}
	op.Status = status
	op.Result = result
	op.ErrorCode = errCode
	op.ErrorMessage = errMsg
	op.UpdatedAt = now
	r.ops[operationID] = op
	return nil
}

func (r *MemoryRepository) PurgeTrashAssets(_ context.Context, assetIDs []string, deletedBefore *time.Time, all bool) ([]string, []string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	idSet := map[string]bool{}
	for _, id := range assetIDs {
		idSet[id] = true
	}
	var keys, purged []string
	for id, a := range r.assets {
		if a.DeletedAt == nil {
			continue
		}
		match := all || idSet[id] || (deletedBefore != nil && !a.DeletedAt.After(*deletedBefore))
		if !match {
			continue
		}
		if a.StorageKey != "" {
			keys = append(keys, a.StorageKey)
		}
		for _, f := range r.formats[id] {
			if f.StorageKey != "" {
				keys = append(keys, f.StorageKey)
			}
		}
		delete(r.formats, id)
		delete(r.assets, id)
		purged = append(purged, id)
	}
	return keys, purged, nil
}

func (r *MemoryRepository) PurgeTrashFolder(_ context.Context, folderID string) ([]string, []string, []string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	target, ok := r.folders[folderID]
	if !ok || target.DeletedAt == nil {
		return nil, nil, nil, media.ErrFolderNotFound
	}
	folderSet := map[string]bool{folderID: true}
	changed := true
	for changed {
		changed = false
		for id, f := range r.folders {
			if !folderSet[id] && f.DeletedAt != nil && folderSet[f.ParentID] {
				folderSet[id] = true
				changed = true
			}
		}
	}
	var keys, purgedAssets, purgedFolders []string
	for id, a := range r.assets {
		if a.DeletedAt != nil && folderSet[a.FolderID] {
			if a.StorageKey != "" {
				keys = append(keys, a.StorageKey)
			}
			for _, f := range r.formats[id] {
				if f.StorageKey != "" {
					keys = append(keys, f.StorageKey)
				}
			}
			delete(r.formats, id)
			delete(r.assets, id)
			purgedAssets = append(purgedAssets, id)
		}
	}
	for id := range folderSet {
		delete(r.folders, id)
		purgedFolders = append(purgedFolders, id)
	}
	return keys, purgedFolders, purgedAssets, nil
}

func containsString(slice []string, target string) bool {
	for _, s := range slice {
		if strings.EqualFold(s, target) {
			return true
		}
	}
	return false
}

func jsonContains(doc, filter map[string]any) bool {
	for k, fv := range filter {
		dv, ok := doc[k]
		if !ok {
			return false
		}
		fb, _ := json.Marshal(fv)
		db, _ := json.Marshal(dv)
		if string(fb) != string(db) {
			return false
		}
	}
	return true
}

func encodeOffsetCursor(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("o:" + strconv.Itoa(offset)))
}

func decodeOffsetCursor(cursor string) int {
	if cursor == "" {
		return 0
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0
	}
	s := strings.TrimPrefix(string(raw), "o:")
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
