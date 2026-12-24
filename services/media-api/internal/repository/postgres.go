package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aittacms/services/services/media-api/internal/media"
)

type PostgresRepository struct {
	pool *pgxpool.Pool
}

func NewPostgresRepository(ctx context.Context, dsn string) (*PostgresRepository, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &PostgresRepository{pool: pool}, nil
}

func (r *PostgresRepository) Close() error {
	if r.pool != nil {
		r.pool.Close()
	}
	return nil
}

func (r *PostgresRepository) Pool() *pgxpool.Pool { return r.pool }

func (r *PostgresRepository) Ping(ctx context.Context) error {
	return r.pool.Ping(ctx)
}

func (r *PostgresRepository) CreateUploadOrder(ctx context.Context, session media.UploadSessionRecord, items []media.UploadItemRecord) (media.UploadSessionRecord, bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.UploadSessionRecord{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if session.IdempotencyKeyHash != "" {
		var existingID, existingDigest string
		err := tx.QueryRow(ctx, `SELECT id::text, COALESCE(request_digest,'') FROM media_upload_sessions WHERE idempotency_key_hash = $1`, session.IdempotencyKeyHash).Scan(&existingID, &existingDigest)
		if err == nil {
			if existingDigest != session.RequestDigest {
				return media.UploadSessionRecord{}, false, media.ErrIdempotencyKeyReused
			}
			stored, getErr := getUploadOrderTx(ctx, tx, existingID)
			if getErr != nil {
				return media.UploadSessionRecord{}, false, getErr
			}
			return stored, true, tx.Commit(ctx)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return media.UploadSessionRecord{}, false, err
		}
	}

	ctxJSON, _ := json.Marshal(session.ContextJSON)
	_, err = tx.Exec(ctx, `
		INSERT INTO media_upload_sessions (
			id, owner, status, provider, total_count, completed_count, failed_count,
			idempotency_key_hash, request_digest, context_json, expires_at,
			created_by, updated_by, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
	`,
		session.ID, nullStr(session.Owner), session.Status, session.Provider, session.TotalCount, session.CompletedCount, session.FailedCount,
		nullStr(session.IdempotencyKeyHash), nullStr(session.RequestDigest), ctxJSON, session.ExpiresAt,
		session.CreatedBy, session.UpdatedBy, session.CreatedAt, session.UpdatedAt,
	)
	if err != nil {
		if isPGUniqueViolation(err) {
			return media.UploadSessionRecord{}, false, media.ErrIdempotencyKeyReused
		}
		return media.UploadSessionRecord{}, false, err
	}

	for _, it := range items {
		cfJSON, _ := json.Marshal(it.CustomFields)
		tags := it.Tags
		if tags == nil {
			tags = []string{}
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO media_upload_items (
				id, owner, upload_id, item_index, client_id, status, provider, strategy, visibility,
				storage_key, provider_upload_id, part_size_bytes, part_count,
				original_filename, declared_mime_type, declared_size_bytes, declared_sha256,
				folder_id, display_name, alt, caption, focal_x, focal_y, tags, custom_fields,
				asset_id, error_code, error_message, expires_at,
				created_by, updated_by, created_at, updated_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,$33)
		`,
			it.ID, nullStr(it.Owner), it.UploadID, it.ItemIndex, it.ClientID, it.Status, it.Provider, it.Strategy, it.Visibility,
			it.StorageKey, it.ProviderUploadID, it.PartSizeBytes, it.PartCount,
			it.OriginalFilename, it.DeclaredMIME, it.DeclaredSize, it.DeclaredSHA256,
			nullStr(it.FolderID), it.DisplayName, it.Alt, it.Caption, it.FocalX, it.FocalY, tags, cfJSON,
			nullStr(it.AssetID), it.ErrorCode, it.ErrorMessage, it.ExpiresAt,
			it.CreatedBy, it.UpdatedBy, it.CreatedAt, it.UpdatedAt,
		)
		if err != nil {
			return media.UploadSessionRecord{}, false, err
		}
	}

	stored, err := getUploadOrderTx(ctx, tx, session.ID)
	if err != nil {
		return media.UploadSessionRecord{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return media.UploadSessionRecord{}, false, err
	}
	return stored, false, nil
}

func (r *PostgresRepository) GetUploadOrder(ctx context.Context, uploadID string) (media.UploadSessionRecord, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.UploadSessionRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	sess, err := getUploadOrderTx(ctx, tx, uploadID)
	if err != nil {
		return media.UploadSessionRecord{}, err
	}
	return sess, tx.Commit(ctx)
}

func getUploadOrderTx(ctx context.Context, tx pgx.Tx, uploadID string) (media.UploadSessionRecord, error) {
	var sess media.UploadSessionRecord
	var owner, idemHash, reqDigest *string
	var ctxRaw []byte
	err := tx.QueryRow(ctx, `
		SELECT id::text, owner, status, provider, total_count, completed_count, failed_count,
		       idempotency_key_hash, request_digest, context_json, expires_at,
		       created_by, updated_by, created_at, updated_at
		FROM media_upload_sessions
		WHERE id = $1
	`, uploadID).Scan(
		&sess.ID, &owner, &sess.Status, &sess.Provider, &sess.TotalCount, &sess.CompletedCount, &sess.FailedCount,
		&idemHash, &reqDigest, &ctxRaw, &sess.ExpiresAt,
		&sess.CreatedBy, &sess.UpdatedBy, &sess.CreatedAt, &sess.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return media.UploadSessionRecord{}, media.ErrUploadNotFound
	}
	if err != nil {
		return media.UploadSessionRecord{}, err
	}
	if owner != nil {
		sess.Owner = *owner
	}
	if idemHash != nil {
		sess.IdempotencyKeyHash = *idemHash
	}
	if reqDigest != nil {
		sess.RequestDigest = *reqDigest
	}
	_ = json.Unmarshal(ctxRaw, &sess.ContextJSON)

	rows, err := tx.Query(ctx, `
		SELECT id::text, owner, upload_id::text, item_index, client_id, status, provider, strategy, visibility,
		       storage_key, provider_upload_id, part_size_bytes, part_count,
		       original_filename, declared_mime_type, declared_size_bytes, declared_sha256,
		       folder_id::text, display_name, alt, caption, focal_x, focal_y, tags, custom_fields,
		       asset_id::text, error_code, error_message, expires_at,
		       created_by, updated_by, created_at, updated_at
		FROM media_upload_items
		WHERE upload_id = $1
		ORDER BY item_index ASC
	`, uploadID)
	if err != nil {
		return media.UploadSessionRecord{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var it media.UploadItemRecord
		var itOwner, folderID, assetID *string
		var cfRaw []byte
		if err := rows.Scan(
			&it.ID, &itOwner, &it.UploadID, &it.ItemIndex, &it.ClientID, &it.Status, &it.Provider, &it.Strategy, &it.Visibility,
			&it.StorageKey, &it.ProviderUploadID, &it.PartSizeBytes, &it.PartCount,
			&it.OriginalFilename, &it.DeclaredMIME, &it.DeclaredSize, &it.DeclaredSHA256,
			&folderID, &it.DisplayName, &it.Alt, &it.Caption, &it.FocalX, &it.FocalY, &it.Tags, &cfRaw,
			&assetID, &it.ErrorCode, &it.ErrorMessage, &it.ExpiresAt,
			&it.CreatedBy, &it.UpdatedBy, &it.CreatedAt, &it.UpdatedAt,
		); err != nil {
			return media.UploadSessionRecord{}, err
		}
		if itOwner != nil {
			it.Owner = *itOwner
		}
		if folderID != nil {
			it.FolderID = *folderID
		}
		if assetID != nil {
			it.AssetID = *assetID
		}
		_ = json.Unmarshal(cfRaw, &it.CustomFields)
		sess.Items = append(sess.Items, it)
	}
	return sess, rows.Err()
}

func (r *PostgresRepository) CompleteUploadItem(ctx context.Context, uploadID, itemID string, asset media.MediaAsset, formats []media.FormatJobSpec, actor string, now time.Time) (media.MediaAsset, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.MediaAsset{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var status string
	var existingAssetID *string
	err = tx.QueryRow(ctx, `SELECT status, asset_id::text FROM media_upload_items WHERE id = $1 AND upload_id = $2 FOR UPDATE`, itemID, uploadID).Scan(&status, &existingAssetID)
	if errors.Is(err, pgx.ErrNoRows) {
		return media.MediaAsset{}, media.ErrUploadNotFound
	}
	if err != nil {
		return media.MediaAsset{}, err
	}
	if status == media.UploadStatusCompleted && existingAssetID != nil {
		stored, err := getAssetTx(ctx, tx, *existingAssetID, false)
		if err != nil {
			return media.MediaAsset{}, err
		}
		return stored, tx.Commit(ctx)
	}

	cfJSON, _ := json.Marshal(asset.CustomFields)
	tags := asset.Tags
	if tags == nil {
		tags = []string{}
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO media_assets (
			id, owner, folder_id, provider, visibility, storage_key,
			original_filename, display_name, alt, caption, media_type, mime_type, ext,
			byte_size, etag, checksum_sha256, width, height, duration_ms, focal_x, focal_y,
			tags, custom_fields, status, version, created_by, updated_by, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29)
	`,
		asset.ID, nullStr(asset.Owner), nullStr(asset.FolderID), asset.Provider, asset.Visibility, asset.StorageKey,
		asset.OriginalFilename, asset.DisplayName, asset.Alt, asset.Caption, asset.MediaType, asset.MIMEType, asset.Ext,
		asset.ByteSize, asset.ETag, asset.ChecksumSHA256, asset.Width, asset.Height, asset.DurationMs, asset.FocalPoint.X, asset.FocalPoint.Y,
		tags, cfJSON, asset.Status, asset.Version, actor, actor, now, now,
	)
	if err != nil {
		return media.MediaAsset{}, err
	}

	for _, spec := range formats {
		_, err = tx.Exec(ctx, `
			INSERT INTO media_asset_formats (
				id, owner, asset_id, name, status, policy_version,
				created_by, updated_by, created_at, updated_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		`, spec.ID, nullStr(asset.Owner), asset.ID, spec.Name, spec.Status, spec.PolicyVersion, actor, actor, now, now)
		if err != nil {
			return media.MediaAsset{}, err
		}
	}

	_, err = tx.Exec(ctx, `
		UPDATE media_upload_items
		SET status = $1, asset_id = $2, error_code = '', error_message = '', updated_by = $3, updated_at = $4
		WHERE id = $5 AND upload_id = $6
	`, media.UploadStatusCompleted, asset.ID, actor, now, itemID, uploadID)
	if err != nil {
		return media.MediaAsset{}, err
	}

	if _, err := recomputeSessionTx(ctx, tx, uploadID, actor, now); err != nil {
		return media.MediaAsset{}, err
	}
	stored, err := getAssetTx(ctx, tx, asset.ID, false)
	if err != nil {
		return media.MediaAsset{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return media.MediaAsset{}, err
	}
	return stored, nil
}

func (r *PostgresRepository) FailUploadItem(ctx context.Context, uploadID, itemID, status, errCode, errMsg, actor string, now time.Time) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE media_upload_items
		SET status = $1, error_code = $2, error_message = $3, updated_by = $4, updated_at = $5
		WHERE id = $6 AND upload_id = $7 AND status = 'PENDING'
	`, status, errCode, errMsg, actor, now, itemID, uploadID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	if _, err := recomputeSessionTx(ctx, tx, uploadID, actor, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *PostgresRepository) AbortPendingUploadItems(ctx context.Context, uploadID, actor string, now time.Time) (media.UploadSessionRecord, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.UploadSessionRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		UPDATE media_upload_items
		SET status = 'ABORTED', updated_by = $1, updated_at = $2
		WHERE upload_id = $3 AND status IN ('PENDING', 'FAILED')
	`, actor, now, uploadID); err != nil {
		return media.UploadSessionRecord{}, err
	}
	if _, err := recomputeSessionTx(ctx, tx, uploadID, actor, now); err != nil {
		return media.UploadSessionRecord{}, err
	}
	sess, err := getUploadOrderTx(ctx, tx, uploadID)
	if err != nil {
		return media.UploadSessionRecord{}, err
	}
	return sess, tx.Commit(ctx)
}

func (r *PostgresRepository) RefreshUploadSessionStatus(ctx context.Context, uploadID, actor string, now time.Time) (media.UploadSessionRecord, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.UploadSessionRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := recomputeSessionTx(ctx, tx, uploadID, actor, now); err != nil {
		return media.UploadSessionRecord{}, err
	}
	sess, err := getUploadOrderTx(ctx, tx, uploadID)
	if err != nil {
		return media.UploadSessionRecord{}, err
	}
	return sess, tx.Commit(ctx)
}

func (r *PostgresRepository) FindExpiredPendingItems(ctx context.Context, now time.Time, limit int) ([]media.UploadItemRecord, error) {
	if limit <= 0 {
		limit = 32
	}
	rows, err := r.pool.Query(ctx, `
		SELECT id::text, owner, upload_id::text, item_index, client_id, status, provider, strategy, visibility,
		       storage_key, provider_upload_id, part_size_bytes, part_count,
		       original_filename, declared_mime_type, declared_size_bytes, declared_sha256,
		       expires_at
		FROM media_upload_items
		WHERE status = 'PENDING' AND expires_at < $1
		ORDER BY expires_at ASC
		LIMIT $2
	`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []media.UploadItemRecord
	for rows.Next() {
		var it media.UploadItemRecord
		var owner *string
		if err := rows.Scan(
			&it.ID, &owner, &it.UploadID, &it.ItemIndex, &it.ClientID, &it.Status, &it.Provider, &it.Strategy, &it.Visibility,
			&it.StorageKey, &it.ProviderUploadID, &it.PartSizeBytes, &it.PartCount,
			&it.OriginalFilename, &it.DeclaredMIME, &it.DeclaredSize, &it.DeclaredSHA256, &it.ExpiresAt,
		); err != nil {
			return nil, err
		}
		if owner != nil {
			it.Owner = *owner
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (r *PostgresRepository) MarkUploadItemsExpired(ctx context.Context, itemIDs []string, now time.Time) error {
	if len(itemIDs) == 0 {
		return nil
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		UPDATE media_upload_items
		SET status = 'EXPIRED', error_code = 'UPLOAD_EXPIRED', error_message = '上传会话已过期', updated_by = 'service:media-api/gc', updated_at = $1
		WHERE id::text = ANY($2) AND status = 'PENDING'
		RETURNING upload_id::text
	`, now, itemIDs)
	if err != nil {
		return err
	}
	seenUploads := map[string]bool{}
	var uploadIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if !seenUploads[id] {
			seenUploads[id] = true
			uploadIDs = append(uploadIDs, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, uid := range uploadIDs {
		if _, err := recomputeSessionTx(ctx, tx, uid, "service:media-api/gc", now); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func recomputeSessionTx(ctx context.Context, tx pgx.Tx, uploadID, actor string, now time.Time) (string, error) {
	var total, completed, pending, failed, aborted, expired int
	err := tx.QueryRow(ctx, `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE status = 'COMPLETED'),
			COUNT(*) FILTER (WHERE status = 'PENDING'),
			COUNT(*) FILTER (WHERE status = 'FAILED'),
			COUNT(*) FILTER (WHERE status = 'ABORTED'),
			COUNT(*) FILTER (WHERE status = 'EXPIRED')
		FROM media_upload_items
		WHERE upload_id = $1
	`, uploadID).Scan(&total, &completed, &pending, &failed, &aborted, &expired)
	if err != nil {
		return "", err
	}
	var nextStatus string
	switch {
	case total > 0 && completed == total:
		nextStatus = media.UploadStatusCompleted
	case completed > 0:
		nextStatus = media.UploadStatusPartial
	case pending > 0:
		nextStatus = media.UploadStatusPending
	case expired > 0 && failed == 0 && aborted == 0:
		nextStatus = media.UploadStatusExpired
	case aborted > 0 && failed == 0:
		nextStatus = media.UploadStatusAborted
	default:
		nextStatus = media.UploadStatusFailed
	}
	if _, err := tx.Exec(ctx, `
		UPDATE media_upload_sessions
		SET status = $1, total_count = $2, completed_count = $3, failed_count = $4, updated_by = $5, updated_at = $6
		WHERE id = $7
	`, nextStatus, total, completed, failed, actor, now, uploadID); err != nil {
		return "", err
	}
	return nextStatus, nil
}

func (r *PostgresRepository) GetAsset(ctx context.Context, assetID string, includeDeleted bool) (media.MediaAsset, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.MediaAsset{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	asset, err := getAssetTx(ctx, tx, assetID, includeDeleted)
	if err != nil {
		return media.MediaAsset{}, err
	}
	return asset, tx.Commit(ctx)
}

func getAssetTx(ctx context.Context, tx pgx.Tx, assetID string, includeDeleted bool) (media.MediaAsset, error) {
	query := `
		SELECT id::text, owner, folder_id::text, provider, visibility, storage_key,
		       original_filename, display_name, alt, caption, media_type, mime_type, ext,
		       byte_size, etag, checksum_sha256, width, height, duration_ms, focal_x, focal_y,
		       tags, custom_fields, status, version, created_at, updated_at, deleted_at
		FROM media_assets
		WHERE id = $1`
	if !includeDeleted {
		query += ` AND deleted_at IS NULL`
	}
	var a media.MediaAsset
	var owner, folderID *string
	var cfRaw []byte
	err := tx.QueryRow(ctx, query, assetID).Scan(
		&a.ID, &owner, &folderID, &a.Provider, &a.Visibility, &a.StorageKey,
		&a.OriginalFilename, &a.DisplayName, &a.Alt, &a.Caption, &a.MediaType, &a.MIMEType, &a.Ext,
		&a.ByteSize, &a.ETag, &a.ChecksumSHA256, &a.Width, &a.Height, &a.DurationMs, &a.FocalPoint.X, &a.FocalPoint.Y,
		&a.Tags, &cfRaw, &a.Status, &a.Version, &a.CreatedAt, &a.UpdatedAt, &a.DeletedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return media.MediaAsset{}, media.ErrNotFound
	}
	if err != nil {
		return media.MediaAsset{}, err
	}
	if owner != nil {
		a.Owner = *owner
	}
	if folderID != nil {
		a.FolderID = *folderID
	}
	_ = json.Unmarshal(cfRaw, &a.CustomFields)
	if a.Formats == nil {
		a.Formats = map[string]media.MediaFormat{}
	}
	rows, err := tx.Query(ctx, `
		SELECT id::text, name, status, storage_key, mime_type, ext, byte_size, width, height, error_message
		FROM media_asset_formats
		WHERE asset_id = $1
	`, a.ID)
	if err != nil {
		return media.MediaAsset{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var f media.MediaFormat
		if err := rows.Scan(&f.ID, &f.Name, &f.Status, &f.StorageKey, &f.MIMEType, &f.Ext, &f.ByteSize, &f.Width, &f.Height, &f.ErrorMessage); err != nil {
			return media.MediaAsset{}, err
		}
		a.Formats[f.Name] = f
	}
	return a, rows.Err()
}

func (r *PostgresRepository) ListAssets(ctx context.Context, req media.ListAssetsRequest, trash bool) (media.ListAssetsResponse, error) {
	var conds []string
	var args []any
	addArg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}

	if trash {
		conds = append(conds, "deleted_at IS NOT NULL")
	} else {
		conds = append(conds, "deleted_at IS NULL")
	}
	if req.RootOnly {
		conds = append(conds, "folder_id IS NULL")
	} else if req.FolderID != "" {
		conds = append(conds, "folder_id = "+addArg(req.FolderID))
	}
	if req.MediaType != "" {
		conds = append(conds, "media_type = "+addArg(req.MediaType))
	}
	if req.MIMEType != "" {
		conds = append(conds, "mime_type = "+addArg(req.MIMEType))
	}
	if req.Visibility != "" {
		conds = append(conds, "visibility = "+addArg(req.Visibility))
	}
	if req.ChecksumSHA256 != "" {
		conds = append(conds, "checksum_sha256 = "+addArg(strings.ToLower(req.ChecksumSHA256)))
	}
	if req.Tag != "" {
		conds = append(conds, "tags @> ARRAY["+addArg(req.Tag)+"]::text[]")
	}
	if req.Query != "" {
		p := addArg("%" + req.Query + "%")
		conds = append(conds, "(display_name ILIKE "+p+" OR original_filename ILIKE "+p+")")
	}
	if len(req.CustomFilter) > 0 {
		raw, _ := json.Marshal(req.CustomFilter)
		conds = append(conds, "custom_fields @> "+addArg(string(raw))+"::jsonb")
	}

	orderCol := "created_at"
	switch req.SortBy {
	case "updatedAt":
		orderCol = "updated_at"
	case "displayName":
		orderCol = "display_name"
	}
	orderDir := "DESC"
	if strings.EqualFold(req.SortOrder, "asc") {
		orderDir = "ASC"
	}
	offset := decodeOffsetCursor(req.Cursor)
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}

	sqlStr := fmt.Sprintf(`
		SELECT id::text, owner, folder_id::text, provider, visibility, storage_key,
		       original_filename, display_name, alt, caption, media_type, mime_type, ext,
		       byte_size, etag, checksum_sha256, width, height, duration_ms, focal_x, focal_y,
		       tags, custom_fields, status, version, created_at, updated_at, deleted_at
		FROM media_assets
		WHERE %s
		ORDER BY %s %s, id %s
		LIMIT %s OFFSET %s
	`, strings.Join(conds, " AND "), orderCol, orderDir, orderDir, addArg(limit+1), addArg(offset))

	rows, err := r.pool.Query(ctx, sqlStr, args...)
	if err != nil {
		return media.ListAssetsResponse{}, err
	}
	defer rows.Close()

	var items []media.MediaAsset
	var assetIDs []string
	for rows.Next() {
		var a media.MediaAsset
		var owner, folderID *string
		var cfRaw []byte
		if err := rows.Scan(
			&a.ID, &owner, &folderID, &a.Provider, &a.Visibility, &a.StorageKey,
			&a.OriginalFilename, &a.DisplayName, &a.Alt, &a.Caption, &a.MediaType, &a.MIMEType, &a.Ext,
			&a.ByteSize, &a.ETag, &a.ChecksumSHA256, &a.Width, &a.Height, &a.DurationMs, &a.FocalPoint.X, &a.FocalPoint.Y,
			&a.Tags, &cfRaw, &a.Status, &a.Version, &a.CreatedAt, &a.UpdatedAt, &a.DeletedAt,
		); err != nil {
			return media.ListAssetsResponse{}, err
		}
		if owner != nil {
			a.Owner = *owner
		}
		if folderID != nil {
			a.FolderID = *folderID
		}
		_ = json.Unmarshal(cfRaw, &a.CustomFields)
		a.Formats = map[string]media.MediaFormat{}
		items = append(items, a)
		assetIDs = append(assetIDs, a.ID)
	}
	if err := rows.Err(); err != nil {
		return media.ListAssetsResponse{}, err
	}

	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
		assetIDs = assetIDs[:limit]
	}

	if len(assetIDs) > 0 {
		fRows, err := r.pool.Query(ctx, `
			SELECT asset_id::text, id::text, name, status, storage_key, mime_type, ext, byte_size, width, height, error_message
			FROM media_asset_formats
			WHERE asset_id::text = ANY($1)
		`, assetIDs)
		if err != nil {
			return media.ListAssetsResponse{}, err
		}
		fmtMap := map[string]map[string]media.MediaFormat{}
		for fRows.Next() {
			var aid string
			var f media.MediaFormat
			if err := fRows.Scan(&aid, &f.ID, &f.Name, &f.Status, &f.StorageKey, &f.MIMEType, &f.Ext, &f.ByteSize, &f.Width, &f.Height, &f.ErrorMessage); err != nil {
				fRows.Close()
				return media.ListAssetsResponse{}, err
			}
			if fmtMap[aid] == nil {
				fmtMap[aid] = map[string]media.MediaFormat{}
			}
			fmtMap[aid][f.Name] = f
		}
		fRows.Close()
		for i := range items {
			if fm, ok := fmtMap[items[i].ID]; ok {
				items[i].Formats = fm
			}
		}
	}

	var nextCursor string
	if hasMore {
		nextCursor = encodeOffsetCursor(offset + limit)
	}
	return media.ListAssetsResponse{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

func (r *PostgresRepository) UpdateAsset(ctx context.Context, assetID string, req media.UpdateAssetRequest, resolvedCustomFields map[string]any, resolvedTags []string, requeueFormats []string, actor string, now time.Time) (media.MediaAsset, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.MediaAsset{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	existing, err := getAssetTx(ctx, tx, assetID, false)
	if err != nil {
		return media.MediaAsset{}, err
	}
	if req.IfMatch != nil && *req.IfMatch != existing.Version {
		return media.MediaAsset{}, media.ErrVersionMismatch
	}
	if req.DisplayName != nil {
		existing.DisplayName = strings.TrimSpace(*req.DisplayName)
	}
	if req.Alt != nil {
		existing.Alt = strings.TrimSpace(*req.Alt)
	}
	if req.Caption != nil {
		existing.Caption = strings.TrimSpace(*req.Caption)
	}
	if req.FolderID != nil {
		existing.FolderID = strings.TrimSpace(*req.FolderID)
	}
	if req.FocalPoint != nil {
		existing.FocalPoint = *req.FocalPoint
	}
	if req.HasTags {
		existing.Tags = resolvedTags
	}
	if req.CustomFields != nil {
		existing.CustomFields = resolvedCustomFields
	}
	cfJSON, _ := json.Marshal(existing.CustomFields)
	tag, err := tx.Exec(ctx, `
		UPDATE media_assets
		SET display_name = $1, alt = $2, caption = $3, folder_id = $4,
		    focal_x = $5, focal_y = $6, tags = $7, custom_fields = $8,
		    version = version + 1, updated_by = $9, updated_at = $10
		WHERE id = $11 AND version = $12 AND deleted_at IS NULL
	`, existing.DisplayName, existing.Alt, existing.Caption, nullStr(existing.FolderID),
		existing.FocalPoint.X, existing.FocalPoint.Y, existing.Tags, cfJSON,
		actor, now, assetID, existing.Version,
	)
	if err != nil {
		return media.MediaAsset{}, err
	}
	if tag.RowsAffected() == 0 {
		return media.MediaAsset{}, media.ErrVersionMismatch
	}

	if len(requeueFormats) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE media_asset_formats
			SET status = 'PROCESSING', lease_owner = NULL, lease_until = NULL, attempts = 0, error_message = '', updated_by = $1, updated_at = $2
			WHERE asset_id = $3 AND name = ANY($4)
		`, actor, now, assetID, requeueFormats); err != nil {
			return media.MediaAsset{}, err
		}
	}

	updated, err := getAssetTx(ctx, tx, assetID, false)
	if err != nil {
		return media.MediaAsset{}, err
	}
	return updated, tx.Commit(ctx)
}

func (r *PostgresRepository) SoftDeleteAsset(ctx context.Context, assetID string, expectedVersion *int64, actor string, now time.Time) error {
	var query string
	var args []any
	if expectedVersion != nil {
		query = `UPDATE media_assets SET deleted_at = $1, version = version + 1, updated_by = $2, updated_at = $1 WHERE id = $3 AND version = $4 AND deleted_at IS NULL`
		args = []any{now, actor, assetID, *expectedVersion}
	} else {
		query = `UPDATE media_assets SET deleted_at = $1, version = version + 1, updated_by = $2, updated_at = $1 WHERE id = $3 AND deleted_at IS NULL`
		args = []any{now, actor, assetID}
	}
	tag, err := r.pool.Exec(ctx, query, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		if expectedVersion != nil {
			var exists bool
			_ = r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM media_assets WHERE id = $1 AND deleted_at IS NULL)`, assetID).Scan(&exists)
			if exists {
				return media.ErrVersionMismatch
			}
		}
		return media.ErrNotFound
	}
	return nil
}

func (r *PostgresRepository) RestoreAsset(ctx context.Context, assetID string, targetFolderID *string, actor string, now time.Time) (media.MediaAsset, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.MediaAsset{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var tag pgconn.CommandTag
	if targetFolderID != nil {
		tag, err = tx.Exec(ctx, `
			UPDATE media_assets
			SET deleted_at = NULL, folder_id = $1, version = version + 1, updated_by = $2, updated_at = $3
			WHERE id = $4 AND deleted_at IS NOT NULL
		`, nullStr(*targetFolderID), actor, now, assetID)
	} else {
		tag, err = tx.Exec(ctx, `
			UPDATE media_assets
			SET deleted_at = NULL, version = version + 1, updated_by = $1, updated_at = $2
			WHERE id = $3 AND deleted_at IS NOT NULL
		`, actor, now, assetID)
	}
	if err != nil {
		return media.MediaAsset{}, err
	}
	if tag.RowsAffected() == 0 {
		return media.MediaAsset{}, media.ErrNotFound
	}
	restored, err := getAssetTx(ctx, tx, assetID, false)
	if err != nil {
		return media.MediaAsset{}, err
	}
	return restored, tx.Commit(ctx)
}

func (r *PostgresRepository) CreateFolder(ctx context.Context, folder media.MediaFolder, actor string) (media.MediaFolder, error) {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO media_folders (id, owner, parent_id, name, path, version, created_by, updated_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
	`, folder.ID, nullStr(folder.Owner), nullStr(folder.ParentID), folder.Name, folder.Path, folder.Version, actor, actor, folder.CreatedAt, folder.UpdatedAt)
	if err != nil {
		if isPGUniqueViolation(err) {
			return media.MediaFolder{}, media.ErrFolderNameConflict
		}
		return media.MediaFolder{}, err
	}
	return folder, nil
}

func (r *PostgresRepository) GetFolder(ctx context.Context, folderID string, includeDeleted bool) (media.MediaFolder, error) {
	query := `SELECT id::text, owner, parent_id::text, name, path, version, created_at, updated_at, deleted_at FROM media_folders WHERE id = $1`
	if !includeDeleted {
		query += ` AND deleted_at IS NULL`
	}
	var f media.MediaFolder
	var owner, parentID *string
	err := r.pool.QueryRow(ctx, query, folderID).Scan(&f.ID, &owner, &parentID, &f.Name, &f.Path, &f.Version, &f.CreatedAt, &f.UpdatedAt, &f.DeletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return media.MediaFolder{}, media.ErrFolderNotFound
	}
	if err != nil {
		return media.MediaFolder{}, err
	}
	if owner != nil {
		f.Owner = *owner
	}
	if parentID != nil {
		f.ParentID = *parentID
	}
	return f, nil
}

func (r *PostgresRepository) ListFolders(ctx context.Context, req media.ListFoldersRequest, trash bool) (media.ListFoldersResponse, error) {
	var conds []string
	var args []any
	addArg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if trash {
		conds = append(conds, "deleted_at IS NOT NULL")
	} else {
		conds = append(conds, "deleted_at IS NULL")
	}
	if req.RootOnly {
		conds = append(conds, "parent_id IS NULL")
	} else if req.ParentID != "" {
		conds = append(conds, "parent_id = "+addArg(req.ParentID))
	}
	if req.Query != "" {
		conds = append(conds, "name ILIKE "+addArg("%"+req.Query+"%"))
	}
	offset := decodeOffsetCursor(req.Cursor)
	limit := req.Limit
	if limit <= 0 {
		limit = 50
	}
	sqlStr := fmt.Sprintf(`
		SELECT id::text, owner, parent_id::text, name, path, version, created_at, updated_at, deleted_at
		FROM media_folders
		WHERE %s
		ORDER BY path ASC, id ASC
		LIMIT %s OFFSET %s
	`, strings.Join(conds, " AND "), addArg(limit+1), addArg(offset))

	rows, err := r.pool.Query(ctx, sqlStr, args...)
	if err != nil {
		return media.ListFoldersResponse{}, err
	}
	defer rows.Close()

	var items []media.MediaFolder
	for rows.Next() {
		var f media.MediaFolder
		var owner, parentID *string
		if err := rows.Scan(&f.ID, &owner, &parentID, &f.Name, &f.Path, &f.Version, &f.CreatedAt, &f.UpdatedAt, &f.DeletedAt); err != nil {
			return media.ListFoldersResponse{}, err
		}
		if owner != nil {
			f.Owner = *owner
		}
		if parentID != nil {
			f.ParentID = *parentID
		}
		items = append(items, f)
	}
	if err := rows.Err(); err != nil {
		return media.ListFoldersResponse{}, err
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	var nextCursor string
	if hasMore {
		nextCursor = encodeOffsetCursor(offset + limit)
	}
	return media.ListFoldersResponse{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

func (r *PostgresRepository) ListAllActiveFolders(ctx context.Context) ([]media.MediaFolder, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id::text, owner, parent_id::text, name, path, version, created_at, updated_at, deleted_at
		FROM media_folders
		WHERE deleted_at IS NULL
		ORDER BY path ASC, id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []media.MediaFolder
	for rows.Next() {
		var f media.MediaFolder
		var owner, parentID *string
		if err := rows.Scan(&f.ID, &owner, &parentID, &f.Name, &f.Path, &f.Version, &f.CreatedAt, &f.UpdatedAt, &f.DeletedAt); err != nil {
			return nil, err
		}
		if owner != nil {
			f.Owner = *owner
		}
		if parentID != nil {
			f.ParentID = *parentID
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (r *PostgresRepository) UpdateFolder(ctx context.Context, folderID string, req media.UpdateFolderRequest, actor string, now time.Time) (media.MediaFolder, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.MediaFolder{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var cur media.MediaFolder
	var owner, parentID *string
	err = tx.QueryRow(ctx, `
		SELECT id::text, owner, parent_id::text, name, path, version, created_at, updated_at
		FROM media_folders
		WHERE id = $1 AND deleted_at IS NULL
		FOR UPDATE
	`, folderID).Scan(&cur.ID, &owner, &parentID, &cur.Name, &cur.Path, &cur.Version, &cur.CreatedAt, &cur.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return media.MediaFolder{}, media.ErrFolderNotFound
	}
	if err != nil {
		return media.MediaFolder{}, err
	}
	if owner != nil {
		cur.Owner = *owner
	}
	if parentID != nil {
		cur.ParentID = *parentID
	}
	if req.IfMatch != nil && *req.IfMatch != cur.Version {
		return media.MediaFolder{}, media.ErrVersionMismatch
	}

	newName := cur.Name
	if req.Name != nil {
		newName = *req.Name
	}
	newParent := cur.ParentID
	if req.ParentID != nil {
		newParent = *req.ParentID
	}

	parentPath := ""
	if newParent != "" {
		var isCycle bool
		err = tx.QueryRow(ctx, `
			WITH RECURSIVE ancestors AS (
				SELECT id, parent_id FROM media_folders WHERE id = $1 AND deleted_at IS NULL
				UNION ALL
				SELECT f.id, f.parent_id FROM media_folders f JOIN ancestors a ON f.id = a.parent_id WHERE f.deleted_at IS NULL
			)
			SELECT EXISTS(SELECT 1 FROM ancestors WHERE id = $2)
		`, newParent, folderID).Scan(&isCycle)
		if err != nil {
			return media.MediaFolder{}, err
		}
		if isCycle {
			return media.MediaFolder{}, media.ErrFolderCycle
		}
		err = tx.QueryRow(ctx, `SELECT path FROM media_folders WHERE id = $1 AND deleted_at IS NULL`, newParent).Scan(&parentPath)
		if errors.Is(err, pgx.ErrNoRows) {
			return media.MediaFolder{}, media.ErrFolderNotFound
		}
		if err != nil {
			return media.MediaFolder{}, err
		}
	}

	oldPath := cur.Path
	newPath := strings.TrimRight(parentPath, "/") + "/" + newName
	tag, err := tx.Exec(ctx, `
		UPDATE media_folders
		SET name = $1, parent_id = $2, path = $3, version = version + 1, updated_by = $4, updated_at = $5
		WHERE id = $6 AND version = $7 AND deleted_at IS NULL
	`, newName, nullStr(newParent), newPath, actor, now, folderID, cur.Version)
	if err != nil {
		if isPGUniqueViolation(err) {
			return media.MediaFolder{}, media.ErrFolderNameConflict
		}
		return media.MediaFolder{}, err
	}
	if tag.RowsAffected() == 0 {
		return media.MediaFolder{}, media.ErrVersionMismatch
	}
	if oldPath != newPath {
		if _, err := tx.Exec(ctx, `
			UPDATE media_folders
			SET path = $1 || substring(path FROM char_length($2) + 1), updated_by = $3, updated_at = $4
			WHERE id <> $5 AND path LIKE $6
		`, newPath, oldPath, actor, now, folderID, oldPath+"/%"); err != nil {
			return media.MediaFolder{}, err
		}
	}

	cur.Name = newName
	cur.ParentID = newParent
	cur.Path = newPath
	cur.Version++
	cur.UpdatedAt = now
	return cur, tx.Commit(ctx)
}

func (r *PostgresRepository) SoftDeleteFolder(ctx context.Context, folderID string, expectedVersion *int64, actor string, now time.Time) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ver int64
	err = tx.QueryRow(ctx, `SELECT version FROM media_folders WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, folderID).Scan(&ver)
	if errors.Is(err, pgx.ErrNoRows) {
		return media.ErrFolderNotFound
	}
	if err != nil {
		return err
	}
	if expectedVersion != nil && *expectedVersion != ver {
		return media.ErrVersionMismatch
	}

	var hasChildren bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM media_folders WHERE parent_id = $1 AND deleted_at IS NULL)`, folderID).Scan(&hasChildren); err != nil {
		return err
	}
	if hasChildren {
		return media.ErrFolderNotEmpty
	}
	var hasAssets bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM media_assets WHERE folder_id = $1 AND deleted_at IS NULL)`, folderID).Scan(&hasAssets); err != nil {
		return err
	}
	if hasAssets {
		return media.ErrFolderNotEmpty
	}

	if _, err := tx.Exec(ctx, `
		UPDATE media_folders SET deleted_at = $1, version = version + 1, updated_by = $2, updated_at = $1 WHERE id = $3
	`, now, actor, folderID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *PostgresRepository) RestoreFolder(ctx context.Context, folderID string, targetParentID *string, actor string, now time.Time) (media.MediaFolder, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.MediaFolder{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var cur media.MediaFolder
	var owner, parentID *string
	err = tx.QueryRow(ctx, `
		SELECT id::text, owner, parent_id::text, name, path, version, created_at, updated_at
		FROM media_folders
		WHERE id = $1 AND deleted_at IS NOT NULL
		FOR UPDATE
	`, folderID).Scan(&cur.ID, &owner, &parentID, &cur.Name, &cur.Path, &cur.Version, &cur.CreatedAt, &cur.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return media.MediaFolder{}, media.ErrFolderNotFound
	}
	if err != nil {
		return media.MediaFolder{}, err
	}
	if owner != nil {
		cur.Owner = *owner
	}
	if parentID != nil {
		cur.ParentID = *parentID
	}

	newParent := cur.ParentID
	if targetParentID != nil {
		newParent = *targetParentID
	}
	parentPath := ""
	if newParent != "" {
		err = tx.QueryRow(ctx, `SELECT path FROM media_folders WHERE id = $1 AND deleted_at IS NULL`, newParent).Scan(&parentPath)
		if errors.Is(err, pgx.ErrNoRows) {
			return media.MediaFolder{}, media.ErrFolderNotFound
		}
		if err != nil {
			return media.MediaFolder{}, err
		}
	}
	newPath := strings.TrimRight(parentPath, "/") + "/" + cur.Name
	_, err = tx.Exec(ctx, `
		UPDATE media_folders
		SET deleted_at = NULL, parent_id = $1, path = $2, version = version + 1, updated_by = $3, updated_at = $4
		WHERE id = $5
	`, nullStr(newParent), newPath, actor, now, folderID)
	if err != nil {
		if isPGUniqueViolation(err) {
			return media.MediaFolder{}, media.ErrFolderNameConflict
		}
		return media.MediaFolder{}, err
	}
	cur.ParentID = newParent
	cur.Path = newPath
	cur.Version++
	cur.UpdatedAt = now
	return cur, tx.Commit(ctx)
}

func (r *PostgresRepository) ClaimFormatJob(ctx context.Context, workerID string, now, leaseUntil time.Time) (media.FormatJobRecord, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.FormatJobRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var job media.FormatJobRecord
	var owner *string
	err = tx.QueryRow(ctx, `
		SELECT f.id::text, f.asset_id::text, a.owner, f.name, f.status, a.visibility,
		       a.storage_key, a.checksum_sha256, a.byte_size, a.focal_x, a.focal_y,
		       f.policy_version, f.attempts
		FROM media_asset_formats f
		JOIN media_assets a ON a.id = f.asset_id
		WHERE f.status = 'PROCESSING'
		  AND (f.lease_until IS NULL OR f.lease_until < $1)
		  AND a.deleted_at IS NULL
		ORDER BY f.created_at ASC
		FOR UPDATE OF f SKIP LOCKED
		LIMIT 1
	`, now).Scan(
		&job.ID, &job.AssetID, &owner, &job.Name, &job.Status, &job.Visibility,
		&job.SourceKey, &job.SourceSHA256, &job.SourceSize, &job.FocalX, &job.FocalY,
		&job.PolicyVersion, &job.Attempts,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return media.FormatJobRecord{}, media.ErrNotFound
	}
	if err != nil {
		return media.FormatJobRecord{}, err
	}
	if owner != nil {
		job.Owner = *owner
	}
	job.Attempts++
	if _, err := tx.Exec(ctx, `
		UPDATE media_asset_formats
		SET lease_owner = $1, lease_until = $2, attempts = attempts + 1, updated_by = $1, updated_at = $3
		WHERE id = $4
	`, workerID, leaseUntil, now, job.ID); err != nil {
		return media.FormatJobRecord{}, err
	}
	return job, tx.Commit(ctx)
}

func (r *PostgresRepository) CompleteFormatJob(ctx context.Context, job media.FormatJobRecord, result media.FormatCompletion, now time.Time) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		UPDATE media_asset_formats
		SET status = 'READY', storage_key = $1, mime_type = $2, ext = $3, byte_size = $4, width = $5, height = $6,
		    error_message = '', lease_owner = NULL, lease_until = NULL, updated_by = 'service:media-api/format', updated_at = $7
		WHERE id = $8
	`, result.StorageKey, result.MIMEType, result.Ext, result.ByteSize, result.Width, result.Height, now, job.ID); err != nil {
		return err
	}
	if result.SourceWidth > 0 || result.SourceSHA256 != "" {
		if _, err := tx.Exec(ctx, `
			UPDATE media_assets
			SET width = CASE WHEN width = 0 AND $1 > 0 THEN $1 ELSE width END,
			    height = CASE WHEN height = 0 AND $2 > 0 THEN $2 ELSE height END,
			    checksum_sha256 = CASE WHEN checksum_sha256 = '' AND $3 <> '' THEN $3 ELSE checksum_sha256 END,
			    updated_at = $4
			WHERE id = $5
		`, result.SourceWidth, result.SourceHeight, result.SourceSHA256, now, job.AssetID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (r *PostgresRepository) FailFormatJob(ctx context.Context, job media.FormatJobRecord, errMsg string, now time.Time) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE media_asset_formats
		SET status = 'FAILED', error_message = $1, lease_owner = NULL, lease_until = NULL, updated_by = 'service:media-api/format', updated_at = $2
		WHERE id = $3
	`, errMsg, now, job.ID)
	return err
}

func (r *PostgresRepository) CreateOperation(ctx context.Context, op media.MediaOperation, idempotencyKeyHash, requestDigest, actor string) (media.MediaOperation, bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.MediaOperation{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if idempotencyKeyHash != "" {
		var existingID, existingDigest string
		err := tx.QueryRow(ctx, `SELECT id::text, COALESCE(request_digest,'') FROM media_operations WHERE idempotency_key_hash = $1`, idempotencyKeyHash).Scan(&existingID, &existingDigest)
		if err == nil {
			if existingDigest != requestDigest {
				return media.MediaOperation{}, false, media.ErrIdempotencyKeyReused
			}
			stored, getErr := getOperationTx(ctx, tx, existingID)
			if getErr != nil {
				return media.MediaOperation{}, false, getErr
			}
			return stored, true, tx.Commit(ctx)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return media.MediaOperation{}, false, err
		}
	}

	payloadJSON, _ := json.Marshal(op.Payload)
	_, err = tx.Exec(ctx, `
		INSERT INTO media_operations (
			id, kind, status, idempotency_key_hash, request_digest, payload, result,
			created_by, updated_by, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,'{}'::jsonb,$7,$8,$9,$10)
	`, op.ID, op.Kind, op.Status, nullStr(idempotencyKeyHash), nullStr(requestDigest), payloadJSON, actor, actor, op.CreatedAt, op.UpdatedAt)
	if err != nil {
		if isPGUniqueViolation(err) {
			return media.MediaOperation{}, false, media.ErrIdempotencyKeyReused
		}
		return media.MediaOperation{}, false, err
	}
	return op, false, tx.Commit(ctx)
}

func (r *PostgresRepository) GetOperation(ctx context.Context, operationID string) (media.MediaOperation, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.MediaOperation{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	op, err := getOperationTx(ctx, tx, operationID)
	if err != nil {
		return media.MediaOperation{}, err
	}
	return op, tx.Commit(ctx)
}

func getOperationTx(ctx context.Context, tx pgx.Tx, operationID string) (media.MediaOperation, error) {
	var op media.MediaOperation
	var payloadRaw, resultRaw []byte
	err := tx.QueryRow(ctx, `
		SELECT id::text, kind, status, payload, result, error_code, error_message, created_at, updated_at
		FROM media_operations
		WHERE id = $1
	`, operationID).Scan(&op.ID, &op.Kind, &op.Status, &payloadRaw, &resultRaw, &op.ErrorCode, &op.ErrorMessage, &op.CreatedAt, &op.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return media.MediaOperation{}, media.ErrNotFound
	}
	if err != nil {
		return media.MediaOperation{}, err
	}
	_ = json.Unmarshal(payloadRaw, &op.Payload)
	_ = json.Unmarshal(resultRaw, &op.Result)
	return op, nil
}

func (r *PostgresRepository) ClaimOperation(ctx context.Context, workerID string, now, leaseUntil time.Time) (media.MediaOperation, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return media.MediaOperation{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var op media.MediaOperation
	var payloadRaw, resultRaw []byte
	err = tx.QueryRow(ctx, `
		SELECT id::text, kind, status, payload, result, error_code, error_message, created_at, updated_at
		FROM media_operations
		WHERE (status = 'PENDING' OR (status = 'RUNNING' AND lease_until < $1))
		ORDER BY created_at ASC
		FOR UPDATE SKIP LOCKED
		LIMIT 1
	`, now).Scan(&op.ID, &op.Kind, &op.Status, &payloadRaw, &resultRaw, &op.ErrorCode, &op.ErrorMessage, &op.CreatedAt, &op.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return media.MediaOperation{}, media.ErrNotFound
	}
	if err != nil {
		return media.MediaOperation{}, err
	}
	_ = json.Unmarshal(payloadRaw, &op.Payload)
	_ = json.Unmarshal(resultRaw, &op.Result)
	if _, err := tx.Exec(ctx, `
		UPDATE media_operations
		SET status = 'RUNNING', lease_owner = $1, lease_until = $2, attempts = attempts + 1, updated_by = $1, updated_at = $3
		WHERE id = $4
	`, workerID, leaseUntil, now, op.ID); err != nil {
		return media.MediaOperation{}, err
	}
	op.Status = media.OpStatusRunning
	return op, tx.Commit(ctx)
}

func (r *PostgresRepository) CompleteOperation(ctx context.Context, operationID, status string, result map[string]any, errCode, errMsg string, now time.Time) error {
	resJSON, _ := json.Marshal(result)
	if result == nil {
		resJSON = []byte("{}")
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE media_operations
		SET status = $1, result = $2, error_code = $3, error_message = $4, lease_owner = NULL, lease_until = NULL, updated_by = 'service:media-api/purge', updated_at = $5
		WHERE id = $6
	`, status, resJSON, errCode, errMsg, now, operationID)
	return err
}

func (r *PostgresRepository) PurgeTrashAssets(ctx context.Context, assetIDs []string, deletedBefore *time.Time, all bool) ([]string, []string, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var query string
	var args []any
	switch {
	case all:
		query = `SELECT id::text, storage_key FROM media_assets WHERE deleted_at IS NOT NULL FOR UPDATE`
	case deletedBefore != nil:
		query = `SELECT id::text, storage_key FROM media_assets WHERE deleted_at IS NOT NULL AND deleted_at <= $1 FOR UPDATE`
		args = []any{*deletedBefore}
	case len(assetIDs) > 0:
		query = `SELECT id::text, storage_key FROM media_assets WHERE deleted_at IS NOT NULL AND id::text = ANY($1) FOR UPDATE`
		args = []any{assetIDs}
	default:
		return nil, nil, nil
	}

	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	var targetIDs []string
	var keys []string
	for rows.Next() {
		var id, key string
		if err := rows.Scan(&id, &key); err != nil {
			rows.Close()
			return nil, nil, err
		}
		targetIDs = append(targetIDs, id)
		if key != "" {
			keys = append(keys, key)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(targetIDs) == 0 {
		return nil, nil, tx.Commit(ctx)
	}

	fRows, err := tx.Query(ctx, `SELECT storage_key FROM media_asset_formats WHERE asset_id::text = ANY($1) AND storage_key <> ''`, targetIDs)
	if err != nil {
		return nil, nil, err
	}
	for fRows.Next() {
		var fKey string
		if err := fRows.Scan(&fKey); err != nil {
			fRows.Close()
			return nil, nil, err
		}
		keys = append(keys, fKey)
	}
	fRows.Close()

	if _, err := tx.Exec(ctx, `DELETE FROM media_assets WHERE id::text = ANY($1)`, targetIDs); err != nil {
		return nil, nil, err
	}
	return keys, targetIDs, tx.Commit(ctx)
}

func (r *PostgresRepository) PurgeTrashFolder(ctx context.Context, folderID string) ([]string, []string, []string, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		WITH RECURSIVE subtree AS (
			SELECT id FROM media_folders WHERE id = $1 AND deleted_at IS NOT NULL
			UNION ALL
			SELECT f.id FROM media_folders f JOIN subtree s ON f.parent_id = s.id WHERE f.deleted_at IS NOT NULL
		)
		SELECT id::text FROM subtree
	`, folderID)
	if err != nil {
		return nil, nil, nil, err
	}
	var folderIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		folderIDs = append(folderIDs, id)
	}
	rows.Close()
	if len(folderIDs) == 0 {
		return nil, nil, nil, media.ErrFolderNotFound
	}

	aRows, err := tx.Query(ctx, `SELECT id::text, storage_key FROM media_assets WHERE folder_id::text = ANY($1) AND deleted_at IS NOT NULL FOR UPDATE`, folderIDs)
	if err != nil {
		return nil, nil, nil, err
	}
	var assetIDs, keys []string
	for aRows.Next() {
		var id, key string
		if err := aRows.Scan(&id, &key); err != nil {
			aRows.Close()
			return nil, nil, nil, err
		}
		assetIDs = append(assetIDs, id)
		if key != "" {
			keys = append(keys, key)
		}
	}
	aRows.Close()
	if len(assetIDs) > 0 {
		fRows, err := tx.Query(ctx, `SELECT storage_key FROM media_asset_formats WHERE asset_id::text = ANY($1) AND storage_key <> ''`, assetIDs)
		if err != nil {
			return nil, nil, nil, err
		}
		for fRows.Next() {
			var k string
			if err := fRows.Scan(&k); err != nil {
				fRows.Close()
				return nil, nil, nil, err
			}
			keys = append(keys, k)
		}
		fRows.Close()
		if _, err := tx.Exec(ctx, `DELETE FROM media_assets WHERE id::text = ANY($1)`, assetIDs); err != nil {
			return nil, nil, nil, err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM media_folders WHERE id::text = ANY($1)`, folderIDs); err != nil {
		return nil, nil, nil, err
	}
	return keys, folderIDs, assetIDs, tx.Commit(ctx)
}

func nullStr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	v := strings.TrimSpace(s)
	return &v
}

func isPGUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
