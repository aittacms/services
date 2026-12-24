package media

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aittacms/services/services/media-api/internal/config"
)

var reservedCustomKeys = map[string]bool{
	"id": true, "mimeType": true, "mediaType": true, "sizeBytes": true, "byteSize": true,
	"checksumSha256": true, "hash": true, "ext": true, "objectKey": true, "storageKey": true,
	"url": true, "locator": true, "etag": true, "provider": true, "version": true,
}

func ValidateCustomFields(cfg config.CustomFieldsConfig, raw map[string]any, enforceRequired bool) (map[string]any, error) {
	fields := cloneAnyMap(raw)
	if len(fields) > 64 {
		return nil, fmt.Errorf("%w: too many customFields keys (max 64)", ErrValidationFailed)
	}
	encoded, err := json.Marshal(fields)
	if err != nil || len(encoded) > 16*1024 {
		return nil, fmt.Errorf("%w: customFields exceeds 16KB JSON limit", ErrValidationFailed)
	}
	if err := walkCustomValue(fields, 1); err != nil {
		return nil, err
	}

	defs := make(map[string]config.CustomFieldDefinition, len(cfg.Definitions))
	for _, d := range cfg.Definitions {
		defs[d.Name] = d
	}

	if cfg.Strict {
		for k := range fields {
			if _, ok := defs[k]; !ok {
				return nil, fmt.Errorf("%w: undeclared customField %q in strict mode", ErrValidationFailed, k)
			}
		}
	}

	for name, def := range defs {
		val, present := fields[name]
		if !present || val == nil {
			if enforceRequired && def.Required {
				return nil, fmt.Errorf("%w: required customField %q is missing", ErrValidationFailed, name)
			}
			continue
		}
		if err := validateFieldAgainstDef(def, val); err != nil {
			return nil, err
		}
	}
	return fields, nil
}

func validateFieldAgainstDef(def config.CustomFieldDefinition, val any) error {
	switch def.Type {
	case "string":
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("%w: customField %q must be string", ErrValidationFailed, def.Name)
		}
		if def.MaxLength > 0 && len([]rune(s)) > def.MaxLength {
			return fmt.Errorf("%w: customField %q exceeds maxLength %d", ErrValidationFailed, def.Name, def.MaxLength)
		}
	case "number":
		switch val.(type) {
		case float64, float32, int, int64, int32, json.Number:
		default:
			return fmt.Errorf("%w: customField %q must be number", ErrValidationFailed, def.Name)
		}
	case "boolean":
		if _, ok := val.(bool); !ok {
			return fmt.Errorf("%w: customField %q must be boolean", ErrValidationFailed, def.Name)
		}
	case "enum":
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("%w: customField %q must be enum string", ErrValidationFailed, def.Name)
		}
		allowed := false
		for _, candidate := range def.Values {
			if candidate == s {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("%w: customField %q has invalid enum value %q", ErrValidationFailed, def.Name, s)
		}
	case "string_array":
		switch typed := val.(type) {
		case []string:
			for _, item := range typed {
				if def.MaxLength > 0 && len([]rune(item)) > def.MaxLength {
					return fmt.Errorf("%w: customField %q item exceeds maxLength %d", ErrValidationFailed, def.Name, def.MaxLength)
				}
			}
		case []any:
			for _, elem := range typed {
				s, ok := elem.(string)
				if !ok {
					return fmt.Errorf("%w: customField %q elements must be strings", ErrValidationFailed, def.Name)
				}
				if def.MaxLength > 0 && len([]rune(s)) > def.MaxLength {
					return fmt.Errorf("%w: customField %q item exceeds maxLength %d", ErrValidationFailed, def.Name, def.MaxLength)
				}
			}
		default:
			return fmt.Errorf("%w: customField %q must be string array", ErrValidationFailed, def.Name)
		}
	}
	return nil
}

func walkCustomValue(v any, depth int) error {
	if depth > 4 {
		return fmt.Errorf("%w: customFields nesting exceeds max depth 4", ErrValidationFailed)
	}
	switch x := v.(type) {
	case map[string]any:
		if len(x) > 64 {
			return fmt.Errorf("%w: customFields object exceeds 64 keys", ErrValidationFailed)
		}
		for k, child := range x {
			if strings.TrimSpace(k) == "" || len([]byte(k)) > 64 || reservedCustomKeys[k] {
				return fmt.Errorf("%w: invalid or reserved customFields key %q", ErrValidationFailed, k)
			}
			if err := walkCustomValue(child, depth+1); err != nil {
				return err
			}
		}
	case []any:
		if len(x) > 100 {
			return fmt.Errorf("%w: customFields array exceeds 100 items", ErrValidationFailed)
		}
		for _, child := range x {
			if err := walkCustomValue(child, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func NormalizeTags(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, t := range raw {
		clean := strings.TrimSpace(t)
		if clean == "" {
			continue
		}
		if len([]rune(clean)) > 64 {
			return nil, fmt.Errorf("%w: tag exceeds 64 characters", ErrValidationFailed)
		}
		lower := strings.ToLower(clean)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, clean)
		if len(out) > 32 {
			return nil, fmt.Errorf("%w: too many tags (max 32)", ErrValidationFailed)
		}
	}
	return out, nil
}

func cloneAnyMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func mergeAnyMaps(base, overlay map[string]any) map[string]any {
	out := cloneAnyMap(base)
	for k, v := range overlay {
		if v == nil {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}
