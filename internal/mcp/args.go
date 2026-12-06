package mcp

import (
	"encoding/json"
	"fmt"
	"strconv"
)

func argString(args map[string]any, key string) string {
	return argStringAny(args, key)
}

func argStringAny(args map[string]any, keys ...string) string {
	if args == nil {
		return ""
	}
	for _, key := range keys {
		value, ok := args[key]
		if !ok || value == nil {
			continue
		}
		var text string
		switch typed := value.(type) {
		case string:
			text = typed
		case json.Number:
			text = typed.String()
		default:
			text = fmt.Sprint(typed)
		}
		if text != "" {
			return text
		}
	}
	return ""
}

func argBool(args map[string]any, key string, fallback bool) bool {
	return argBoolAny(args, fallback, key)
}

func argBoolAny(args map[string]any, fallback bool, keys ...string) bool {
	if args == nil {
		return fallback
	}
	for _, key := range keys {
		value, ok := args[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case bool:
			return typed
		case string:
			if parsed, err := strconv.ParseBool(typed); err == nil {
				return parsed
			}
		case float64:
			return typed != 0
		case float32:
			return typed != 0
		case int:
			return typed != 0
		case int64:
			return typed != 0
		case json.Number:
			if parsed, err := strconv.ParseBool(typed.String()); err == nil {
				return parsed
			}
		}
	}
	return fallback
}

func argInt(args map[string]any, key string, fallback int) int {
	return argIntAny(args, fallback, key)
}

func argIntAny(args map[string]any, fallback int, keys ...string) int {
	if args == nil {
		return fallback
	}
	for _, key := range keys {
		value, ok := args[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case int:
			return typed
		case int32:
			return int(typed)
		case int64:
			return int(typed)
		case float64:
			return int(typed)
		case float32:
			return int(typed)
		case json.Number:
			if parsed, err := typed.Int64(); err == nil {
				return int(parsed)
			}
		case string:
			if parsed, err := strconv.Atoi(typed); err == nil {
				return parsed
			}
		}
	}
	return fallback
}

func argFloat(args map[string]any, key string, fallback float64) float64 {
	return argFloatAny(args, fallback, key)
}

func argFloatAny(args map[string]any, fallback float64, keys ...string) float64 {
	if args == nil {
		return fallback
	}
	for _, key := range keys {
		value, ok := args[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case float64:
			return typed
		case float32:
			return float64(typed)
		case int:
			return float64(typed)
		case int32:
			return float64(typed)
		case int64:
			return float64(typed)
		case json.Number:
			if parsed, err := typed.Float64(); err == nil {
				return parsed
			}
		case string:
			if parsed, err := strconv.ParseFloat(typed, 64); err == nil {
				return parsed
			}
		}
	}
	return fallback
}
