// Package apiresponse writes the shared HTTP response envelope.
package apiresponse

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/aittacms/services/pkg/apikit/tracing"
)

const (
	successCode     = "OK"
	successMessage  = "success"
	contentType     = "application/json; charset=utf-8"
	contentLanguage = "zh-CN"
)

// AcceptedTask is the standard payload for an asynchronously accepted task.
type AcceptedTask struct {
	TaskID string `json:"taskId"`
	Status string `json:"status"`
}

type successEnvelope struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data"`
	Meta    any    `json:"meta,omitempty"`
	TraceID string `json:"traceId"`
}

type pageMeta struct {
	Pagination PaginationMeta `json:"pagination"`
}

// OK writes a 200 success envelope.
func OK(ctx context.Context, writer http.ResponseWriter, data any) {
	writeSuccess(ctx, writer, http.StatusOK, data, nil)
}

// Created writes a 201 success envelope and its canonical resource location.
func Created(ctx context.Context, writer http.ResponseWriter, location string, data any) {
	writer.Header().Set("Location", location)
	writeSuccess(ctx, writer, http.StatusCreated, data, nil)
}

// Accepted writes a 202 success envelope. Callers should use AcceptedTask for
// the standard task ID and initial status payload.
func Accepted(ctx context.Context, writer http.ResponseWriter, data any) {
	writeSuccess(ctx, writer, http.StatusAccepted, data, nil)
}

// Page writes a 200 success envelope with page-number pagination metadata.
func Page(ctx context.Context, writer http.ResponseWriter, data any, meta PaginationMeta) {
	writeSuccess(ctx, writer, http.StatusOK, data, pageMeta{Pagination: meta})
}

// NoContent writes a strict 204 response with no body.
func NoContent(ctx context.Context, writer http.ResponseWriter) {
	setTraceHeader(ctx, writer)
	tracing.SetResponseCode(ctx, successCode)
	writer.WriteHeader(http.StatusNoContent)
}

func writeSuccess(ctx context.Context, writer http.ResponseWriter, status int, data, meta any) {
	payload, err := json.Marshal(successEnvelope{
		Code: successCode, Message: successMessage, Data: data, Meta: meta,
		TraceID: tracing.TraceID(ctx),
	})
	if err != nil {
		panic(fmt.Errorf("apiresponse: encode success envelope: %w", err))
	}
	setJSONHeaders(ctx, writer)
	tracing.SetResponseCode(ctx, successCode)
	writer.WriteHeader(status)
	_, _ = writer.Write(payload)
}

func setJSONHeaders(ctx context.Context, writer http.ResponseWriter) {
	writer.Header().Set("Content-Type", contentType)
	writer.Header().Set("Content-Language", contentLanguage)
	setTraceHeader(ctx, writer)
}

func setTraceHeader(ctx context.Context, writer http.ResponseWriter) {
	writer.Header().Set(tracing.TraceIDHeader, tracing.TraceID(ctx))
}
