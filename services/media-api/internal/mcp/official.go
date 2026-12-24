package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aittacms/services/services/media-api/internal/auth"
)

func OfficialHandler(config Server) http.Handler {
	sdkServer := mcp.NewServer(&mcp.Implementation{Name: "media-api", Version: protocolVersion}, nil)
	for _, descriptor := range systemTools(config) {
		entry, ok := descriptor.(map[string]any)
		if !ok {
			continue
		}
		name, _ := entry["name"].(string)
		description, _ := entry["description"].(string)
		inputSchema := entry["inputSchema"]
		annotations := officialToolAnnotations(entry["annotations"])
		toolName := name
		mcp.AddTool(sdkServer, &mcp.Tool{
			Name:        toolName,
			Description: description,
			InputSchema: inputSchema,
			Annotations: annotations,
		}, func(ctx context.Context, req *mcp.CallToolRequest, input map[string]any) (*mcp.CallToolResult, any, error) {
			principal, ok := auth.PrincipalFromContext(ctx)
			if !ok {
				return nil, nil, fmt.Errorf("missing access principal context")
			}
			params := officialDispatchParams(toolName, input)
			value := callTool(ctx, config, principal, params)
			return officialToolResult(value), nil, nil
		})
	}
	for _, descriptor := range resources() {
		entry := descriptor.(map[string]any)
		uri := entry["uri"].(string)
		name := entry["name"].(string)
		mime := entry["mimeType"].(string)
		resourceURI := uri
		sdkServer.AddResource(&mcp.Resource{URI: resourceURI, Name: name, MIMEType: mime}, func(ctx context.Context, request *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			text, resMIME, ok := readResource(ctx, config, request.Params.URI)
			if !ok {
				return nil, mcp.ResourceNotFoundError(request.Params.URI)
			}
			return &mcp.ReadResourceResult{
				Contents: []*mcp.ResourceContents{{URI: resourceURI, MIMEType: resMIME, Text: text}},
			}, nil
		})
	}
	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return sdkServer }, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
	})
	return originBoundary(streamable)
}

func officialDispatchParams(name string, input map[string]any) json.RawMessage {
	if input == nil {
		input = map[string]any{}
	}
	arguments, _ := json.Marshal(input)
	params, _ := json.Marshal(map[string]any{"name": name, "arguments": json.RawMessage(arguments)})
	return params
}

func officialToolAnnotations(value any) *mcp.ToolAnnotations {
	if value == nil {
		return nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var annotations mcp.ToolAnnotations
	if json.Unmarshal(encoded, &annotations) != nil {
		return nil
	}
	return &annotations
}

func officialToolResult(value any) *mcp.CallToolResult {
	result := &mcp.CallToolResult{}
	internal, ok := value.(map[string]any)
	if !ok {
		result.StructuredContent = value
		return result
	}
	result.StructuredContent = internal["structuredContent"]
	result.IsError, _ = internal["isError"].(bool)
	if content, ok := internal["content"].([]any); ok {
		for _, raw := range content {
			entry, _ := raw.(map[string]any)
			if entry["type"] == "text" {
				if text, ok := entry["text"].(string); ok {
					result.Content = append(result.Content, &mcp.TextContent{Text: text})
				}
			}
		}
	}
	return result
}
