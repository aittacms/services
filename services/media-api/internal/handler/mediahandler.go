package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aittacms/services/pkg/apikit/apiresponse"
	"github.com/aittacms/services/pkg/apikit/apperror"
	"github.com/zeromicro/go-zero/rest/pathvar"

	"github.com/aittacms/services/services/media-api/internal/auth"
	"github.com/aittacms/services/services/media-api/internal/media"
	"github.com/aittacms/services/services/media-api/internal/svc"
)

func principalFromReq(r *http.Request) media.Principal {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		return media.Principal{}
	}
	return media.Principal{
		Owner:        p.Owner,
		Actor:        p.Actor,
		WorkspaceID:  p.WorkspaceID,
		TenantID:     p.TenantID,
		BusinessType: p.BusinessType,
		BusinessID:   p.BusinessID,
	}
}

func enrichedContext(r *http.Request) context.Context {
	return media.WithRequestBaseURL(r.Context(), requestBaseURL(r))
}

func CreateUploadsHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body media.CreateUploadsRequest
		if err := decodeJSONBody(r, &body, false); err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		ctx := enrichedContext(r)
		order, err := s.Media.CreateUploads(ctx, principalFromReq(r), r.Header.Get("Idempotency-Key"), body)
		if err != nil {
			writeMediaError(ctx, w, err)
			return
		}
		apiresponse.Created(ctx, w, "/v1/media/uploads/"+order.UploadID, order)
	}
}

func SignUploadPartsHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uploadID := pathvar.Vars(r)["uploadId"]
		var body media.SignUploadPartsRequest
		if err := decodeJSONBody(r, &body, false); err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		ctx := enrichedContext(r)
		resp, err := s.Media.SignUploadParts(ctx, principalFromReq(r), uploadID, body)
		if err != nil {
			writeMediaError(ctx, w, err)
			return
		}
		apiresponse.OK(ctx, w, resp)
	}
}

func CompleteUploadsHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uploadID := pathvar.Vars(r)["uploadId"]
		var body struct {
			Items []struct {
				ItemID       string                     `json:"itemId"`
				Parts        []media.CompletedPartInput `json:"parts,omitempty"`
				FolderID     *string                    `json:"folderId,omitempty"`
				DisplayName  *string                    `json:"displayName,omitempty"`
				Alt          *string                    `json:"alt,omitempty"`
				Caption      *string                    `json:"caption,omitempty"`
				FocalPoint   *media.FocalPoint          `json:"focalPoint,omitempty"`
				Tags         []string                   `json:"tags,omitempty"`
				CustomFields map[string]any             `json:"customFields,omitempty"`
			} `json:"items,omitempty"`
		}
		if err := decodeJSONBody(r, &body, true); err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		items := make([]media.CompleteUploadItemInput, len(body.Items))
		for i, it := range body.Items {
			items[i] = media.CompleteUploadItemInput{
				ItemID:       it.ItemID,
				Parts:        it.Parts,
				FolderID:     it.FolderID,
				DisplayName:  it.DisplayName,
				Alt:          it.Alt,
				Caption:      it.Caption,
				FocalPoint:   it.FocalPoint,
				Tags:         it.Tags,
				HasTags:      it.Tags != nil,
				CustomFields: it.CustomFields,
			}
		}
		ctx := enrichedContext(r)
		order, err := s.Media.CompleteUploads(ctx, principalFromReq(r), uploadID, media.CompleteUploadsRequest{Items: items})
		if err != nil {
			writeMediaError(ctx, w, err)
			return
		}
		apiresponse.OK(ctx, w, order)
	}
}

func GetUploadHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uploadID := pathvar.Vars(r)["uploadId"]
		ctx := enrichedContext(r)
		order, err := s.Media.GetUpload(ctx, principalFromReq(r), uploadID)
		if err != nil {
			writeMediaError(ctx, w, err)
			return
		}
		apiresponse.OK(ctx, w, order)
	}
}

func AbortUploadHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uploadID := pathvar.Vars(r)["uploadId"]
		ctx := enrichedContext(r)
		order, err := s.Media.AbortUpload(ctx, principalFromReq(r), uploadID)
		if err != nil {
			writeMediaError(ctx, w, err)
			return
		}
		apiresponse.OK(ctx, w, order)
	}
}

func ListAssetsHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, err := parseListAssetsQuery(r)
		if err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		ctx := enrichedContext(r)
		resp, err := s.Media.ListAssets(ctx, principalFromReq(r), req)
		if err != nil {
			writeMediaError(ctx, w, err)
			return
		}
		apiresponse.OK(ctx, w, resp)
	}
}

func GetAssetHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		assetID := pathvar.Vars(r)["assetId"]
		ctx := enrichedContext(r)
		asset, err := s.Media.GetAsset(ctx, principalFromReq(r), assetID)
		if err != nil {
			writeMediaError(ctx, w, err)
			return
		}
		w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(asset.Version, 10)))
		apiresponse.OK(ctx, w, asset)
	}
}

func UpdateAssetHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		assetID := pathvar.Vars(r)["assetId"]
		ifMatch, ok := parseIfMatchHeader(r.Header.Get("If-Match"))
		if !ok {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		var body struct {
			DisplayName  *string           `json:"displayName"`
			Alt          *string           `json:"alt"`
			Caption      *string           `json:"caption"`
			FolderID     *string           `json:"folderId"`
			FocalPoint   *media.FocalPoint `json:"focalPoint"`
			Tags         []string          `json:"tags"`
			CustomFields map[string]any    `json:"customFields"`
		}
		if err := decodeJSONBody(r, &body, false); err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		req := media.UpdateAssetRequest{
			IfMatch:      ifMatch,
			DisplayName:  body.DisplayName,
			Alt:          body.Alt,
			Caption:      body.Caption,
			FolderID:     body.FolderID,
			FocalPoint:   body.FocalPoint,
			Tags:         body.Tags,
			HasTags:      body.Tags != nil,
			CustomFields: body.CustomFields,
		}
		ctx := enrichedContext(r)
		asset, err := s.Media.UpdateAsset(ctx, principalFromReq(r), assetID, req)
		if err != nil {
			writeMediaError(ctx, w, err)
			return
		}
		w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(asset.Version, 10)))
		apiresponse.OK(ctx, w, asset)
	}
}

func DeleteAssetHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		assetID := pathvar.Vars(r)["assetId"]
		ifMatch, ok := parseIfMatchHeader(r.Header.Get("If-Match"))
		if !ok {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		if err := s.Media.DeleteAsset(r.Context(), principalFromReq(r), assetID, ifMatch); err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		apiresponse.NoContent(r.Context(), w)
	}
}

func CreateSignedURLHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		assetID := pathvar.Vars(r)["assetId"]
		var body struct {
			TTLSeconds int64 `json:"ttlSeconds"`
		}
		if err := decodeJSONBody(r, &body, true); err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		ctx := enrichedContext(r)
		res, err := s.Media.CreateSignedURL(ctx, principalFromReq(r), assetID, body.TTLSeconds)
		if err != nil {
			writeMediaError(ctx, w, err)
			return
		}
		apiresponse.OK(ctx, w, map[string]any{
			"url":       res.URL,
			"expiresAt": res.ExpiresAt.UTC().Format(time.RFC3339),
		})
	}
}

func ListFoldersHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, err := parseListFoldersQuery(r)
		if err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		resp, err := s.Media.ListFolders(r.Context(), principalFromReq(r), req)
		if err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		apiresponse.OK(r.Context(), w, resp)
	}
}

func CreateFolderHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body media.CreateFolderRequest
		if err := decodeJSONBody(r, &body, false); err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		folder, err := s.Media.CreateFolder(r.Context(), principalFromReq(r), body)
		if err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		apiresponse.Created(r.Context(), w, "/v1/media/folders/"+folder.ID, folder)
	}
}

func GetFolderTreeHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tree, err := s.Media.GetFolderTree(r.Context(), principalFromReq(r))
		if err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		apiresponse.OK(r.Context(), w, tree)
	}
}

func GetFolderHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		folderID := pathvar.Vars(r)["folderId"]
		folder, err := s.Media.GetFolder(r.Context(), principalFromReq(r), folderID)
		if err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(folder.Version, 10)))
		apiresponse.OK(r.Context(), w, folder)
	}
}

func UpdateFolderHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		folderID := pathvar.Vars(r)["folderId"]
		ifMatch, ok := parseIfMatchHeader(r.Header.Get("If-Match"))
		if !ok {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		var body struct {
			Name     *string `json:"name"`
			ParentID *string `json:"parentId"`
		}
		if err := decodeJSONBody(r, &body, false); err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		folder, err := s.Media.UpdateFolder(r.Context(), principalFromReq(r), folderID, media.UpdateFolderRequest{
			IfMatch:  ifMatch,
			Name:     body.Name,
			ParentID: body.ParentID,
		})
		if err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(folder.Version, 10)))
		apiresponse.OK(r.Context(), w, folder)
	}
}

func DeleteFolderHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		folderID := pathvar.Vars(r)["folderId"]
		ifMatch, ok := parseIfMatchHeader(r.Header.Get("If-Match"))
		if !ok {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		if err := s.Media.DeleteFolder(r.Context(), principalFromReq(r), folderID, ifMatch); err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		apiresponse.NoContent(r.Context(), w)
	}
}

func ListTrashAssetsHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, err := parseListAssetsQuery(r)
		if err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		ctx := enrichedContext(r)
		resp, err := s.Media.ListTrashAssets(ctx, principalFromReq(r), req)
		if err != nil {
			writeMediaError(ctx, w, err)
			return
		}
		apiresponse.OK(ctx, w, resp)
	}
}

func GetTrashAssetHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		assetID := pathvar.Vars(r)["assetId"]
		ctx := enrichedContext(r)
		asset, err := s.Media.GetTrashAsset(ctx, principalFromReq(r), assetID)
		if err != nil {
			writeMediaError(ctx, w, err)
			return
		}
		apiresponse.OK(ctx, w, asset)
	}
}

func RestoreTrashAssetHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		assetID := pathvar.Vars(r)["assetId"]
		var body media.RestoreAssetRequest
		if err := decodeJSONBody(r, &body, true); err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		ctx := enrichedContext(r)
		asset, err := s.Media.RestoreAsset(ctx, principalFromReq(r), assetID, body)
		if err != nil {
			writeMediaError(ctx, w, err)
			return
		}
		apiresponse.OK(ctx, w, asset)
	}
}

func PurgeTrashAssetHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		assetID := pathvar.Vars(r)["assetId"]
		op, err := s.Media.PurgeTrashAsset(r.Context(), principalFromReq(r), assetID, r.Header.Get("Idempotency-Key"))
		if err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		apiresponse.Accepted(r.Context(), w, op)
	}
}

func ListTrashFoldersHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, err := parseListFoldersQuery(r)
		if err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		resp, err := s.Media.ListTrashFolders(r.Context(), principalFromReq(r), req)
		if err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		apiresponse.OK(r.Context(), w, resp)
	}
}

func GetTrashFolderHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		folderID := pathvar.Vars(r)["folderId"]
		folder, err := s.Media.GetTrashFolder(r.Context(), principalFromReq(r), folderID)
		if err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		apiresponse.OK(r.Context(), w, folder)
	}
}

func RestoreTrashFolderHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		folderID := pathvar.Vars(r)["folderId"]
		var body media.RestoreFolderRequest
		if err := decodeJSONBody(r, &body, true); err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		folder, err := s.Media.RestoreFolder(r.Context(), principalFromReq(r), folderID, body)
		if err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		apiresponse.OK(r.Context(), w, folder)
	}
}

func PurgeTrashFolderHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		folderID := pathvar.Vars(r)["folderId"]
		op, err := s.Media.PurgeTrashFolder(r.Context(), principalFromReq(r), folderID, r.Header.Get("Idempotency-Key"))
		if err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		apiresponse.Accepted(r.Context(), w, op)
	}
}

func CreateTrashPurgeHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Scope         string   `json:"scope"`
			AssetIDs      []string `json:"assetIds"`
			FolderIDs     []string `json:"folderIds"`
			DeletedBefore string   `json:"deletedBefore"`
		}
		if err := decodeJSONBody(r, &body, false); err != nil {
			apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
			return
		}
		req := media.CreateTrashPurgeRequest{
			Scope:     body.Scope,
			AssetIDs:  body.AssetIDs,
			FolderIDs: body.FolderIDs,
		}
		if strings.TrimSpace(body.DeletedBefore) != "" {
			parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(body.DeletedBefore))
			if err != nil {
				apperror.WriteError(r.Context(), w, apperror.New(apperror.CodeInvalidArgument, nil))
				return
			}
			req.DeletedBefore = &parsed
		}
		op, err := s.Media.CreateTrashPurge(r.Context(), principalFromReq(r), r.Header.Get("Idempotency-Key"), req)
		if err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		apiresponse.Accepted(r.Context(), w, op)
	}
}

func GetOperationHandler(s *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		opID := pathvar.Vars(r)["operationId"]
		op, err := s.Media.GetOperation(r.Context(), principalFromReq(r), opID)
		if err != nil {
			writeMediaError(r.Context(), w, err)
			return
		}
		apiresponse.OK(r.Context(), w, op)
	}
}

func decodeJSONBody(r *http.Request, target any, allowEmpty bool) error {
	if r.Body == nil {
		if allowEmpty {
			return nil
		}
		return errors.New("empty request body")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if allowEmpty {
			return nil
		}
		return errors.New("empty request body")
	}
	return json.Unmarshal(trimmed, target)
}

func parseIfMatchHeader(raw string) (*int64, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return nil, true
	}
	v = strings.TrimPrefix(v, "W/")
	v = strings.Trim(v, `"`)
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 1 {
		return nil, false
	}
	return &n, true
}

func parseListAssetsQuery(r *http.Request) (media.ListAssetsRequest, error) {
	q := r.URL.Query()
	req := media.ListAssetsRequest{
		FolderID:       strings.TrimSpace(q.Get("folderId")),
		RootOnly:       strings.EqualFold(q.Get("rootOnly"), "true"),
		MediaType:      strings.TrimSpace(q.Get("mediaType")),
		MIMEType:       strings.TrimSpace(q.Get("mimeType")),
		Tag:            strings.TrimSpace(q.Get("tag")),
		Visibility:     strings.TrimSpace(q.Get("visibility")),
		ChecksumSHA256: strings.TrimSpace(q.Get("checksumSha256")),
		Query:          strings.TrimSpace(q.Get("query")),
		SortBy:         strings.TrimSpace(q.Get("sortBy")),
		SortOrder:      strings.TrimSpace(q.Get("sortOrder")),
		Cursor:         strings.TrimSpace(q.Get("cursor")),
	}
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n < 1 {
			return media.ListAssetsRequest{}, errors.New("invalid limit")
		}
		req.Limit = n
	}
	if rawCF := strings.TrimSpace(q.Get("customFilter")); rawCF != "" {
		var cf map[string]any
		if err := json.Unmarshal([]byte(rawCF), &cf); err != nil || cf == nil {
			return media.ListAssetsRequest{}, errors.New("invalid customFilter JSON")
		}
		req.CustomFilter = cf
	}
	return req, nil
}

func parseListFoldersQuery(r *http.Request) (media.ListFoldersRequest, error) {
	q := r.URL.Query()
	req := media.ListFoldersRequest{
		ParentID: strings.TrimSpace(q.Get("parentId")),
		RootOnly: strings.EqualFold(q.Get("rootOnly"), "true"),
		Query:    strings.TrimSpace(q.Get("query")),
		Cursor:   strings.TrimSpace(q.Get("cursor")),
	}
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n < 1 {
			return media.ListFoldersRequest{}, errors.New("invalid limit")
		}
		req.Limit = n
	}
	return req, nil
}

func writeMediaError(ctx context.Context, w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, media.ErrInvalidArgument):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeInvalidArgument, nil))
	case errors.Is(err, media.ErrValidationFailed):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeValidationFailed, nil, apperror.ErrorDetail{
			Type: apperror.DetailValidation, Reason: "validation_failed", Message: err.Error(),
		}))
	case errors.Is(err, media.ErrInvalidFile):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeInvalidFile, nil, apperror.ErrorDetail{
			Type: apperror.DetailValidation, Reason: "invalid_file", Message: err.Error(),
		}))
	case errors.Is(err, media.ErrForbidden):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeForbidden, nil))
	case errors.Is(err, media.ErrNotFound):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeMediaNotFound, nil))
	case errors.Is(err, media.ErrFolderNotFound):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeFolderNotFound, nil))
	case errors.Is(err, media.ErrFolderCycle):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeFolderCycle, nil))
	case errors.Is(err, media.ErrFolderNameConflict):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeFolderNameConflict, nil))
	case errors.Is(err, media.ErrFolderNotEmpty):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeFolderNotEmpty, nil))
	case errors.Is(err, media.ErrVersionMismatch):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeVersionMismatch, nil))
	case errors.Is(err, media.ErrUploadNotFound):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeUploadNotFound, nil))
	case errors.Is(err, media.ErrUploadExpired):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeUploadExpired, nil))
	case errors.Is(err, media.ErrUploadObjectNotReady):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeUploadObjectNotReady, nil))
	case errors.Is(err, media.ErrUploadContentMismatch):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeUploadContentMismatch, nil))
	case errors.Is(err, media.ErrUploadStateConflict):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeUploadStateConflict, nil))
	case errors.Is(err, media.ErrIdempotencyKeyReused):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeIdempotencyKeyReused, nil))
	case errors.Is(err, media.ErrStorageUnavailable):
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeServiceNotReady, nil))
	default:
		apperror.WriteError(ctx, w, apperror.New(apperror.CodeInternalError, err))
	}
}
