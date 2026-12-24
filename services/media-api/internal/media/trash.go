package media

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

func (s *Service) ListTrashAssets(ctx context.Context, _ Principal, req ListAssetsRequest) (ListAssetsResponse, error) {
	if req.Limit <= 0 {
		req.Limit = 20
	} else if req.Limit > 100 {
		req.Limit = 100
	}
	resp, err := s.repo.ListAssets(ctx, req, true)
	if err != nil {
		return ListAssetsResponse{}, err
	}
	for i := range resp.Items {
		resp.Items[i] = s.projectAsset(ctx, resp.Items[i])
	}
	return resp, nil
}

func (s *Service) GetTrashAsset(ctx context.Context, principal Principal, assetID string) (MediaAsset, error) {
	if _, err := uuid.Parse(assetID); err != nil {
		return MediaAsset{}, ErrNotFound
	}
	asset, err := s.repo.GetAsset(ctx, assetID, true)
	if err != nil || asset.DeletedAt == nil {
		return MediaAsset{}, ErrNotFound
	}
	if !checkOwnerAccess(principal, asset.Owner) {
		return MediaAsset{}, ErrNotFound
	}
	return s.projectAsset(ctx, asset), nil
}

func (s *Service) RestoreAsset(ctx context.Context, principal Principal, assetID string, req RestoreAssetRequest) (MediaAsset, error) {
	if _, err := uuid.Parse(assetID); err != nil {
		return MediaAsset{}, ErrNotFound
	}
	existing, err := s.repo.GetAsset(ctx, assetID, true)
	if err != nil || existing.DeletedAt == nil {
		return MediaAsset{}, ErrNotFound
	}
	if !checkOwnerAccess(principal, existing.Owner) {
		return MediaAsset{}, ErrNotFound
	}
	var targetFolderID *string
	if req.TargetFolderID != nil {
		trimmed := strings.TrimSpace(*req.TargetFolderID)
		if trimmed != "" {
			if _, err := uuid.Parse(trimmed); err != nil {
				return MediaAsset{}, fmt.Errorf("%w: invalid targetFolderId", ErrInvalidArgument)
			}
			if _, err := s.repo.GetFolder(ctx, trimmed, false); err != nil {
				return MediaAsset{}, ErrFolderNotFound
			}
		}
		targetFolderID = &trimmed
	} else if existing.FolderID != "" {
		if _, err := s.repo.GetFolder(ctx, existing.FolderID, false); err != nil {
			return MediaAsset{}, ErrFolderNotFound
		}
	}
	restored, err := s.repo.RestoreAsset(ctx, assetID, targetFolderID, principal.EffectiveActor(), s.now())
	if err != nil {
		return MediaAsset{}, err
	}
	return s.projectAsset(ctx, restored), nil
}

func (s *Service) ListTrashFolders(ctx context.Context, _ Principal, req ListFoldersRequest) (ListFoldersResponse, error) {
	if req.Limit <= 0 {
		req.Limit = 50
	} else if req.Limit > 100 {
		req.Limit = 100
	}
	return s.repo.ListFolders(ctx, req, true)
}

func (s *Service) GetTrashFolder(ctx context.Context, principal Principal, folderID string) (MediaFolder, error) {
	if _, err := uuid.Parse(folderID); err != nil {
		return MediaFolder{}, ErrFolderNotFound
	}
	folder, err := s.repo.GetFolder(ctx, folderID, true)
	if err != nil || folder.DeletedAt == nil {
		return MediaFolder{}, ErrFolderNotFound
	}
	if !checkOwnerAccess(principal, folder.Owner) {
		return MediaFolder{}, ErrFolderNotFound
	}
	return folder, nil
}

func (s *Service) RestoreFolder(ctx context.Context, principal Principal, folderID string, req RestoreFolderRequest) (MediaFolder, error) {
	if _, err := uuid.Parse(folderID); err != nil {
		return MediaFolder{}, ErrFolderNotFound
	}
	existing, err := s.repo.GetFolder(ctx, folderID, true)
	if err != nil || existing.DeletedAt == nil {
		return MediaFolder{}, ErrFolderNotFound
	}
	if !checkOwnerAccess(principal, existing.Owner) {
		return MediaFolder{}, ErrFolderNotFound
	}
	var targetParentID *string
	if req.TargetParentID != nil {
		trimmed := strings.TrimSpace(*req.TargetParentID)
		if trimmed != "" {
			if _, err := uuid.Parse(trimmed); err != nil {
				return MediaFolder{}, fmt.Errorf("%w: invalid targetParentId", ErrInvalidArgument)
			}
			if _, err := s.repo.GetFolder(ctx, trimmed, false); err != nil {
				return MediaFolder{}, ErrFolderNotFound
			}
		}
		targetParentID = &trimmed
	} else if existing.ParentID != "" {
		if _, err := s.repo.GetFolder(ctx, existing.ParentID, false); err != nil {
			return MediaFolder{}, ErrFolderNotFound
		}
	}
	return s.repo.RestoreFolder(ctx, folderID, targetParentID, principal.EffectiveActor(), s.now())
}

func (s *Service) PurgeTrashAsset(ctx context.Context, principal Principal, assetID, idempotencyKey string) (MediaOperation, error) {
	if _, err := uuid.Parse(assetID); err != nil {
		return MediaOperation{}, ErrNotFound
	}
	existing, err := s.repo.GetAsset(ctx, assetID, true)
	if err != nil || existing.DeletedAt == nil {
		return MediaOperation{}, ErrNotFound
	}
	if !checkOwnerAccess(principal, existing.Owner) {
		return MediaOperation{}, ErrNotFound
	}
	return s.enqueueOperation(ctx, principal, OpKindPurgeAsset, map[string]any{"assetId": assetID}, idempotencyKey)
}

func (s *Service) PurgeTrashFolder(ctx context.Context, principal Principal, folderID, idempotencyKey string) (MediaOperation, error) {
	if _, err := uuid.Parse(folderID); err != nil {
		return MediaOperation{}, ErrFolderNotFound
	}
	existing, err := s.repo.GetFolder(ctx, folderID, true)
	if err != nil || existing.DeletedAt == nil {
		return MediaOperation{}, ErrFolderNotFound
	}
	if !checkOwnerAccess(principal, existing.Owner) {
		return MediaOperation{}, ErrFolderNotFound
	}
	return s.enqueueOperation(ctx, principal, OpKindPurgeFolder, map[string]any{"folderId": folderID}, idempotencyKey)
}

func (s *Service) CreateTrashPurge(ctx context.Context, principal Principal, idempotencyKey string, req CreateTrashPurgeRequest) (MediaOperation, error) {
	scope := strings.ToUpper(strings.TrimSpace(req.Scope))
	switch scope {
	case "SELECTED":
		if len(req.AssetIDs) == 0 {
			return MediaOperation{}, fmt.Errorf("%w: assetIds required for SELECTED scope", ErrInvalidArgument)
		}
		for _, id := range req.AssetIDs {
			if _, err := uuid.Parse(id); err != nil {
				return MediaOperation{}, fmt.Errorf("%w: invalid assetId %q", ErrInvalidArgument, id)
			}
		}
	case "DELETED_BEFORE":
		if req.DeletedBefore == nil {
			return MediaOperation{}, fmt.Errorf("%w: deletedBefore required for DELETED_BEFORE scope", ErrInvalidArgument)
		}
	case "ALL":
	default:
		return MediaOperation{}, fmt.Errorf("%w: unsupported purge scope %q", ErrInvalidArgument, req.Scope)
	}
	payload := map[string]any{
		"scope":    scope,
		"assetIds": req.AssetIDs,
	}
	if req.DeletedBefore != nil {
		payload["deletedBefore"] = req.DeletedBefore.UTC().Format("2006-01-02T15:04:05Z")
	}
	return s.enqueueOperation(ctx, principal, OpKindTrashPurge, payload, idempotencyKey)
}

func (s *Service) GetOperation(ctx context.Context, principal Principal, operationID string) (MediaOperation, error) {
	if _, err := uuid.Parse(operationID); err != nil {
		return MediaOperation{}, ErrNotFound
	}
	op, err := s.repo.GetOperation(ctx, operationID)
	if err != nil {
		return MediaOperation{}, err
	}
	_ = principal
	return op, nil
}

func (s *Service) enqueueOperation(ctx context.Context, principal Principal, kind string, payload map[string]any, idempotencyKey string) (MediaOperation, error) {
	digest, err := digestPayload(struct {
		Kind    string         `json:"kind"`
		Payload map[string]any `json:"payload"`
	}{Kind: kind, Payload: payload})
	if err != nil {
		return MediaOperation{}, err
	}
	var idemHash string
	if strings.TrimSpace(idempotencyKey) != "" {
		idemHash = hashKey(idempotencyKey)
	}
	now := s.now()
	op := MediaOperation{
		ID:        s.newID(),
		Kind:      kind,
		Status:    OpStatusPending,
		Payload:   payload,
		CreatedAt: now,
		UpdatedAt: now,
	}
	stored, _, err := s.repo.CreateOperation(ctx, op, idemHash, digest, principal.EffectiveActor())
	return stored, err
}
