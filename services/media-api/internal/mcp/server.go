package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/aittacms/services/services/media-api/internal/auth"
	"github.com/aittacms/services/services/media-api/internal/media"
)

const protocolVersion = "2025-03-26"

type Server struct {
	OpenAPI    []byte
	SwaggerURL string
	Ready      func() map[string]any
	Metrics    func() map[string]any
	Media      *media.Service
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func principalToMedia(p auth.PrincipalContext) media.Principal {
	return media.Principal{
		Owner:        p.Owner,
		Actor:        p.Actor,
		WorkspaceID:  p.WorkspaceID,
		TenantID:     p.TenantID,
		BusinessType: p.BusinessType,
		BusinessID:   p.BusinessID,
	}
}

func systemTools(server Server) []any {
	emptyInput := map[string]any{"type": "object", "additionalProperties": false}
	tools := []any{
		map[string]any{"name": "media_get_health", "description": "Read media-api liveness", "inputSchema": emptyInput, "annotations": map[string]any{"readOnlyHint": true}},
		map[string]any{"name": "media_get_readiness", "description": "Read dependency readiness", "inputSchema": emptyInput, "annotations": map[string]any{"readOnlyHint": true}},
		map[string]any{"name": "media_get_metrics", "description": "Read bounded service metrics", "inputSchema": emptyInput, "annotations": map[string]any{"readOnlyHint": true}},
	}
	if server.Media != nil {
		tools = append(tools, mediaTools()...)
	}
	return tools
}

func resources() []any {
	return []any{
		map[string]any{"uri": "media://openapi", "name": "Runtime OpenAPI", "mimeType": "application/json"},
		map[string]any{"uri": "media://swagger", "name": "Swagger UI", "mimeType": "text/uri-list"},
		map[string]any{"uri": "media://capabilities", "name": "Media Library Capabilities", "mimeType": "application/json"},
	}
}

func readResource(ctx context.Context, server Server, uri string) (string, string, bool) {
	switch uri {
	case "media://openapi":
		return string(server.OpenAPI), "application/json", true
	case "media://swagger":
		return server.SwaggerURL, "text/uri-list", true
	case "media://capabilities":
		payload := map[string]any{
			"uploadFlow": []string{
				"1. Call media_create_uploads with item metadata (returns uploadId, baseURL, and short-lived presigned PUT URLs/parts)",
				"2. Upload file bytes directly via HTTP PUT to each item.upload.url (or multipart part.url)",
				"3. Call media_complete_uploads with uploadId (and optional items) to verify and create MediaAssets",
			},
			"forbidden": []string{"media:purge", "trash permanent deletion", "generic HTTP proxy"},
		}
		if server.Media != nil {
			payload["capabilities"] = server.Media.Capabilities(ctx)
		}
		b, _ := json.Marshal(payload)
		return string(b), "application/json", true
	default:
		return "", "", false
	}
}

func callTool(ctx context.Context, server Server, principal auth.PrincipalContext, raw json.RawMessage) any {
	var params toolCallParams
	if json.Unmarshal(raw, &params) != nil || params.Name == "" {
		return toolFailure("MCP_INVALID_ARGUMENT", "工具参数无效")
	}
	if IsForbiddenCapability(params.Name) {
		return toolFailure("MCP_CAPABILITY_NOT_AVAILABLE", "MCP 不提供永久删除或通用代理能力")
	}
	switch params.Name {
	case "media_get_health":
		return toolResult("OK", "success", map[string]any{"status": "ok", "service": "media-api"}, false)
	case "media_get_readiness":
		if !principal.HasScope("media:ops") {
			return toolFailure("AUTH_FORBIDDEN", "无权执行此操作")
		}
		if server.Ready != nil {
			return toolResult("OK", "success", server.Ready(), false)
		}
		return toolResult("OK", "success", map[string]any{"status": "ready"}, false)
	case "media_get_metrics":
		if !principal.HasScope("media:ops") {
			return toolFailure("AUTH_FORBIDDEN", "无权执行此操作")
		}
		if server.Metrics != nil {
			return toolResult("OK", "success", server.Metrics(), false)
		}
		return toolResult("OK", "success", map[string]any{"media_api_up": 1}, false)
	}
	if server.Media == nil {
		return toolFailure("MCP_CAPABILITY_NOT_AVAILABLE", "媒体服务不可用")
	}
	return callMediaTool(ctx, server.Media, principal, params)
}

func decodeStrict(raw json.RawMessage, target any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(target)
}

func toolFailure(code, message string) any {
	return toolResult(code, message, nil, true)
}

func toolResult(code, message string, data any, isError bool) any {
	structured := map[string]any{
		"code":      code,
		"message":   message,
		"data":      data,
		"transport": "mcp",
	}
	text := message
	if !isError {
		if b, err := json.Marshal(data); err == nil && len(b) > 0 && string(b) != "null" {
			text = string(b)
		} else {
			text = "ok"
		}
	}
	return map[string]any{
		"content":           []any{map[string]any{"type": "text", "text": text}},
		"structuredContent": structured,
		"isError":           isError,
	}
}

func IsForbiddenCapability(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "purge") || strings.Contains(lower, "proxy")
}

func originBoundary(next http.Handler) http.Handler {
	return http.NewCrossOriginProtection().Handler(next)
}
