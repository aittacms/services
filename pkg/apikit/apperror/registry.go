package apperror

import "net/http"

const (
	CodeInvalidArgument          = "COMMON_INVALID_ARGUMENT"
	CodeValidationFailed         = "COMMON_VALIDATION_FAILED"
	CodeUnauthenticated          = "AUTH_UNAUTHENTICATED"
	CodeForbidden                = "AUTH_FORBIDDEN"
	CodeContextHookDenied        = "CONTEXT_HOOK_DENIED"
	CodeContextHookUnavailable   = "CONTEXT_HOOK_UNAVAILABLE"
	CodeIdempotencyConflict      = "COMMON_IDEMPOTENCY_CONFLICT"
	CodeIdempotencyInProgress    = "COMMON_IDEMPOTENCY_IN_PROGRESS"
	CodeVersionMismatch          = "COMMON_VERSION_MISMATCH"
	CodeInternalError            = "COMMON_INTERNAL_ERROR"
	CodeUpstreamProtocolError    = "COMMON_UPSTREAM_PROTOCOL_ERROR"
	CodeCOSUploadFailed          = "COS_UPLOAD_FAILED"
	CodeInvalidFile              = "INVALID_FILE"
	CodeInvalidMediaID           = "INVALID_MEDIA_ID"
	CodeInvalidMultipartForm     = "INVALID_MULTIPART_FORM"
	CodeInvalidOwner             = "INVALID_OWNER"
	CodeInvalidPurpose           = "INVALID_PURPOSE"
	CodeInvalidRequest           = "INVALID_REQUEST"
	CodeInvalidUploadTicket      = "INVALID_UPLOAD_TICKET"
	CodeMediaAssetQueryFailed    = "MEDIA_ASSET_QUERY_FAILED"
	CodeMediaAssetSaveFailed     = "MEDIA_ASSET_SAVE_FAILED"
	CodeMediaNotActive           = "MEDIA_NOT_ACTIVE"
	CodeMediaNotFound            = "MEDIA_NOT_FOUND"
	CodeMediaPreviewCopyFailed   = "MEDIA_PREVIEW_COPY_FAILED"
	CodeMediaSignedURLFailed     = "MEDIA_SIGNED_URL_FAILED"
	CodeServiceNotReady          = "SERVICE_NOT_READY"
	CodeCapabilityNotImplemented = "CAPABILITY_NOT_IMPLEMENTED"
	CodeFolderCycle              = "FOLDER_CYCLE"
	CodeFolderNameConflict       = "FOLDER_NAME_CONFLICT"
	CodeFolderNotEmpty           = "FOLDER_NOT_EMPTY"
	CodeFolderNotFound           = "FOLDER_NOT_FOUND"
	CodeIdempotencyKeyReused     = "IDEMPOTENCY_KEY_REUSED"
	CodePurgeScopeConflict       = "PURGE_SCOPE_CONFLICT"
	CodeResourcePurgeInProgress  = "RESOURCE_PURGE_IN_PROGRESS"
	CodeResourcePartiallyPurged  = "RESOURCE_PARTIALLY_PURGED"
	CodeAssetPurged              = "ASSET_PURGED"
	CodeUploadNotFound           = "UPLOAD_NOT_FOUND"
	CodeUploadExpired            = "UPLOAD_EXPIRED"
	CodeUploadObjectNotReady     = "UPLOAD_OBJECT_NOT_READY"
	CodeUploadContentMismatch    = "UPLOAD_CONTENT_MISMATCH"
	CodeUploadStateConflict      = "UPLOAD_STATE_CONFLICT"
)

// Definition is the immutable public description of one registered error.
type Definition struct {
	Code           string
	HTTPStatus     int
	DefaultMessage string
	Retryable      bool
	Owner          string
}

var registry = map[string]Definition{
	CodeInvalidArgument: {
		Code: CodeInvalidArgument, HTTPStatus: http.StatusBadRequest,
		DefaultMessage: "请求参数无效", Owner: "common",
	},
	CodeValidationFailed: {
		Code: CodeValidationFailed, HTTPStatus: http.StatusUnprocessableEntity,
		DefaultMessage: "请求校验失败", Owner: "common",
	},
	CodeUnauthenticated: {
		Code: CodeUnauthenticated, HTTPStatus: http.StatusUnauthorized,
		DefaultMessage: "未认证", Owner: "auth",
	},
	CodeForbidden: {
		Code: CodeForbidden, HTTPStatus: http.StatusForbidden,
		DefaultMessage: "无权执行此操作", Owner: "auth",
	},
	CodeContextHookDenied:      {Code: CodeContextHookDenied, HTTPStatus: http.StatusForbidden, DefaultMessage: "上下文策略拒绝请求", Owner: "access"},
	CodeContextHookUnavailable: {Code: CodeContextHookUnavailable, HTTPStatus: http.StatusServiceUnavailable, DefaultMessage: "上下文服务不可用", Retryable: true, Owner: "access"},
	CodeIdempotencyConflict: {
		Code: CodeIdempotencyConflict, HTTPStatus: http.StatusConflict,
		DefaultMessage: "幂等请求与已有请求冲突", Owner: "common",
	},
	CodeIdempotencyInProgress: {
		Code: CodeIdempotencyInProgress, HTTPStatus: http.StatusConflict,
		DefaultMessage: "幂等请求正在处理中", Retryable: true, Owner: "common",
	},
	CodeVersionMismatch: {
		Code: CodeVersionMismatch, HTTPStatus: http.StatusPreconditionFailed,
		DefaultMessage: "资源版本不匹配", Owner: "common",
	},
	CodeInternalError: {
		Code: CodeInternalError, HTTPStatus: http.StatusInternalServerError,
		DefaultMessage: "服务内部错误", Retryable: true, Owner: "common",
	},
	CodeUpstreamProtocolError: {
		Code: CodeUpstreamProtocolError, HTTPStatus: http.StatusBadGateway,
		DefaultMessage: "上游服务响应异常", Retryable: true, Owner: "common",
	},
	CodeCOSUploadFailed:          {Code: CodeCOSUploadFailed, HTTPStatus: http.StatusBadGateway, DefaultMessage: "媒体文件上传失败", Retryable: true, Owner: "domain"},
	CodeInvalidFile:              {Code: CodeInvalidFile, HTTPStatus: http.StatusBadRequest, DefaultMessage: "上传文件无效", Owner: "domain"},
	CodeInvalidMediaID:           {Code: CodeInvalidMediaID, HTTPStatus: http.StatusBadRequest, DefaultMessage: "媒体 ID 无效", Owner: "domain"},
	CodeInvalidMultipartForm:     {Code: CodeInvalidMultipartForm, HTTPStatus: http.StatusBadRequest, DefaultMessage: "上传表单无效", Owner: "domain"},
	CodeInvalidOwner:             {Code: CodeInvalidOwner, HTTPStatus: http.StatusBadRequest, DefaultMessage: "媒体归属无效", Owner: "domain"},
	CodeInvalidPurpose:           {Code: CodeInvalidPurpose, HTTPStatus: http.StatusBadRequest, DefaultMessage: "媒体用途无效", Owner: "domain"},
	CodeInvalidRequest:           {Code: CodeInvalidRequest, HTTPStatus: http.StatusBadRequest, DefaultMessage: "请求无效", Owner: "domain"},
	CodeInvalidUploadTicket:      {Code: CodeInvalidUploadTicket, HTTPStatus: http.StatusBadRequest, DefaultMessage: "上传凭证无效", Owner: "domain"},
	CodeMediaAssetQueryFailed:    {Code: CodeMediaAssetQueryFailed, HTTPStatus: http.StatusInternalServerError, DefaultMessage: "媒体记录查询失败", Retryable: true, Owner: "domain"},
	CodeMediaAssetSaveFailed:     {Code: CodeMediaAssetSaveFailed, HTTPStatus: http.StatusInternalServerError, DefaultMessage: "媒体记录保存失败", Retryable: true, Owner: "domain"},
	CodeMediaNotActive:           {Code: CodeMediaNotActive, HTTPStatus: http.StatusConflict, DefaultMessage: "媒体记录不可用", Owner: "domain"},
	CodeMediaNotFound:            {Code: CodeMediaNotFound, HTTPStatus: http.StatusNotFound, DefaultMessage: "媒体记录不存在", Owner: "domain"},
	CodeFolderNotFound:           {Code: CodeFolderNotFound, HTTPStatus: http.StatusNotFound, DefaultMessage: "目录不存在", Owner: "domain"},
	CodeMediaPreviewCopyFailed:   {Code: CodeMediaPreviewCopyFailed, HTTPStatus: http.StatusBadGateway, DefaultMessage: "媒体预览派生失败", Retryable: true, Owner: "domain"},
	CodeMediaSignedURLFailed:     {Code: CodeMediaSignedURLFailed, HTTPStatus: http.StatusBadGateway, DefaultMessage: "媒体访问地址签发失败", Retryable: true, Owner: "domain"},
	CodeServiceNotReady:          {Code: CodeServiceNotReady, HTTPStatus: http.StatusServiceUnavailable, DefaultMessage: "媒体服务尚未就绪", Retryable: true, Owner: "domain"},
	CodeCapabilityNotImplemented: {Code: CodeCapabilityNotImplemented, HTTPStatus: http.StatusNotImplemented, DefaultMessage: "能力尚未实现", Owner: "domain"},
	CodeFolderCycle:              {Code: CodeFolderCycle, HTTPStatus: http.StatusConflict, DefaultMessage: "目录移动会形成循环", Owner: "domain"},
	CodeFolderNameConflict:       {Code: CodeFolderNameConflict, HTTPStatus: http.StatusConflict, DefaultMessage: "同级目录名称冲突", Owner: "domain"},
	CodeFolderNotEmpty:           {Code: CodeFolderNotEmpty, HTTPStatus: http.StatusConflict, DefaultMessage: "目录非空", Owner: "domain"},
	CodeIdempotencyKeyReused:     {Code: CodeIdempotencyKeyReused, HTTPStatus: http.StatusConflict, DefaultMessage: "幂等键已绑定不同请求", Owner: "domain"},
	CodePurgeScopeConflict:       {Code: CodePurgeScopeConflict, HTTPStatus: http.StatusConflict, DefaultMessage: "永久清理范围存在活动任务", Owner: "domain"},
	CodeResourcePurgeInProgress:  {Code: CodeResourcePurgeInProgress, HTTPStatus: http.StatusConflict, DefaultMessage: "资源正在永久清理", Owner: "domain"},
	CodeResourcePartiallyPurged:  {Code: CodeResourcePartiallyPurged, HTTPStatus: http.StatusConflict, DefaultMessage: "资源已部分永久清理，无法恢复", Owner: "domain"},
	CodeAssetPurged:              {Code: CodeAssetPurged, HTTPStatus: http.StatusGone, DefaultMessage: "资产已永久清理", Owner: "domain"},
	CodeUploadNotFound:           {Code: CodeUploadNotFound, HTTPStatus: http.StatusNotFound, DefaultMessage: "上传会话不存在", Owner: "domain"},
	CodeUploadExpired:            {Code: CodeUploadExpired, HTTPStatus: http.StatusGone, DefaultMessage: "上传会话已过期", Owner: "domain"},
	CodeUploadObjectNotReady:     {Code: CodeUploadObjectNotReady, HTTPStatus: http.StatusConflict, DefaultMessage: "待确认的存储对象尚未上传完成", Retryable: true, Owner: "domain"},
	CodeUploadContentMismatch:    {Code: CodeUploadContentMismatch, HTTPStatus: http.StatusUnprocessableEntity, DefaultMessage: "已上传对象与签发声明不一致", Owner: "domain"},
	CodeUploadStateConflict:      {Code: CodeUploadStateConflict, HTTPStatus: http.StatusConflict, DefaultMessage: "上传会话当前状态不允许此操作", Owner: "domain"},
}

// Lookup returns a copy of the registered definition. The registry itself is
// private and cannot be modified by callers.
func Lookup(code string) (Definition, bool) {
	definition, ok := registry[code]
	return definition, ok
}
