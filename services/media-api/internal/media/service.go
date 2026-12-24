package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aittacms/services/services/media-api/internal/config"
	"github.com/aittacms/services/services/media-api/internal/storage"
)

type requestBaseURLKey struct{}

func WithRequestBaseURL(ctx context.Context, baseURL string) context.Context {
	return context.WithValue(ctx, requestBaseURLKey{}, strings.TrimRight(strings.TrimSpace(baseURL), "/"))
}

func RequestBaseURLFromContext(ctx context.Context) string {
	v, _ := ctx.Value(requestBaseURLKey{}).(string)
	return v
}

type Service struct {
	repo   Repository
	driver storage.Driver
	cfg    config.Config
	now    func() time.Time
	newID  func() string
}

func NewService(repo Repository, drv storage.Driver, cfg config.Config) (*Service, error) {
	if repo == nil {
		return nil, errors.New("media repository is required")
	}
	if drv == nil {
		return nil, errors.New("storage driver is required")
	}
	cfg.Normalize()
	return &Service{
		repo:   repo,
		driver: drv,
		cfg:    cfg,
		now:    func() time.Time { return time.Now().UTC() },
		newID:  func() string { id, _ := uuid.NewV7(); return id.String() },
	}, nil
}

func (s *Service) WithClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

func (s *Service) WithIDGen(newID func() string) {
	if newID != nil {
		s.newID = newID
	}
}

func (s *Service) Driver() storage.Driver { return s.driver }
func (s *Service) Repo() Repository       { return s.repo }
func (s *Service) Config() config.Config  { return s.cfg }

func (s *Service) effectiveBaseURL(ctx context.Context) string {
	if base := strings.TrimRight(strings.TrimSpace(s.driver.BaseURL()), "/"); base != "" {
		return base
	}
	return RequestBaseURLFromContext(ctx)
}

func (s *Service) Capabilities(ctx context.Context) Capabilities {
	policies := s.FormatPolicies()
	formats := make([]FormatPolicyInfo, 0, len(policies))
	for _, p := range policies {
		formats = append(formats, FormatPolicyInfo{
			Name:    p.Name,
			Width:   p.Width,
			Height:  p.Height,
			Fit:     p.Fit,
			Quality: p.Quality,
			Output:  p.Output,
		})
	}
	defs := make([]CustomFieldDefinition, 0, len(s.cfg.CustomFields.Definitions))
	for _, d := range s.cfg.CustomFields.Definitions {
		defs = append(defs, CustomFieldDefinition{
			Name:      d.Name,
			Label:     d.Label,
			Type:      d.Type,
			Required:  d.Required,
			MaxLength: d.MaxLength,
			Values:    append([]string(nil), d.Values...),
		})
	}
	return Capabilities{
		Provider:                string(s.driver.Provider()),
		BaseURL:                 s.effectiveBaseURL(ctx),
		MaxFileSizeBytes:        s.cfg.Upload.MaxFileSizeBytes,
		CredentialTTLSeconds:    int64(s.cfg.Upload.CredentialTTL() / time.Second),
		MultipartThresholdBytes: s.cfg.Upload.MultipartThresholdBytes,
		MultipartPartSizeBytes:  s.cfg.Upload.MultipartPartSizeBytes,
		MinPartSizeBytes:        s.cfg.Upload.EffectiveMinPartSize(s.driver.Provider()),
		AllowedMIMETypes:        append([]string(nil), s.cfg.Upload.AllowedMIMETypes...),
		BlockedMIMETypes:        append([]string(nil), s.cfg.Upload.BlockedMIMETypes...),
		AllowedExtensions:       append([]string(nil), s.cfg.Upload.AllowedExtensions...),
		BlockedExtensions:       append([]string(nil), s.cfg.Upload.BlockedExtensions...),
		SecurityWarnings:        s.cfg.Upload.SecurityWarnings(),
		Formats:                 formats,
		CustomFields: CustomFieldsPolicyInfo{
			Strict:      s.cfg.CustomFields.Strict,
			Definitions: defs,
		},
	}
}

func (s *Service) FormatPolicies() map[string]FormatPolicy {
	catalog := s.cfg.Formats.Catalog()
	out := make(map[string]FormatPolicy, len(catalog))
	for name := range catalog {
		width, height, fit, quality := defaultFormatSpec(name)
		output := "png"
		if def, ok := s.cfg.Formats.Definition(name); ok {
			if def.Width > 0 {
				width = def.Width
			}
			if def.Height > 0 {
				height = def.Height
			}
			if def.Fit != "" {
				fit = def.Fit
			}
			if def.Quality > 0 {
				quality = def.Quality
			}
			if def.Output != "" {
				output = strings.ToLower(def.Output)
				if output == "jpg" {
					output = "jpeg"
				}
			}
		}
		out[name] = FormatPolicy{
			Name:    name,
			Width:   width,
			Height:  height,
			Fit:     fit,
			Quality: quality,
			Output:  output,
		}
	}
	return out
}

func defaultFormatSpec(name string) (int, int, string, int) {
	switch name {
	case "thumbnail":
		return 156, 156, "cover", 85
	case "small":
		return 500, 500, "inside", 85
	case "medium":
		return 750, 750, "inside", 85
	case "large":
		return 1000, 1000, "inside", 85
	default:
		return 0, 0, "inside", 85
	}
}

func (s *Service) projectAsset(ctx context.Context, asset MediaAsset) MediaAsset {
	if asset.Visibility == string(storage.VisibilityPrivate) {
		if signed, err := s.driver.SignReadURL(ctx, asset.StorageKey, 15*time.Minute); err == nil {
			asset.URL = signed.URL
		}
	} else {
		if u, err := s.driver.PublicURL(asset.StorageKey); err == nil {
			asset.URL = u
		}
	}
	if asset.Formats == nil {
		asset.Formats = map[string]MediaFormat{}
	}
	for name, f := range asset.Formats {
		if f.Status == FormatStatusReady && f.StorageKey != "" {
			if asset.Visibility == string(storage.VisibilityPrivate) {
				if signed, err := s.driver.SignReadURL(ctx, f.StorageKey, 15*time.Minute); err == nil {
					f.URL = signed.URL
				}
			} else if u, err := s.driver.PublicURL(f.StorageKey); err == nil {
				f.URL = u
			}
		} else {
			f.URL = ""
		}
		asset.Formats[name] = f
	}
	if asset.Tags == nil {
		asset.Tags = []string{}
	}
	if asset.CustomFields == nil {
		asset.CustomFields = map[string]any{}
	}
	return asset
}

func (s *Service) RunUploadGCOnce(ctx context.Context) (bool, error) {
	now := s.now()
	expiredItems, err := s.repo.FindExpiredPendingItems(ctx, now, 32)
	if err != nil {
		return false, err
	}
	if len(expiredItems) == 0 {
		return false, nil
	}
	var keysToDelete []string
	itemIDs := make([]string, 0, len(expiredItems))
	for _, item := range expiredItems {
		if item.Strategy == StrategyMultipart && item.ProviderUploadID != "" {
			_ = s.driver.AbortMultipart(ctx, item.StorageKey, item.ProviderUploadID)
		}
		if item.StorageKey != "" {
			keysToDelete = append(keysToDelete, item.StorageKey)
		}
		itemIDs = append(itemIDs, item.ID)
	}
	if len(keysToDelete) > 0 {
		_ = s.driver.DeleteObjects(ctx, keysToDelete)
	}
	if err := s.repo.MarkUploadItemsExpired(ctx, itemIDs, now); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) RunPurgeOnce(ctx context.Context, workerID string) (bool, error) {
	now := s.now()
	op, err := s.repo.ClaimOperation(ctx, workerID, now, now.Add(30*time.Second))
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	var keys []string
	var purgedAssets []string
	var purgedFolders []string
	var purgeErr error

	switch op.Kind {
	case OpKindPurgeAsset:
		assetID, _ := op.Payload["assetId"].(string)
		keys, purgedAssets, purgeErr = s.repo.PurgeTrashAssets(ctx, []string{assetID}, nil, false)
	case OpKindPurgeFolder:
		folderID, _ := op.Payload["folderId"].(string)
		keys, purgedFolders, purgedAssets, purgeErr = s.repo.PurgeTrashFolder(ctx, folderID)
	case OpKindTrashPurge:
		scope, _ := op.Payload["scope"].(string)
		var assetIDs []string
		if rawIDs, ok := op.Payload["assetIds"].([]any); ok {
			for _, v := range rawIDs {
				if id, ok := v.(string); ok {
					assetIDs = append(assetIDs, id)
				}
			}
		}
		var deletedBefore *time.Time
		if rawBefore, ok := op.Payload["deletedBefore"].(string); ok && rawBefore != "" {
			if parsed, err := time.Parse(time.RFC3339, rawBefore); err == nil {
				deletedBefore = &parsed
			}
		}
		keys, purgedAssets, purgeErr = s.repo.PurgeTrashAssets(ctx, assetIDs, deletedBefore, scope == "ALL")
	default:
		purgeErr = fmt.Errorf("unknown operation kind %q", op.Kind)
	}

	if purgeErr != nil {
		_ = s.repo.CompleteOperation(ctx, op.ID, OpStatusFailed, nil, "COMMON_INTERNAL_ERROR", purgeErr.Error(), s.now())
		return true, nil
	}
	if len(keys) > 0 {
		if delErr := s.driver.DeleteObjects(ctx, keys); delErr != nil {
			_ = s.repo.CompleteOperation(ctx, op.ID, OpStatusFailed, nil, "STORAGE_DELETE_FAILED", delErr.Error(), s.now())
			return true, nil
		}
	}
	result := map[string]any{
		"deletedObjectCount": len(keys),
		"purgedAssetIds":     purgedAssets,
		"purgedFolderIds":    purgedFolders,
	}
	if err := s.repo.CompleteOperation(ctx, op.ID, OpStatusSucceeded, result, "", "", s.now()); err != nil {
		return false, err
	}
	return true, nil
}

func hashKey(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

func digestPayload(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func checkOwnerAccess(principal Principal, resourceOwner string) bool {
	if principal.Owner == "" || resourceOwner == "" {
		return true
	}
	return principal.Owner == resourceOwner
}
