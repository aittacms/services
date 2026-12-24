package apiresponse

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/aittacms/services/pkg/apikit/tracing"
)

// Stream writes a caller-declared non-JSON stream without an envelope. If the
// copy fails after headers are committed, the error is returned unchanged in
// protocol terms: this function never attempts to write a JSON Failure.
func Stream(ctx context.Context, writer http.ResponseWriter, declaredContentType string, source io.Reader) error {
	return writeNonJSON(ctx, writer, declaredContentType, source)
}

// Download writes caller-provided download bytes without an envelope. Callers
// may set a safely constructed Content-Disposition header before invoking it.
func Download(ctx context.Context, writer http.ResponseWriter, declaredContentType string, source io.Reader) error {
	return writeNonJSON(ctx, writer, declaredContentType, source)
}

func writeNonJSON(ctx context.Context, writer http.ResponseWriter, declaredContentType string, source io.Reader) error {
	if declaredContentType == "" {
		return errors.New("apiresponse: declared Content-Type is required")
	}
	if strings.ContainsAny(declaredContentType, "\r\n") {
		return errors.New("apiresponse: declared Content-Type contains a line break")
	}
	if source == nil {
		return errors.New("apiresponse: source is required")
	}

	writer.Header().Set("Content-Type", declaredContentType)
	setTraceHeader(ctx, writer)
	tracing.SetResponseCode(ctx, successCode)
	writer.WriteHeader(http.StatusOK)
	if _, err := io.Copy(writer, source); err != nil {
		return fmt.Errorf("apiresponse: copy non-JSON response: %w", err)
	}
	return nil
}
