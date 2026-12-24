package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"
)

var httpMethods = map[string]struct{}{
	"get": {}, "post": {}, "put": {}, "patch": {}, "delete": {},
	"options": {}, "head": {}, "trace": {},
}

func main() {
	check := flag.Bool("check", false, "fail when generated OpenAPI files are stale")
	root := flag.String("root", ".", "media-api module root")
	flag.Parse()
	if err := run(filepath.Clean(*root), *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(root string, check bool) error {
	rawPath := filepath.Join(root, "openapi", "raw", "media-api.openapi.yaml")
	overlayPath := filepath.Join(root, "docs", "openapi.media-overlay.json")
	raw, err := readYAML(rawPath)
	if err != nil {
		return err
	}
	overlay, err := readJSON(overlayPath)
	if err != nil {
		return err
	}
	if raw["openapi"] != "3.1.0" {
		return fmt.Errorf("%s: expected OpenAPI 3.1.0", rawPath)
	}
	if err := validateOverlay(raw, overlay); err != nil {
		return err
	}
	stripPluginEmptyRequestBodies(raw)

	result := deepMerge(raw, overlay)
	result["openapi"] = "3.1.0"
	components := mustMap(result, "components")
	overlayComponents := mustMap(overlay, "components")
	components["securitySchemes"] = clone(mustMap(overlayComponents, "securitySchemes"))

	jsonBytes, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	jsonBytes = append(jsonBytes, '\n')
	yamlBytes, err := yaml.Marshal(result)
	if err != nil {
		return err
	}
	targets := []target{
		{filepath.Join(root, "docs", "media-api.json"), jsonBytes},
		{filepath.Join(root, "docs", "media-api.yaml"), yamlBytes},
		{filepath.Join(root, "internal", "handler", "openapi.json"), jsonBytes},
	}
	for _, target := range targets {
		if check {
			if err := checkFile(target.path, target.data); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target.path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target.path, target.data, 0o644); err != nil {
			return err
		}
		fmt.Printf("generated %s\n", relative(root, target.path))
	}
	return nil
}

type target struct {
	path string
	data []byte
}

func readYAML(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var value map[string]any
	if err := yaml.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return value, nil
}

func readJSON(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return value, nil
}

func deepMerge(base, patch map[string]any) map[string]any {
	merged := clone(base).(map[string]any)
	for key, patchValue := range patch {
		baseMap, baseOK := merged[key].(map[string]any)
		patchMap, patchOK := patchValue.(map[string]any)
		if baseOK && patchOK {
			merged[key] = deepMerge(baseMap, patchMap)
		} else {
			merged[key] = clone(patchValue)
		}
	}
	return merged
}

func clone(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			result[key] = clone(item)
		}
		return result
	case []any:
		result := make([]any, len(typed))
		for index, item := range typed {
			result[index] = clone(item)
		}
		return result
	default:
		return value
	}
}

func validateOverlay(raw, overlay map[string]any) error {
	allowedTopLevel := stringSet("servers", "security", "paths", "components")
	for field := range overlay {
		if _, ok := allowedTopLevel[field]; !ok {
			return fmt.Errorf("media overlay must not own top-level field %q", field)
		}
	}

	rawPaths := mustMap(raw, "paths")
	for path, pathPatchValue := range mustMap(overlay, "paths") {
		rawPathValue, ok := rawPaths[path]
		if !ok {
			return fmt.Errorf("media overlay introduces unknown path %q", path)
		}
		rawPath, ok := rawPathValue.(map[string]any)
		if !ok {
			return fmt.Errorf("raw OpenAPI path %q is not an object", path)
		}
		pathPatch, ok := pathPatchValue.(map[string]any)
		if !ok {
			return fmt.Errorf("media overlay path %q is not an object", path)
		}
		for method, operationPatchValue := range pathPatch {
			if _, ok := httpMethods[method]; !ok {
				return fmt.Errorf("media overlay must not own path-level field %q on %s", method, path)
			}
			if _, ok := rawPath[method]; !ok {
				return fmt.Errorf("media overlay introduces unknown operation %s %s", method, path)
			}
			operationPatch, ok := operationPatchValue.(map[string]any)
			if !ok {
				return fmt.Errorf("media overlay operation %s %s is not an object", method, path)
			}
			for field := range operationPatch {
				if !overlayOperationFieldAllowed(path, method, field) {
					return fmt.Errorf("media overlay must not own operation field %q on %s %s", field, method, path)
				}
			}
		}
	}

	components := mustMap(overlay, "components")
	allowedGroups := stringSet("securitySchemes", "responses", "schemas")
	for group := range components {
		if _, ok := allowedGroups[group]; !ok {
			return fmt.Errorf("media overlay must not own component group %q", group)
		}
	}
	if err := validateNamedComponents(components, "securitySchemes", stringSet("mediaKey", "projectUserBearer")); err != nil {
		return err
	}
	if err := validateNamedComponents(components, "responses", stringSet("Error")); err != nil {
		return err
	}
	return validateNamedComponents(components, "schemas", stringSet("JSONRPCRequest", "ErrorEnvelope"))
}

func overlayOperationFieldAllowed(path, method, field string) bool {
	if field == "responses" {
		return true
	}
	operation := method + " " + path
	switch field {
	case "security":
		return operation == "get /v1/media/healthz" ||
			operation == "get /v1/media/openapi.json" ||
			operation == "get /v1/media/swagger/"
	case "description":
		return operation == "post /v1/media/mcp"
	case "parameters":
		return operation == "post /v1/media/mcp"
	case "requestBody":
		return operation == "post /v1/media/mcp"
	default:
		return false
	}
}

func validateNamedComponents(components map[string]any, group string, allowed map[string]struct{}) error {
	values, ok := components[group].(map[string]any)
	if !ok {
		return fmt.Errorf("media overlay component group %q is missing or is not an object", group)
	}
	for name := range values {
		if _, ok := allowed[name]; !ok {
			return fmt.Errorf("media overlay must not own %s component %q", group, name)
		}
	}
	return nil
}

func stringSet(values ...string) map[string]struct{} {
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		result[value] = struct{}{}
	}
	return result
}

func stripPluginEmptyRequestBodies(document map[string]any) {
	for _, pathValue := range mustMap(document, "paths") {
		path, ok := pathValue.(map[string]any)
		if !ok {
			continue
		}
		for method, operationValue := range path {
			if _, ok := httpMethods[method]; !ok {
				continue
			}
			operation, ok := operationValue.(map[string]any)
			if !ok {
				continue
			}
			if requestBodyHasOnlyEmptyJSONSchema(document, operation["requestBody"]) {
				delete(operation, "requestBody")
			}
		}
	}
}

func requestBodyHasOnlyEmptyJSONSchema(document map[string]any, value any) bool {
	requestBody, ok := value.(map[string]any)
	if !ok {
		return false
	}
	if ref, ok := requestBody["$ref"].(string); ok {
		const prefix = "#/components/requestBodies/"
		if len(ref) <= len(prefix) || ref[:len(prefix)] != prefix {
			return false
		}
		requestBodies := mustMap(mustMap(document, "components"), "requestBodies")
		requestBody, ok = requestBodies[ref[len(prefix):]].(map[string]any)
		if !ok {
			return false
		}
	}
	content, ok := requestBody["content"].(map[string]any)
	if !ok || len(content) != 1 {
		return false
	}
	mediaType, ok := content["application/json"].(map[string]any)
	if !ok {
		return false
	}
	schema, ok := mediaType["schema"].(map[string]any)
	if !ok {
		return false
	}
	if ref, ok := schema["$ref"].(string); ok {
		const prefix = "#/components/schemas/"
		if len(ref) <= len(prefix) || ref[:len(prefix)] != prefix {
			return false
		}
		schemas := mustMap(mustMap(document, "components"), "schemas")
		schema, ok = schemas[ref[len(prefix):]].(map[string]any)
		if !ok {
			return false
		}
	}
	properties, hasProperties := schema["properties"].(map[string]any)
	return !hasProperties || len(properties) == 0
}

func mustMap(value map[string]any, key string) map[string]any {
	result, ok := value[key].(map[string]any)
	if !ok {
		panic(fmt.Sprintf("OpenAPI field %q is missing or is not an object", key))
	}
	return result
}

func checkFile(path string, expected []byte) error {
	actual, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("missing generated file %s: %w", path, err)
	}
	if string(actual) != string(expected) {
		return fmt.Errorf("generated file is stale: %s", path)
	}
	return nil
}

func relative(root, path string) string {
	value, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return value
}
