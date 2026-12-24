package media

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

func (s *Service) GetAsset(ctx context.Context, principal Principal, assetID string) (MediaAsset, error) {
	if _, err := uuid.Parse(assetID); err != nil {
		return MediaAsset{}, ErrNotFound
	}
	asset, err := s.repo.GetAsset(ctx, assetID, false)
	if err != nil {
		return MediaAsset{}, err
	}
	if !checkOwnerAccess(principal, asset.Owner) {
		return MediaAsset{}, ErrNotFound
	}
	return s.projectAsset(ctx, asset), nil
}

func (s *Service) ListAssets(ctx context.Context, principal Principal, req ListAssetsRequest) (ListAssetsResponse, error) {
	if req.FolderID != "" {
		if _, err := uuid.Parse(req.FolderID); err != nil {
			return ListAssetsResponse{}, fmt.Errorf("%w: invalid folderId", ErrInvalidArgument)
		}
	}
	if req.ChecksumSHA256 != "" {
		req.ChecksumSHA256 = strings.ToLower(strings.TrimSpace(req.ChecksumSHA256))
		if !sha256HexPattern.MatchString(req.ChecksumSHA256) {
			return ListAssetsResponse{}, fmt.Errorf("%w: checksumSha256 must be 64 hex characters", ErrInvalidArgument)
		}
	}
	if req.Limit <= 0 || req.Limit > 100 {
		if req.Limit <= 0 {
			req.Limit = 20
		} else {
			req.Limit = 100
		}
	}
	resp, err := s.repo.ListAssets(ctx, req, false)
	if err != nil {
		return ListAssetsResponse{}, err
	}
	for i := range resp.Items {
		resp.Items[i] = s.projectAsset(ctx, resp.Items[i])
	}
	return resp, nil
}

func (s *Service) UpdateAsset(ctx context.Context, principal Principal, assetID string, req UpdateAssetRequest) (MediaAsset, error) {
	if _, err := uuid.Parse(assetID); err != nil {
		return MediaAsset{}, ErrNotFound
	}
	existing, err := s.repo.GetAsset(ctx, assetID, false)
	if err != nil {
		return MediaAsset{}, err
	}
	if !checkOwnerAccess(principal, existing.Owner) {
		return MediaAsset{}, ErrNotFound
	}
	if req.FolderID != nil {
		trimmed := strings.TrimSpace(*req.FolderID)
		if trimmed != "" {
			if _, err := uuid.Parse(trimmed); err != nil {
				return MediaAsset{}, fmt.Errorf("%w: invalid folderId", ErrInvalidArgument)
			}
			if _, err := s.repo.GetFolder(ctx, trimmed, false); err != nil {
				return MediaAsset{}, ErrFolderNotFound
			}
		}
		req.FolderID = &trimmed
	}
	if req.FocalPoint != nil {
		if _, err := resolveFocalPoint(req.FocalPoint); err != nil {
			return MediaAsset{}, err
		}
	}

	resolvedTags := existing.Tags
	if req.HasTags {
		resolvedTags, err = NormalizeTags(req.Tags)
		if err != nil {
			return MediaAsset{}, err
		}
	}

	resolvedCustom := existing.CustomFields
	if req.CustomFields != nil {
		merged := mergeAnyMaps(existing.CustomFields, req.CustomFields)
		resolvedCustom, err = ValidateCustomFields(s.cfg.CustomFields, merged, true)
		if err != nil {
			return MediaAsset{}, err
		}
	}

	var requeueFormats []string
	if req.FocalPoint != nil && isRasterImageMIME(existing.MIMEType) {
		if req.FocalPoint.X != existing.FocalPoint.X || req.FocalPoint.Y != existing.FocalPoint.Y {
			for name, policy := range s.FormatPolicies() {
				if policy.Fit == "cover" {
					requeueFormats = append(requeueFormats, name)
				}
			}
		}
	}

	updated, err := s.repo.UpdateAsset(ctx, assetID, req, resolvedCustom, resolvedTags, requeueFormats, principal.EffectiveActor(), s.now())
	if err != nil {
		return MediaAsset{}, err
	}
	return s.projectAsset(ctx, updated), nil
}

func (s *Service) DeleteAsset(ctx context.Context, principal Principal, assetID string, expectedVersion *int64) error {
	if _, err := uuid.Parse(assetID); err != nil {
		return ErrNotFound
	}
	existing, err := s.repo.GetAsset(ctx, assetID, false)
	if err != nil {
		return err
	}
	if !checkOwnerAccess(principal, existing.Owner) {
		return ErrNotFound
	}
	return s.repo.SoftDeleteAsset(ctx, assetID, expectedVersion, principal.EffectiveActor(), s.now())
}

func (s *Service) CreateSignedURL(ctx context.Context, principal Principal, assetID string, ttlSeconds int64) (SignedURLResponse, error) {
	if _, err := uuid.Parse(assetID); err != nil {
		return SignedURLResponse{}, ErrNotFound
	}
	existing, err := s.repo.GetAsset(ctx, assetID, false)
	if err != nil {
		return SignedURLResponse{}, err
	}
	if !checkOwnerAccess(principal, existing.Owner) {
		return SignedURLResponse{}, ErrNotFound
	}
	ttl := 15 * time.Minute
	if ttlSeconds > 0 {
		if ttlSeconds > 86400 {
			ttlSeconds = 86400
		}
		ttl = time.Duration(ttlSeconds) * time.Second
	}
	signed, err := s.driver.SignReadURL(ctx, existing.StorageKey, ttl)
	if err != nil {
		return SignedURLResponse{}, err
	}
	return SignedURLResponse{URL: signed.URL, ExpiresAt: signed.ExpiresAt}, nil
}
