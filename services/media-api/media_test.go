package main

import (
	"errors"
	"testing"

	"github.com/aittacms/services/services/media-api/internal/config"
)

func TestSafeInitializationDiagnosticRedactsSecrets(t *testing.T) {
	code, detail := safeInitializationDiagnostic(errors.New("connect postgres://user:secret@example.invalid/db"))
	if code != "service.initialization_failed" || detail != "" {
		t.Fatalf("generic error leaked: code=%q detail=%q", code, detail)
	}

	code, detail = safeInitializationDiagnostic(config.ErrProviderNotConfigured)
	if code != "storage.provider_not_configured" || detail != "" {
		t.Fatalf("sentinel diagnostic code=%q detail=%q", code, detail)
	}

	code, detail = safeInitializationDiagnostic(config.ErrUnsupportedProvider)
	if code != "storage.provider_unsupported" || detail != "" {
		t.Fatalf("sentinel diagnostic code=%q detail=%q", code, detail)
	}
}
