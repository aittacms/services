package localstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
)

const ObjectsRoutePrefix = "/storage/v1/objects"

// ObjectPutHandler serves presigned single PUT and multipart part PUT requests
// for the built-in local object store.
func ObjectPutHandler(engine *Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if engine == nil {
			writeStorageError(w, http.StatusServiceUnavailable, "STORAGE_UNAVAILABLE", "local storage engine is unavailable")
			return
		}
		if r.Method != http.MethodPut {
			w.Header().Set("Allow", http.MethodPut)
			writeStorageError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		rawKey := strings.TrimPrefix(r.URL.Path, ObjectsRoutePrefix+"/")
		_, _, key, err := CleanKey(rawKey)
		if err != nil {
			writeStorageError(w, http.StatusBadRequest, "INVALID_KEY", "invalid storage object key")
			return
		}
		q := r.URL.Query()
		if q.Get("uploadId") != "" || q.Get("partNumber") != "" {
			claims, err := engine.Signer().VerifyPartPut(key, q, engine.Now())
			if err != nil {
				status := http.StatusForbidden
				if errors.Is(err, ErrExpiredSignature) {
					status = http.StatusForbidden
				}
				writeStorageError(w, status, "INVALID_SIGNATURE", err.Error())
				return
			}
			if r.ContentLength >= 0 && r.ContentLength != claims.SizeBytes {
				writeStorageError(w, http.StatusBadRequest, "SIZE_MISMATCH", "content-length does not match signed part size")
				return
			}
			part, err := engine.PutPartStream(r.Context(), key, claims.ProviderUploadID, claims.PartNumber, r.Body, claims.SizeBytes)
			if err != nil {
				switch {
				case errors.Is(err, ErrUploadNotFound):
					writeStorageError(w, http.StatusNotFound, "UPLOAD_NOT_FOUND", "multipart upload does not exist")
				case errors.Is(err, ErrSizeMismatch):
					writeStorageError(w, http.StatusBadRequest, "SIZE_MISMATCH", "uploaded part size does not match signed size")
				default:
					writeStorageError(w, http.StatusInternalServerError, "UPLOAD_FAILED", "failed to persist upload part")
				}
				return
			}
			w.Header().Set("ETag", fmt.Sprintf("%q", part.ETag))
			w.Header().Set("X-Content-SHA256", part.SHA256)
			w.Header().Set("X-Content-Size", fmt.Sprintf("%d", part.Size))
			w.WriteHeader(http.StatusOK)
			return
		}

		claims, err := engine.Signer().VerifySinglePut(key, q, engine.Now())
		if err != nil {
			writeStorageError(w, http.StatusForbidden, "INVALID_SIGNATURE", err.Error())
			return
		}
		if r.ContentLength >= 0 && r.ContentLength != claims.SizeBytes {
			writeStorageError(w, http.StatusBadRequest, "SIZE_MISMATCH", "content-length does not match signed object size")
			return
		}
		if reqCT := strings.TrimSpace(r.Header.Get("Content-Type")); reqCT != "" {
			reqMedia := strings.ToLower(strings.TrimSpace(strings.Split(reqCT, ";")[0]))
			signedMedia := strings.ToLower(strings.TrimSpace(strings.Split(claims.ContentType, ";")[0]))
			if reqMedia != signedMedia {
				writeStorageError(w, http.StatusForbidden, "CONTENT_TYPE_MISMATCH", "content-type does not match signed policy")
				return
			}
		}
		meta, err := engine.PutSingleStream(r.Context(), key, claims.ContentType, claims.ContentDisposition, r.Body, claims.SizeBytes)
		if err != nil {
			if errors.Is(err, ErrSizeMismatch) {
				writeStorageError(w, http.StatusBadRequest, "SIZE_MISMATCH", "uploaded body size does not match signed size")
				return
			}
			writeStorageError(w, http.StatusInternalServerError, "UPLOAD_FAILED", "failed to store object")
			return
		}
		w.Header().Set("ETag", fmt.Sprintf("%q", meta.ETag))
		w.Header().Set("X-Content-SHA256", meta.SHA256)
		w.Header().Set("X-Content-Size", fmt.Sprintf("%d", meta.Size))
		w.WriteHeader(http.StatusOK)
	}
}

// PublicReadHandler serves localstore objects under engine.PublicPath() with
// Range/ETag support, private read signature checks, and XSS sandbox headers.
func PublicReadHandler(engine *Engine) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if engine == nil || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			http.NotFound(w, r)
			return
		}
		prefix := engine.PublicPath()
		if r.URL.Path != prefix && !strings.HasPrefix(r.URL.Path, prefix+"/") {
			http.NotFound(w, r)
			return
		}
		rawKey := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, prefix), "/")
		visibility, filename, key, err := CleanKey(rawKey)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		var signedDisp string
		if visibility == "private" {
			claims, verifyErr := engine.Signer().VerifyRead(key, r.URL.Query(), engine.Now())
			if verifyErr != nil {
				writeStorageError(w, http.StatusForbidden, "INVALID_SIGNATURE", "missing or invalid read signature")
				return
			}
			signedDisp = claims.ContentDisposition
		}
		file, meta, err := engine.Open(r.Context(), key)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		stat, err := file.Stat()
		if err != nil {
			http.NotFound(w, r)
			return
		}

		w.Header().Set("X-Content-Type-Options", "nosniff")
		if visibility == "private" {
			w.Header().Set("Cache-Control", "private, max-age=60")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		if meta.ETag != "" {
			w.Header().Set("ETag", fmt.Sprintf("%q", meta.ETag))
		}
		if meta.ContentType != "" {
			w.Header().Set("Content-Type", meta.ContentType)
		}
		if IsDangerousInlineType(meta.ContentType, filename) {
			w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(filename)))
		} else if signedDisp != "" {
			w.Header().Set("Content-Disposition", signedDisp)
		} else if meta.ContentDisposition != "" {
			w.Header().Set("Content-Disposition", meta.ContentDisposition)
		}

		http.ServeContent(w, r, filename, stat.ModTime(), file)
	})
}

func writeStorageError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":    code,
		"message": message,
	})
}
