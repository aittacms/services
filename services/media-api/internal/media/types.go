package media

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	ErrInvalidArgument       = errors.New("invalid argument")
	ErrValidationFailed      = errors.New("validation failed")
	ErrForbidden             = errors.New("forbidden")
	ErrNotFound              = errors.New("media asset not found")
	ErrFolderNotFound        = errors.New("folder not found")
	ErrFolderCycle           = errors.New("folder move creates cycle")
	ErrFolderNameConflict    = errors.New("folder name conflict")
	ErrFolderNotEmpty        = errors.New("folder is not empty")
	ErrVersionMismatch       = errors.New("resource version mismatch")
	ErrInvalidFile           = errors.New("invalid upload file")
	ErrMediaNotActive        = errors.New("media resource is not active")
	ErrUploadNotFound        = errors.New("upload session not found")
	ErrUploadExpired         = errors.New("upload session expired")
	ErrUploadObjectNotReady  = errors.New("uploaded object is not ready")
	ErrUploadContentMismatch = errors.New("uploaded content mismatch")
	ErrUploadStateConflict   = errors.New("upload state conflict")
	ErrIdempotencyKeyReused  = errors.New("idempotency key reused with different payload")
	ErrStorageUnavailable    = errors.New("storage backend unavailable")
)

const (
	UploadStatusPending   = "PENDING"
	UploadStatusPartial   = "PARTIAL"
	UploadStatusCompleted = "COMPLETED"
	UploadStatusAborted   = "ABORTED"
	UploadStatusExpired   = "EXPIRED"
	UploadStatusFailed    = "FAILED"

	StrategySinglePut = "single_put"
	StrategyMultipart = "multipart"

	FormatStatusProcessing = "PROCESSING"
	FormatStatusReady      = "READY"
	FormatStatusFailed     = "FAILED"
	FormatStatusSkipped    = "SKIPPED"

	OpKindPurgeAsset  = "PURGE_ASSET"
	OpKindPurgeFolder = "PURGE_FOLDER"
	OpKindTrashPurge  = "TRASH_PURGE"

	OpStatusPending   = "PENDING"
	OpStatusRunning   = "RUNNING"
	OpStatusSucceeded = "SUCCEEDED"
	OpStatusFailed    = "FAILED"
)

type Principal struct {
	Owner        string `json:"owner,omitempty"`
	Actor        string `json:"actor,omitempty"`
	WorkspaceID  string `json:"workspaceId,omitempty"`
	TenantID     string `json:"tenantId,omitempty"`
	BusinessType string `json:"businessType,omitempty"`
	BusinessID   string `json:"businessId,omitempty"`
}

func (p Principal) EffectiveActor() string {
	if p.Actor != "" {
		return p.Actor
	}
	if p.Owner != "" {
		return p.Owner
	}
	return "system:media-api"
}

type FocalPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type Capabilities struct {
	Provider                string                  `json:"provider"`
	BaseURL                 string                  `json:"baseURL"`
	MaxFileSizeBytes        int64                   `json:"maxFileSizeBytes"`
	CredentialTTLSeconds    int64                   `json:"credentialTTLSeconds"`
	MultipartThresholdBytes int64                   `json:"multipartThresholdBytes"`
	MultipartPartSizeBytes  int64                   `json:"multipartPartSizeBytes"`
	MinPartSizeBytes        int64                   `json:"minPartSizeBytes"`
	AllowedMIMETypes        []string                `json:"allowedMimeTypes"`
	BlockedMIMETypes        []string                `json:"blockedMimeTypes"`
	AllowedExtensions       []string                `json:"allowedExtensions"`
	BlockedExtensions       []string                `json:"blockedExtensions"`
	SecurityWarnings        []string                `json:"securityWarnings"`
	Formats                 []FormatPolicyInfo      `json:"formats"`
	CustomFields            CustomFieldsPolicyInfo  `json:"customFields"`
}

type FormatPolicyInfo struct {
	Name    string `json:"name"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Fit     string `json:"fit"`
	Quality int    `json:"quality"`
	Output  string `json:"output"`
}

type CustomFieldsPolicyInfo struct {
	Strict      bool                    `json:"strict"`
	Definitions []CustomFieldDefinition `json:"definitions"`
}

type CustomFieldDefinition struct {
	Name      string   `json:"name"`
	Label     string   `json:"label"`
	Type      string   `json:"type"`
	Required  bool     `json:"required"`
	MaxLength int      `json:"maxLength,omitempty"`
	Values    []string `json:"values,omitempty"`
}

type CreateUploadItemInput struct {
	ClientID       string         `json:"clientId,omitempty"`
	FileName       string         `json:"fileName"`
	MimeType       string         `json:"mimeType"`
	SizeBytes      int64          `json:"sizeBytes"`
	ChecksumSHA256 string         `json:"checksumSha256,omitempty"`
	Visibility     string         `json:"visibility,omitempty"`
	FolderID       string         `json:"folderId,omitempty"`
	DisplayName    string         `json:"displayName,omitempty"`
	Alt            string         `json:"alt,omitempty"`
	Caption        string         `json:"caption,omitempty"`
	FocalPoint     *FocalPoint    `json:"focalPoint,omitempty"`
	Tags           []string       `json:"tags,omitempty"`
	CustomFields   map[string]any `json:"customFields,omitempty"`
	Multipart      bool           `json:"multipart,omitempty"`
}

type CreateUploadsRequest struct {
	FolderID     string                  `json:"folderId,omitempty"`
	Visibility   string                  `json:"visibility,omitempty"`
	Tags         []string                `json:"tags,omitempty"`
	CustomFields map[string]any          `json:"customFields,omitempty"`
	Items        []CreateUploadItemInput `json:"items"`
}

type SignUploadPartsRequest struct {
	ItemID      string `json:"itemId"`
	PartNumbers []int  `json:"partNumbers"`
}

type SignUploadPartsResponse struct {
	UploadID  string               `json:"uploadId"`
	ItemID    string               `json:"itemId"`
	ExpiresAt time.Time            `json:"expiresAt"`
	Parts     []UploadPartTransfer `json:"parts"`
}

type CompletedPartInput struct {
	PartNumber int    `json:"partNumber"`
	ETag       string `json:"etag"`
}

type CompleteUploadItemInput struct {
	ItemID       string               `json:"itemId"`
	Parts        []CompletedPartInput `json:"parts,omitempty"`
	FolderID     *string              `json:"folderId,omitempty"`
	DisplayName  *string              `json:"displayName,omitempty"`
	Alt          *string              `json:"alt,omitempty"`
	Caption      *string              `json:"caption,omitempty"`
	FocalPoint   *FocalPoint          `json:"focalPoint,omitempty"`
	Tags         []string             `json:"tags,omitempty"`
	HasTags      bool                 `json:"-"`
	CustomFields map[string]any       `json:"customFields,omitempty"`
}

type CompleteUploadsRequest struct {
	Items []CompleteUploadItemInput `json:"items,omitempty"`
}

type UploadSummary struct {
	Total     int `json:"total"`
	Completed int `json:"completed"`
	Pending   int `json:"pending"`
	Failed    int `json:"failed"`
	Aborted   int `json:"aborted"`
	Expired   int `json:"expired"`
}

type ItemError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

type UploadPartTransfer struct {
	PartNumber  int               `json:"partNumber"`
	OffsetBytes int64             `json:"offsetBytes"`
	SizeBytes   int64             `json:"sizeBytes"`
	Method      string            `json:"method"`
	Path        string            `json:"path"`
	URL         string            `json:"url"`
	Headers     map[string]string `json:"headers"`
}

type UploadTransfer struct {
	Method        string               `json:"method,omitempty"`
	Path          string               `json:"path,omitempty"`
	URL           string               `json:"url,omitempty"`
	Headers       map[string]string    `json:"headers,omitempty"`
	PartSizeBytes int64                `json:"partSizeBytes,omitempty"`
	PartCount     int                  `json:"partCount,omitempty"`
	Parts         []UploadPartTransfer `json:"parts,omitempty"`
}

type UploadOrderItem struct {
	ItemID     string          `json:"itemId"`
	ClientID   string          `json:"clientId,omitempty"`
	Status     string          `json:"status"`
	Strategy   string          `json:"strategy"`
	Visibility string          `json:"visibility"`
	ObjectKey  string          `json:"objectKey"`
	MimeType   string          `json:"mimeType"`
	SizeBytes  int64           `json:"sizeBytes"`
	ExpiresAt  time.Time       `json:"expiresAt"`
	Upload     *UploadTransfer `json:"upload,omitempty"`
	AssetID    string          `json:"assetId,omitempty"`
	Asset      *MediaAsset     `json:"asset,omitempty"`
	Error      *ItemError      `json:"error,omitempty"`
}

type UploadOrder struct {
	UploadID  string            `json:"uploadId"`
	Status    string            `json:"status"`
	Provider  string            `json:"provider"`
	BaseURL   string            `json:"baseURL"`
	ExpiresAt time.Time         `json:"expiresAt"`
	Summary   UploadSummary     `json:"summary"`
	Items     []UploadOrderItem `json:"items"`
	CreatedAt time.Time         `json:"createdAt"`
	UpdatedAt time.Time         `json:"updatedAt"`
}

type MediaFormat struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	StorageKey   string `json:"-"`
	MIMEType     string `json:"mimeType,omitempty"`
	Ext          string `json:"ext,omitempty"`
	ByteSize     int64  `json:"byteSize,omitempty"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	URL          string `json:"url,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
}

type MediaAsset struct {
	ID               string                 `json:"id"`
	Owner            string                 `json:"owner,omitempty"`
	FolderID         string                 `json:"folderId,omitempty"`
	Provider         string                 `json:"provider"`
	Visibility       string                 `json:"visibility"`
	StorageKey       string                 `json:"storageKey"`
	OriginalFilename string                 `json:"originalFilename"`
	DisplayName      string                 `json:"displayName"`
	Alt              string                 `json:"alt,omitempty"`
	Caption          string                 `json:"caption,omitempty"`
	MediaType        string                 `json:"mediaType"`
	MIMEType         string                 `json:"mimeType"`
	Ext              string                 `json:"ext"`
	ByteSize         int64                  `json:"byteSize"`
	ETag             string                 `json:"etag,omitempty"`
	ChecksumSHA256   string                 `json:"checksumSha256,omitempty"`
	Width            int                    `json:"width,omitempty"`
	Height           int                    `json:"height,omitempty"`
	DurationMs       int64                  `json:"durationMs,omitempty"`
	FocalPoint       FocalPoint             `json:"focalPoint"`
	Tags             []string               `json:"tags"`
	CustomFields     map[string]any         `json:"customFields"`
	URL              string                 `json:"url"`
	Status           string                 `json:"status"`
	Version          int64                  `json:"version"`
	Formats          map[string]MediaFormat `json:"formats"`
	CreatedAt        time.Time              `json:"createdAt"`
	UpdatedAt        time.Time              `json:"updatedAt"`
	DeletedAt        *time.Time             `json:"deletedAt,omitempty"`
}

type SignedURLResponse struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type ListAssetsRequest struct {
	FolderID       string         `json:"folderId,omitempty"`
	RootOnly       bool           `json:"rootOnly,omitempty"`
	MediaType      string         `json:"mediaType,omitempty"`
	MIMEType       string         `json:"mimeType,omitempty"`
	Tag            string         `json:"tag,omitempty"`
	Visibility     string         `json:"visibility,omitempty"`
	ChecksumSHA256 string         `json:"checksumSha256,omitempty"`
	Query          string         `json:"query,omitempty"`
	CustomFilter   map[string]any `json:"customFilter,omitempty"`
	SortBy         string         `json:"sortBy,omitempty"`
	SortOrder      string         `json:"sortOrder,omitempty"`
	Cursor         string         `json:"cursor,omitempty"`
	Limit          int            `json:"limit,omitempty"`
}

type ListAssetsResponse struct {
	Items      []MediaAsset `json:"items"`
	NextCursor string       `json:"nextCursor,omitempty"`
	HasMore    bool         `json:"hasMore"`
}

type UpdateAssetRequest struct {
	IfMatch      *int64         `json:"-"`
	DisplayName  *string        `json:"displayName,omitempty"`
	Alt          *string        `json:"alt,omitempty"`
	Caption      *string        `json:"caption,omitempty"`
	FolderID     *string        `json:"folderId,omitempty"`
	FocalPoint   *FocalPoint    `json:"focalPoint,omitempty"`
	Tags         []string       `json:"tags,omitempty"`
	HasTags      bool           `json:"-"`
	CustomFields map[string]any `json:"customFields,omitempty"`
}

type MediaFolder struct {
	ID        string     `json:"id"`
	Owner     string     `json:"owner,omitempty"`
	ParentID  string     `json:"parentId,omitempty"`
	Name      string     `json:"name"`
	Path      string     `json:"path"`
	Version   int64      `json:"version"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
	DeletedAt *time.Time `json:"deletedAt,omitempty"`
}

type FolderTreeNode struct {
	MediaFolder
	Children []FolderTreeNode `json:"children"`
}

type CreateFolderRequest struct {
	Name     string `json:"name"`
	ParentID string `json:"parentId,omitempty"`
}

type ListFoldersRequest struct {
	ParentID string `json:"parentId,omitempty"`
	RootOnly bool   `json:"rootOnly,omitempty"`
	Query    string `json:"query,omitempty"`
	Cursor   string `json:"cursor,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

type ListFoldersResponse struct {
	Items      []MediaFolder `json:"items"`
	NextCursor string        `json:"nextCursor,omitempty"`
	HasMore    bool          `json:"hasMore"`
}

type UpdateFolderRequest struct {
	IfMatch  *int64  `json:"-"`
	Name     *string `json:"name,omitempty"`
	ParentID *string `json:"parentId,omitempty"`
}

type RestoreAssetRequest struct {
	TargetFolderID *string `json:"targetFolderId,omitempty"`
}

type RestoreFolderRequest struct {
	TargetParentID *string `json:"targetParentId,omitempty"`
}

type CreateTrashPurgeRequest struct {
	Scope         string     `json:"scope"`
	AssetIDs      []string   `json:"assetIds,omitempty"`
	FolderIDs     []string   `json:"folderIds,omitempty"`
	DeletedBefore *time.Time `json:"deletedBefore,omitempty"`
}

type MediaOperation struct {
	ID           string         `json:"operationId"`
	Kind         string         `json:"kind"`
	Status       string         `json:"status"`
	Payload      map[string]any `json:"payload,omitempty"`
	Result       map[string]any `json:"result,omitempty"`
	ErrorCode    string         `json:"errorCode,omitempty"`
	ErrorMessage string         `json:"errorMessage,omitempty"`
	CreatedAt    time.Time      `json:"createdAt"`
	UpdatedAt    time.Time      `json:"updatedAt"`
}

// Persistence DTOs used between media.Service / formatworker / repository.
type UploadSessionRecord struct {
	ID                 string
	Owner              string
	Status             string
	Provider           string
	TotalCount         int
	CompletedCount     int
	FailedCount        int
	IdempotencyKeyHash string
	RequestDigest      string
	ContextJSON        map[string]any
	ExpiresAt          time.Time
	CreatedBy          string
	UpdatedBy          string
	CreatedAt          time.Time
	UpdatedAt          time.Time
	Items              []UploadItemRecord
}

type UploadItemRecord struct {
	ID               string
	Owner            string
	UploadID         string
	ItemIndex        int
	ClientID         string
	Status           string
	Provider         string
	Strategy         string
	Visibility       string
	StorageKey       string
	ProviderUploadID string
	PartSizeBytes    int64
	PartCount        int
	OriginalFilename string
	DeclaredMIME     string
	DeclaredSize     int64
	DeclaredSHA256   string
	FolderID         string
	DisplayName      string
	Alt              string
	Caption          string
	FocalX           float64
	FocalY           float64
	Tags             []string
	CustomFields     map[string]any
	AssetID          string
	ErrorCode        string
	ErrorMessage     string
	ExpiresAt        time.Time
	CreatedBy        string
	UpdatedBy        string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type FormatJobRecord struct {
	ID            string
	AssetID       string
	Owner         string
	Name          string
	Status        string
	Visibility    string
	SourceKey     string
	SourceSHA256  string
	SourceSize    int64
	FocalX        float64
	FocalY        float64
	OutputKey     string
	OutputMIME    string
	OutputExt     string
	PolicyVersion int64
	Attempts      int
}

type FormatJobSpec struct {
	ID            string
	Name          string
	Status        string
	PolicyVersion int64
}

type FormatCompletion struct {
	StorageKey     string
	MIMEType       string
	Ext            string
	ByteSize       int64
	Width          int
	Height         int
	SourceWidth    int
	SourceHeight   int
	SourceSHA256   string
}

type Repository interface {
	Ping(ctx context.Context) error

	// Upload order persistence
	CreateUploadOrder(ctx context.Context, session UploadSessionRecord, items []UploadItemRecord) (UploadSessionRecord, bool, error)
	GetUploadOrder(ctx context.Context, uploadID string) (UploadSessionRecord, error)
	CompleteUploadItem(ctx context.Context, uploadID, itemID string, asset MediaAsset, formats []FormatJobSpec, actor string, now time.Time) (MediaAsset, error)
	FailUploadItem(ctx context.Context, uploadID, itemID, status, errCode, errMsg, actor string, now time.Time) error
	AbortPendingUploadItems(ctx context.Context, uploadID, actor string, now time.Time) (UploadSessionRecord, error)
	RefreshUploadSessionStatus(ctx context.Context, uploadID, actor string, now time.Time) (UploadSessionRecord, error)
	FindExpiredPendingItems(ctx context.Context, now time.Time, limit int) ([]UploadItemRecord, error)
	MarkUploadItemsExpired(ctx context.Context, itemIDs []string, now time.Time) error

	// Assets
	GetAsset(ctx context.Context, assetID string, includeDeleted bool) (MediaAsset, error)
	ListAssets(ctx context.Context, req ListAssetsRequest, trash bool) (ListAssetsResponse, error)
	UpdateAsset(ctx context.Context, assetID string, req UpdateAssetRequest, resolvedCustomFields map[string]any, resolvedTags []string, requeueFormats []string, actor string, now time.Time) (MediaAsset, error)
	SoftDeleteAsset(ctx context.Context, assetID string, expectedVersion *int64, actor string, now time.Time) error
	RestoreAsset(ctx context.Context, assetID string, targetFolderID *string, actor string, now time.Time) (MediaAsset, error)

	// Folders
	CreateFolder(ctx context.Context, folder MediaFolder, actor string) (MediaFolder, error)
	GetFolder(ctx context.Context, folderID string, includeDeleted bool) (MediaFolder, error)
	ListFolders(ctx context.Context, req ListFoldersRequest, trash bool) (ListFoldersResponse, error)
	ListAllActiveFolders(ctx context.Context) ([]MediaFolder, error)
	UpdateFolder(ctx context.Context, folderID string, req UpdateFolderRequest, actor string, now time.Time) (MediaFolder, error)
	SoftDeleteFolder(ctx context.Context, folderID string, expectedVersion *int64, actor string, now time.Time) error
	RestoreFolder(ctx context.Context, folderID string, targetParentID *string, actor string, now time.Time) (MediaFolder, error)

	// Format worker
	ClaimFormatJob(ctx context.Context, workerID string, now, leaseUntil time.Time) (FormatJobRecord, error)
	CompleteFormatJob(ctx context.Context, job FormatJobRecord, result FormatCompletion, now time.Time) error
	FailFormatJob(ctx context.Context, job FormatJobRecord, errMsg string, now time.Time) error

	// Purge operations
	CreateOperation(ctx context.Context, op MediaOperation, idempotencyKeyHash, requestDigest string, actor string) (MediaOperation, bool, error)
	GetOperation(ctx context.Context, operationID string) (MediaOperation, error)
	ClaimOperation(ctx context.Context, workerID string, now, leaseUntil time.Time) (MediaOperation, error)
	CompleteOperation(ctx context.Context, operationID string, status string, result map[string]any, errCode, errMsg string, now time.Time) error
	PurgeTrashAssets(ctx context.Context, assetIDs []string, deletedBefore *time.Time, all bool) (deletedKeys []string, purgedAssetIDs []string, err error)
	PurgeTrashFolder(ctx context.Context, folderID string) (deletedKeys []string, purgedFolderIDs []string, purgedAssetIDs []string, err error)
}

// FormatRenderer is implemented by formatworker.ImageRenderer.
type FormatRenderer interface {
	Render(ctx context.Context, job FormatJobRecord, writeKey string) (FormatCompletion, error)
}

type FormatPolicy struct {
	Name   string
	Width  int
	Height int
	Fit    string
	Quality int
	Output string
}

type StreamCloser interface {
	io.ReadCloser
}
