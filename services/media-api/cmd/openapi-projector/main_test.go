package main

import (
	"strings"
	"testing"
)

func TestValidateOverlayAllowsOnlyProtocolPatchSubset(t *testing.T) {
	raw := map[string]any{
		"paths": map[string]any{
			"/v1/media/uploads": map[string]any{
				"post": map[string]any{"operationId": "CreateUploads"},
			},
		},
	}
	overlay := validOverlayFixture()
	overlay["paths"] = map[string]any{
		"/v1/media/uploads": map[string]any{
			"post": map[string]any{
				"responses": map[string]any{"201": map[string]any{"description": "created"}},
			},
		},
	}
	if err := validateOverlay(raw, overlay); err != nil {
		t.Fatalf("valid protocol-only overlay rejected: %v", err)
	}
}

func TestValidateOverlayRejectsBusinessOwnershipFields(t *testing.T) {
	raw := map[string]any{
		"paths": map[string]any{
			"/v1/media/uploads": map[string]any{"post": map[string]any{}},
		},
	}

	tests := []struct {
		name    string
		mutate  func(map[string]any)
		message string
	}{
		{
			name: "top-level info",
			mutate: func(overlay map[string]any) {
				overlay["info"] = map[string]any{"title": "second source"}
			},
			message: `top-level field "info"`,
		},
		{
			name: "operation id",
			mutate: func(overlay map[string]any) {
				overlay["paths"] = map[string]any{
					"/v1/media/uploads": map[string]any{
						"post": map[string]any{"operationId": "shadowUpload"},
					},
				}
			},
			message: `operation field "operationId"`,
		},
		{
			name: "business schema",
			mutate: func(overlay map[string]any) {
				components := overlay["components"].(map[string]any)
				components["schemas"].(map[string]any)["Asset"] = map[string]any{"type": "object"}
			},
			message: `schemas component "Asset"`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			overlay := validOverlayFixture()
			test.mutate(overlay)
			err := validateOverlay(raw, overlay)
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Fatalf("expected error containing %q, got %v", test.message, err)
			}
		})
	}
}

func validOverlayFixture() map[string]any {
	return map[string]any{
		"paths": map[string]any{},
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"mediaKey":          map[string]any{"type": "apiKey"},
				"projectUserBearer": map[string]any{"type": "http"},
			},
			"responses": map[string]any{
				"Error": map[string]any{"description": "error"},
			},
			"schemas": map[string]any{
				"JSONRPCRequest": map[string]any{"type": "object"},
				"ErrorEnvelope":  map[string]any{"type": "object"},
			},
		},
	}
}
