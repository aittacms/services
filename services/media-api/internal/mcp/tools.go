package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/aittacms/services/services/media-api/internal/auth"
	"github.com/aittacms/services/services/media-api/internal/media"
)

func mediaTools() []any {
	emptyObj := map[string]any{"type": "object", "additionalProperties": false}
	return []any{
		map[string]any{
			"name":        "media_get_capabilities",
			"description": "Inspect active storage provider, upload limits, multipart thresholds, allow/block MIME rules, security warnings, image formats, and customFields definitions.",
			"inputSchema": emptyObj,
			"annotations": map[string]any{"readOnlyHint": true},
		},
		map[string]any{
			"name":        "media_create_uploads",
			"description": "Create an upload order (1..100 items) and issue short-lived presigned PUT URLs (or multipart part PUT URLs) for direct data-plane upload.",
			"inputSchema": createUploadsSchema(),
		},
		map[string]any{
			"name":        "media_sign_upload_parts",
			"description": "Re-sign presigned PUT URLs for specific partNumbers of a multipart item inside an active upload order.",
			"inputSchema": signPartsSchema(),
		},
		map[string]any{
			"name":        "media_complete_uploads",
			"description": "Verify uploaded objects (auto-listing and merging multipart parts if needed) and commit MediaAssets. Supports whole-order or partial item completion.",
			"inputSchema": completeUploadsSchema(),
		},
		map[string]any{
			"name":        "media_get_upload",
			"description": "Get the latest UploadOrder status and per-item results.",
			"inputSchema": uploadIDSchema(),
			"annotations": map[string]any{"readOnlyHint": true},
		},
		map[string]any{
			"name":        "media_abort_upload",
			"description": "Abort unfinished items in an UploadOrder (completed items and their assets are preserved).",
			"inputSchema": uploadIDSchema(),
			"annotations": map[string]any{"destructiveHint": true, "idempotentHint": true},
		},
		map[string]any{
			"name":        "media_list_assets",
			"description": "List active MediaAssets with cursor pagination and filters (folderId, tag, checksumSha256, customFilter, query).",
			"inputSchema": listAssetsSchema(),
			"annotations": map[string]any{"readOnlyHint": true},
		},
		map[string]any{
			"name":        "media_get_asset",
			"description": "Get one active MediaAsset by ID.",
			"inputSchema": assetIDSchema(),
			"annotations": map[string]any{"readOnlyHint": true},
		},
		map[string]any{
			"name":        "media_update_asset",
			"description": "Update MediaAsset CMS metadata, folderId, tags, customFields, or focalPoint.",
			"inputSchema": updateAssetSchema(),
		},
		map[string]any{
			"name":        "media_delete_asset",
			"description": "Soft-delete an active MediaAsset into Trash (reversible).",
			"inputSchema": deleteAssetSchema(),
			"annotations": map[string]any{"destructiveHint": true},
		},
		map[string]any{
			"name":        "media_create_signed_url",
			"description": "Issue a short-lived signed read URL for a MediaAsset (required for private visibility assets).",
			"inputSchema": signedURLSchema(),
			"annotations": map[string]any{"readOnlyHint": true},
		},
		map[string]any{
			"name":        "media_list_folders",
			"description": "List active logical Folders.",
			"inputSchema": listFoldersSchema(),
			"annotations": map[string]any{"readOnlyHint": true},
		},
		map[string]any{
			"name":        "media_create_folder",
			"description": "Create a logical Folder.",
			"inputSchema": createFolderSchema(),
		},
		map[string]any{
			"name":        "media_get_folder_tree",
			"description": "Get the full active logical Folder tree.",
			"inputSchema": emptyObj,
			"annotations": map[string]any{"readOnlyHint": true},
		},
		map[string]any{
			"name":        "media_get_folder",
			"description": "Get one logical Folder by ID.",
			"inputSchema": folderIDSchema(),
			"annotations": map[string]any{"readOnlyHint": true},
		},
		map[string]any{
			"name":        "media_update_folder",
			"description": "Rename or move a logical Folder without changing Asset URLs.",
			"inputSchema": updateFolderSchema(),
		},
		map[string]any{
			"name":        "media_delete_folder",
			"description": "Soft-delete an empty logical Folder (non-empty folders fail with FOLDER_NOT_EMPTY).",
			"inputSchema": deleteFolderSchema(),
			"annotations": map[string]any{"destructiveHint": true},
		},
		map[string]any{
			"name":        "media_list_trash_assets",
			"description": "List soft-deleted MediaAssets in Trash.",
			"inputSchema": listAssetsSchema(),
			"annotations": map[string]any{"readOnlyHint": true},
		},
		map[string]any{
			"name":        "media_restore_asset",
			"description": "Restore a soft-deleted MediaAsset from Trash.",
			"inputSchema": restoreAssetSchema(),
		},
		map[string]any{
			"name":        "media_list_trash_folders",
			"description": "List soft-deleted Folders in Trash.",
			"inputSchema": listFoldersSchema(),
			"annotations": map[string]any{"readOnlyHint": true},
		},
		map[string]any{
			"name":        "media_restore_folder",
			"description": "Restore a soft-deleted Folder from Trash.",
			"inputSchema": restoreFolderSchema(),
		},
		map[string]any{
			"name":        "media_get_operation",
			"description": "Read status of an asynchronous Trash purge operation.",
			"inputSchema": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"operationId"}, "properties": map[string]any{"operationId": map[string]any{"type": "string"}}},
			"annotations": map[string]any{"readOnlyHint": true},
		},
	}
}

func callMediaTool(ctx context.Context, svc *media.Service, principal auth.PrincipalContext, params toolCallParams) any {
	mp := principalToMedia(principal)
	switch params.Name {
	case "media_get_capabilities":
		return toolResult("OK", "success", svc.Capabilities(ctx), false)

	case "media_create_uploads":
		if !principal.HasScope("media:write") {
			return toolFailure("AUTH_FORBIDDEN", "无权执行此操作")
		}
		var input struct {
			IdempotencyKey string `json:"idempotencyKey"`
			media.CreateUploadsRequest
		}
		if err := json.Unmarshal(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		order, err := svc.CreateUploads(ctx, mp, input.IdempotencyKey, input.CreateUploadsRequest)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", order, false)

	case "media_sign_upload_parts":
		if !principal.HasScope("media:write") {
			return toolFailure("AUTH_FORBIDDEN", "无权执行此操作")
		}
		var input struct {
			UploadID string `json:"uploadId"`
			media.SignUploadPartsRequest
		}
		if err := json.Unmarshal(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		resp, err := svc.SignUploadParts(ctx, mp, input.UploadID, input.SignUploadPartsRequest)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", resp, false)

	case "media_complete_uploads":
		if !principal.HasScope("media:write") {
			return toolFailure("AUTH_FORBIDDEN", "无权执行此操作")
		}
		var input struct {
			UploadID string                          `json:"uploadId"`
			Items    []media.CompleteUploadItemInput `json:"items"`
		}
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		for i := range input.Items {
			if input.Items[i].Tags != nil {
				input.Items[i].HasTags = true
			}
		}
		order, err := svc.CompleteUploads(ctx, mp, input.UploadID, media.CompleteUploadsRequest{Items: input.Items})
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", order, false)

	case "media_get_upload":
		var input struct {
			UploadID string `json:"uploadId"`
		}
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		order, err := svc.GetUpload(ctx, mp, input.UploadID)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", order, false)

	case "media_abort_upload":
		if !principal.HasScope("media:write") {
			return toolFailure("AUTH_FORBIDDEN", "无权执行此操作")
		}
		var input struct {
			UploadID string `json:"uploadId"`
		}
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		order, err := svc.AbortUpload(ctx, mp, input.UploadID)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", order, false)

	case "media_list_assets":
		var input media.ListAssetsRequest
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		resp, err := svc.ListAssets(ctx, mp, input)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", resp, false)

	case "media_get_asset":
		var input struct {
			AssetID string `json:"assetId"`
		}
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		asset, err := svc.GetAsset(ctx, mp, input.AssetID)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", asset, false)

	case "media_update_asset":
		if !principal.HasScope("media:write") {
			return toolFailure("AUTH_FORBIDDEN", "无权执行此操作")
		}
		var input struct {
			AssetID      string            `json:"assetId"`
			IfMatch      *int64            `json:"ifMatch"`
			DisplayName  *string           `json:"displayName"`
			Alt          *string           `json:"alt"`
			Caption      *string           `json:"caption"`
			FolderID     *string           `json:"folderId"`
			FocalPoint   *media.FocalPoint `json:"focalPoint"`
			Tags         []string          `json:"tags"`
			CustomFields map[string]any    `json:"customFields"`
		}
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		req := media.UpdateAssetRequest{
			IfMatch:      input.IfMatch,
			DisplayName:  input.DisplayName,
			Alt:          input.Alt,
			Caption:      input.Caption,
			FolderID:     input.FolderID,
			FocalPoint:   input.FocalPoint,
			Tags:         input.Tags,
			HasTags:      input.Tags != nil,
			CustomFields: input.CustomFields,
		}
		asset, err := svc.UpdateAsset(ctx, mp, input.AssetID, req)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", asset, false)

	case "media_delete_asset":
		if !principal.HasScope("media:write") {
			return toolFailure("AUTH_FORBIDDEN", "无权执行此操作")
		}
		var input struct {
			AssetID string `json:"assetId"`
			IfMatch *int64 `json:"ifMatch"`
		}
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		if err := svc.DeleteAsset(ctx, mp, input.AssetID, input.IfMatch); err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", map[string]any{"assetId": input.AssetID, "deleted": true, "reversible": true}, false)

	case "media_create_signed_url":
		var input struct {
			AssetID    string `json:"assetId"`
			TTLSeconds int64  `json:"ttlSeconds"`
		}
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		res, err := svc.CreateSignedURL(ctx, mp, input.AssetID, input.TTLSeconds)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", map[string]any{"url": res.URL, "expiresAt": res.ExpiresAt.UTC().Format(time.RFC3339)}, false)

	case "media_list_folders":
		var input media.ListFoldersRequest
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		resp, err := svc.ListFolders(ctx, mp, input)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", resp, false)

	case "media_create_folder":
		if !principal.HasScope("media:write") {
			return toolFailure("AUTH_FORBIDDEN", "无权执行此操作")
		}
		var input media.CreateFolderRequest
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		folder, err := svc.CreateFolder(ctx, mp, input)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", folder, false)

	case "media_get_folder_tree":
		tree, err := svc.GetFolderTree(ctx, mp)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", tree, false)

	case "media_get_folder":
		var input struct {
			FolderID string `json:"folderId"`
		}
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		folder, err := svc.GetFolder(ctx, mp, input.FolderID)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", folder, false)

	case "media_update_folder":
		if !principal.HasScope("media:write") {
			return toolFailure("AUTH_FORBIDDEN", "无权执行此操作")
		}
		var input struct {
			FolderID string  `json:"folderId"`
			IfMatch  *int64  `json:"ifMatch"`
			Name     *string `json:"name"`
			ParentID *string `json:"parentId"`
		}
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		folder, err := svc.UpdateFolder(ctx, mp, input.FolderID, media.UpdateFolderRequest{
			IfMatch:  input.IfMatch,
			Name:     input.Name,
			ParentID: input.ParentID,
		})
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", folder, false)

	case "media_delete_folder":
		if !principal.HasScope("media:write") {
			return toolFailure("AUTH_FORBIDDEN", "无权执行此操作")
		}
		var input struct {
			FolderID string `json:"folderId"`
			IfMatch  *int64 `json:"ifMatch"`
		}
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		if err := svc.DeleteFolder(ctx, mp, input.FolderID, input.IfMatch); err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", map[string]any{"folderId": input.FolderID, "deleted": true, "reversible": true}, false)

	case "media_list_trash_assets":
		var input media.ListAssetsRequest
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		resp, err := svc.ListTrashAssets(ctx, mp, input)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", resp, false)

	case "media_restore_asset":
		if !principal.HasScope("media:write") {
			return toolFailure("AUTH_FORBIDDEN", "无权执行此操作")
		}
		var input struct {
			AssetID        string  `json:"assetId"`
			TargetFolderID *string `json:"targetFolderId"`
		}
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		asset, err := svc.RestoreAsset(ctx, mp, input.AssetID, media.RestoreAssetRequest{TargetFolderID: input.TargetFolderID})
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", asset, false)

	case "media_list_trash_folders":
		var input media.ListFoldersRequest
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		resp, err := svc.ListTrashFolders(ctx, mp, input)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", resp, false)

	case "media_restore_folder":
		if !principal.HasScope("media:write") {
			return toolFailure("AUTH_FORBIDDEN", "无权执行此操作")
		}
		var input struct {
			FolderID       string  `json:"folderId"`
			TargetParentID *string `json:"targetParentId"`
		}
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		folder, err := svc.RestoreFolder(ctx, mp, input.FolderID, media.RestoreFolderRequest{TargetParentID: input.TargetParentID})
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", folder, false)

	case "media_get_operation":
		var input struct {
			OperationID string `json:"operationId"`
		}
		if err := decodeStrict(params.Arguments, &input); err != nil {
			return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
		}
		op, err := svc.GetOperation(ctx, mp, input.OperationID)
		if err != nil {
			return mapMediaError(err)
		}
		return toolResult("OK", "success", op, false)

	default:
		return toolFailure("MCP_CAPABILITY_NOT_AVAILABLE", "能力不可用")
	}
}

func mapMediaError(err error) any {
	switch {
	case errors.Is(err, media.ErrInvalidArgument):
		return toolFailure("COMMON_INVALID_ARGUMENT", err.Error())
	case errors.Is(err, media.ErrValidationFailed):
		return toolFailure("COMMON_VALIDATION_FAILED", err.Error())
	case errors.Is(err, media.ErrInvalidFile):
		return toolFailure("INVALID_FILE", err.Error())
	case errors.Is(err, media.ErrNotFound):
		return toolFailure("MEDIA_NOT_FOUND", "媒体记录不存在")
	case errors.Is(err, media.ErrFolderNotFound):
		return toolFailure("FOLDER_NOT_FOUND", "目录不存在")
	case errors.Is(err, media.ErrFolderCycle):
		return toolFailure("FOLDER_CYCLE", "目录移动会形成循环")
	case errors.Is(err, media.ErrFolderNameConflict):
		return toolFailure("FOLDER_NAME_CONFLICT", "同级目录名称冲突")
	case errors.Is(err, media.ErrFolderNotEmpty):
		return toolFailure("FOLDER_NOT_EMPTY", "目录非空")
	case errors.Is(err, media.ErrVersionMismatch):
		return toolFailure("COMMON_VERSION_MISMATCH", "资源版本不匹配")
	case errors.Is(err, media.ErrUploadNotFound):
		return toolFailure("UPLOAD_NOT_FOUND", "上传会话不存在")
	case errors.Is(err, media.ErrUploadExpired):
		return toolFailure("UPLOAD_EXPIRED", "上传会话已过期")
	case errors.Is(err, media.ErrUploadStateConflict):
		return toolFailure("UPLOAD_STATE_CONFLICT", "上传会话当前状态不允许此操作")
	case errors.Is(err, media.ErrIdempotencyKeyReused):
		return toolFailure("IDEMPOTENCY_KEY_REUSED", "幂等键已绑定不同请求")
	default:
		return toolFailure("COMMON_INTERNAL_ERROR", err.Error())
	}
}

func focalPointSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"x": map[string]any{"type": "number", "minimum": 0, "maximum": 1},
			"y": map[string]any{"type": "number", "minimum": 0, "maximum": 1},
		},
	}
}

func createUploadsSchema() map[string]any {
	itemProps := map[string]any{
		"clientId":       map[string]any{"type": "string"},
		"fileName":       map[string]any{"type": "string"},
		"mimeType":       map[string]any{"type": "string"},
		"sizeBytes":      map[string]any{"type": "integer", "minimum": 1},
		"checksumSha256": map[string]any{"type": "string"},
		"visibility":     map[string]any{"type": "string", "enum": []string{"public", "private"}},
		"folderId":       map[string]any{"type": "string"},
		"displayName":    map[string]any{"type": "string"},
		"alt":            map[string]any{"type": "string"},
		"caption":        map[string]any{"type": "string"},
		"focalPoint":     focalPointSchema(),
		"tags":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"customFields":   map[string]any{"type": "object"},
		"multipart":      map[string]any{"type": "boolean"},
	}
	return map[string]any{
		"type": "object",
		"required": []string{
			"items",
		},
		"properties": map[string]any{
			"idempotencyKey": map[string]any{"type": "string"},
			"folderId":       map[string]any{"type": "string"},
			"visibility":     map[string]any{"type": "string", "enum": []string{"public", "private"}},
			"tags":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"customFields":   map[string]any{"type": "object"},
			"items": map[string]any{
				"type":     "array",
				"minItems": 1,
				"maxItems": 100,
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"fileName", "mimeType", "sizeBytes"},
					"properties":           itemProps,
				},
			},
		},
	}
}

func signPartsSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"uploadId", "itemId", "partNumbers"},
		"properties": map[string]any{
			"uploadId":    map[string]any{"type": "string"},
			"itemId":      map[string]any{"type": "string"},
			"partNumbers": map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "integer", "minimum": 1}},
		},
	}
}

func completeUploadsSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"uploadId"},
		"properties": map[string]any{
			"uploadId": map[string]any{"type": "string"},
			"items": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"itemId"},
					"properties": map[string]any{
						"itemId": map[string]any{"type": "string"},
						"parts": map[string]any{
							"type": "array",
							"items": map[string]any{
								"type":                 "object",
								"additionalProperties": false,
								"required":             []string{"partNumber", "etag"},
								"properties": map[string]any{
									"partNumber": map[string]any{"type": "integer", "minimum": 1},
									"etag":       map[string]any{"type": "string"},
								},
							},
						},
						"folderId":     map[string]any{"type": "string"},
						"displayName":  map[string]any{"type": "string"},
						"alt":          map[string]any{"type": "string"},
						"caption":      map[string]any{"type": "string"},
						"focalPoint":   focalPointSchema(),
						"tags":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"customFields": map[string]any{"type": "object"},
					},
				},
			},
		},
	}
}

func uploadIDSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"uploadId"},
		"properties":           map[string]any{"uploadId": map[string]any{"type": "string"}},
	}
}

func assetIDSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"assetId"},
		"properties":           map[string]any{"assetId": map[string]any{"type": "string"}},
	}
}

func listAssetsSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"folderId":       map[string]any{"type": "string"},
			"rootOnly":       map[string]any{"type": "boolean"},
			"mediaType":      map[string]any{"type": "string"},
			"mimeType":       map[string]any{"type": "string"},
			"tag":            map[string]any{"type": "string"},
			"visibility":     map[string]any{"type": "string"},
			"checksumSha256": map[string]any{"type": "string"},
			"query":          map[string]any{"type": "string"},
			"customFilter":   map[string]any{"type": "object"},
			"sortBy":         map[string]any{"type": "string"},
			"sortOrder":      map[string]any{"type": "string"},
			"cursor":         map[string]any{"type": "string"},
			"limit":          map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
		},
	}
}

func updateAssetSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"assetId"},
		"properties": map[string]any{
			"assetId":      map[string]any{"type": "string"},
			"ifMatch":      map[string]any{"type": "integer"},
			"displayName":  map[string]any{"type": "string"},
			"alt":          map[string]any{"type": "string"},
			"caption":      map[string]any{"type": "string"},
			"folderId":     map[string]any{"type": "string"},
			"focalPoint":   focalPointSchema(),
			"tags":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"customFields": map[string]any{"type": "object"},
		},
	}
}

func deleteAssetSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"assetId"},
		"properties": map[string]any{
			"assetId": map[string]any{"type": "string"},
			"ifMatch": map[string]any{"type": "integer"},
		},
	}
}

func signedURLSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"assetId"},
		"properties": map[string]any{
			"assetId":    map[string]any{"type": "string"},
			"ttlSeconds": map[string]any{"type": "integer", "minimum": 1, "maximum": 86400},
		},
	}
}

func folderIDSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"folderId"},
		"properties":           map[string]any{"folderId": map[string]any{"type": "string"}},
	}
}

func listFoldersSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"parentId": map[string]any{"type": "string"},
			"rootOnly": map[string]any{"type": "boolean"},
			"query":    map[string]any{"type": "string"},
			"cursor":   map[string]any{"type": "string"},
			"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
		},
	}
}

func createFolderSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"name"},
		"properties": map[string]any{
			"name":     map[string]any{"type": "string"},
			"parentId": map[string]any{"type": "string"},
		},
	}
}

func updateFolderSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"folderId"},
		"properties": map[string]any{
			"folderId": map[string]any{"type": "string"},
			"ifMatch":  map[string]any{"type": "integer"},
			"name":     map[string]any{"type": "string"},
			"parentId": map[string]any{"type": "string"},
		},
	}
}

func deleteFolderSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"folderId"},
		"properties": map[string]any{
			"folderId": map[string]any{"type": "string"},
			"ifMatch":  map[string]any{"type": "integer"},
		},
	}
}

func restoreAssetSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"assetId"},
		"properties": map[string]any{
			"assetId":        map[string]any{"type": "string"},
			"targetFolderId": map[string]any{"type": "string"},
		},
	}
}

func restoreFolderSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"folderId"},
		"properties": map[string]any{
			"folderId":       map[string]any{"type": "string"},
			"targetParentId": map[string]any{"type": "string"},
		},
	}
}
