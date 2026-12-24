package apperror

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/aittacms/services/pkg/apikit/apiresponse"
	"github.com/aittacms/services/pkg/apikit/tracing"
)

type failureEnvelope struct {
	Code    string        `json:"code"`
	Message string        `json:"message"`
	Data    any           `json:"data"`
	Details []ErrorDetail `json:"details,omitempty"`
	TraceID string        `json:"traceId"`
}

// WriteError emits the registered Failure envelope for err. Unknown errors,
// unknown codes, and malformed public details safely degrade to the internal
// error definition without serializing causes or raw error text.
func WriteError(ctx context.Context, writer http.ResponseWriter, err error) {
	definition, details := resolve(err)
	payload, marshalErr := json.Marshal(failureEnvelope{
		Code: definition.Code, Message: definition.DefaultMessage, Data: nil,
		Details: details, TraceID: tracing.TraceID(ctx),
	})
	if marshalErr != nil {
		// All fields reaching this point are strings and slices, so this branch is
		// defensive and intentionally exposes no marshal error to the client.
		definition, _ = Lookup(CodeInternalError)
		payload = []byte(`{"code":"COMMON_INTERNAL_ERROR","message":"服务内部错误","data":null,"traceId":"` + tracing.TraceID(ctx) + `"}`)
	}

	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Content-Language", "zh-CN")
	writer.Header().Set(tracing.TraceIDHeader, tracing.TraceID(ctx))
	tracing.SetResponseCode(ctx, definition.Code)
	writer.WriteHeader(definition.HTTPStatus)
	_, _ = writer.Write(payload)
}

func resolve(err error) (Definition, []ErrorDetail) {
	var paginationErr *apiresponse.PaginationValidationError
	if errors.As(err, &paginationErr) && paginationErr != nil {
		definition, _ := Lookup(CodeValidationFailed)
		return definition, []ErrorDetail{{
			Type: DetailValidation, Field: paginationErr.Field, Reason: paginationErr.Reason,
			Message: definition.DefaultMessage,
		}}
	}

	var appErr *AppError
	if errors.As(err, &appErr) && appErr != nil {
		definition, known := Lookup(appErr.Code)
		if known && validDetails(appErr.Details) {
			return definition, append([]ErrorDetail(nil), appErr.Details...)
		}
	}
	definition, _ := Lookup(CodeInternalError)
	return definition, nil
}
