package daemon

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
)

type mcpToolDef struct {
	name        string
	description string
	schema      string
}

func mcpToolDefs() []mcpToolDef {
	return []mcpToolDef{
		{
			name:        "studio_quickstart",
			description: "Recommend an artifact type and return its authoring guide, starter files, and the project's default design system.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "type": {
      "type": "string",
      "description": "Optional artifact type ID (design, design-system, slides, whiteboard, docs, sheets, data, motion, page, or a custom type)."
    },
    "intent": {
      "type": "string",
      "description": "Natural-language description of what you plan to build when type is omitted."
    },
    "project": {
      "type": "string",
      "description": "Project ID or slug (defaults to 'default')."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_publish",
			description: "Create a new artifact (omit artifact_id, provide type) or publish a new immutable version of an existing artifact (provide artifact_id and base_version).",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "artifact_id": {
      "type": "string",
      "description": "Existing artifact ID to update; omit to create a new artifact."
    },
    "project": {
      "type": "string",
      "description": "Target project ID or slug when creating a new artifact."
    },
    "type": {
      "type": "string",
      "description": "Artifact type ID (required when creating a new artifact)."
    },
    "title": {
      "type": "string",
      "description": "Artifact title (when creating a new artifact)."
    },
    "design_system_id": {
      "type": "string",
      "description": "Optional design-system artifact ID to install on create."
    },
    "files": {
      "type": "array",
      "description": "Files to add or overwrite in this version.",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["path"],
        "properties": {
          "path": {
            "type": "string",
            "description": "Relative forward-slash file path within the artifact."
          },
          "content": {
            "type": "string",
            "description": "Inline file content (utf8 text or base64 depending on encoding)."
          },
          "encoding": {
            "type": "string",
            "enum": ["utf8", "base64"],
            "description": "Content encoding (default utf8)."
          },
          "blob": {
            "type": "string",
            "description": "SHA-256 hex digest of a blob previously uploaded with studio_upload."
          },
          "local_path": {
            "type": "string",
            "description": "Local file path (only supported via the studio mcp stdio client, which uploads bytes before forwarding)."
          }
        }
      }
    },
    "delete": {
      "type": "array",
      "description": "Relative file paths to delete from the artifact when updating.",
      "items": {
        "type": "string"
      }
    },
    "replace_all": {
      "type": "boolean",
      "description": "When true, the resulting manifest contains only files in this call (no scaffold on create, drops unlisted files on update)."
    },
    "base_version": {
      "type": "integer",
      "minimum": 1,
      "description": "Expected current version number for optimistic locking (required when updating)."
    },
    "message": {
      "type": "string",
      "description": "Short commit message describing the change."
    },
    "check": {
      "type": "boolean",
      "description": "Run conformance checks on the published version (default true)."
    },
    "prefer_embedded": {
      "type": "boolean",
      "description": "Prefer embedded canvas presentation without opening a system browser."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_edit",
			description: "Apply 1 to 50 targeted exact-string replacements atomically to a UTF-8 text file in an artifact, producing a new version.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "required": ["artifact_id", "path", "edits"],
  "properties": {
    "artifact_id": {
      "type": "string",
      "description": "Artifact ID."
    },
    "path": {
      "type": "string",
      "description": "Relative path of the UTF-8 text file to edit."
    },
    "edits": {
      "type": "array",
      "minItems": 1,
      "maxItems": 50,
      "description": "Ordered list of exact-string replacements applied atomically.",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["old_string", "new_string"],
        "properties": {
          "old_string": {
            "type": "string",
            "description": "Non-empty exact string to match."
          },
          "new_string": {
            "type": "string",
            "description": "Replacement text."
          },
          "replace_all": {
            "type": "boolean",
            "description": "Replace every occurrence instead of requiring a unique match."
          }
        }
      }
    },
    "base_version": {
      "type": "integer",
      "minimum": 1,
      "description": "Optional expected version number for optimistic locking."
    },
    "message": {
      "type": "string",
      "description": "Short commit message describing the edit."
    },
    "check": {
      "type": "boolean",
      "description": "Run conformance checks after editing (default true)."
    },
    "prefer_embedded": {
      "type": "boolean",
      "description": "Prefer embedded canvas presentation without opening a system browser."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_read",
			description: "Read an artifact's metadata and file manifest, or read the contents of one or more files at HEAD or a historical version.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "required": ["artifact_id"],
  "properties": {
    "artifact_id": {
      "type": "string",
      "description": "Artifact ID."
    },
    "version": {
      "type": "integer",
      "minimum": 1,
      "description": "Version number to read (defaults to current HEAD)."
    },
    "path": {
      "type": "string",
      "description": "Single file path to read."
    },
    "paths": {
      "type": "array",
      "minItems": 1,
      "maxItems": 20,
      "description": "Multiple file paths (up to 20) to read.",
      "items": {
        "type": "string"
      }
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_list",
			description: "List artifacts filtered by project, type, search query, or soft-delete status.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "project": {
      "type": "string",
      "description": "Filter by project ID or slug."
    },
    "type": {
      "type": "string",
      "description": "Filter by artifact type ID."
    },
    "query": {
      "type": "string",
      "description": "Case-insensitive title substring filter."
    },
    "limit": {
      "type": "integer",
      "minimum": 1,
      "maximum": 200,
      "description": "Maximum number of artifacts to return (1..200)."
    },
    "include_deleted": {
      "type": "boolean",
      "description": "Include soft-deleted artifacts."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_history",
			description: "List version history for an artifact and optionally compute a file-level diff between two versions.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "required": ["artifact_id"],
  "properties": {
    "artifact_id": {
      "type": "string",
      "description": "Artifact ID."
    },
    "limit": {
      "type": "integer",
      "minimum": 1,
      "maximum": 200,
      "description": "Maximum number of versions to return."
    },
    "before": {
      "type": "integer",
      "minimum": 1,
      "description": "Return versions with number strictly less than before."
    },
    "from_version": {
      "type": "integer",
      "minimum": 1,
      "description": "Base version number for file-level diff (must be paired with to_version)."
    },
    "to_version": {
      "type": "integer",
      "minimum": 1,
      "description": "Target version number for file-level diff (must be paired with from_version)."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_rollback",
			description: "Restore an artifact to an earlier version by creating a new immutable version with that manifest.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "required": ["artifact_id", "to_version"],
  "properties": {
    "artifact_id": {
      "type": "string",
      "description": "Artifact ID."
    },
    "to_version": {
      "type": "integer",
      "minimum": 1,
      "description": "Historical version number to restore."
    },
    "base_version": {
      "type": "integer",
      "minimum": 1,
      "description": "Optional expected current version number for optimistic locking."
    },
    "message": {
      "type": "string",
      "description": "Optional rollback message."
    },
    "check": {
      "type": "boolean",
      "description": "Run conformance checks on the restored version (default true)."
    },
    "prefer_embedded": {
      "type": "boolean",
      "description": "Prefer embedded canvas presentation without opening a system browser."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_delete",
			description: "Soft-delete an artifact (can be restored later).",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "required": ["artifact_id"],
  "properties": {
    "artifact_id": {
      "type": "string",
      "description": "Artifact ID to soft-delete."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_open",
			description: "Present an artifact or project in the live workbench and return its viewUrl and presentation state.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "artifact_id": {
      "type": "string",
      "description": "Artifact ID to open."
    },
    "project": {
      "type": "string",
      "description": "Project ID or slug to open when artifact_id is omitted."
    },
    "prefer_embedded": {
      "type": "boolean",
      "description": "Prefer embedded presentation without spawning a system browser."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_check",
			description: "Run conformance and quality checks on an artifact at HEAD or a specific version.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "required": ["artifact_id"],
  "properties": {
    "artifact_id": {
      "type": "string",
      "description": "Artifact ID."
    },
    "version": {
      "type": "integer",
      "minimum": 1,
      "description": "Optional historical version number to check."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_snapshot",
			description: "Render a PNG screenshot of an artifact and return the inline PNG image plus a signed downloadUrl.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "required": ["artifact_id"],
  "properties": {
    "artifact_id": {
      "type": "string",
      "description": "Artifact ID."
    },
    "path": {
      "type": "string",
      "description": "Optional artifact-relative entry path to render."
    },
    "width": {
      "type": "integer",
      "minimum": 1,
      "description": "Viewport width in pixels."
    },
    "height": {
      "type": "integer",
      "minimum": 1,
      "description": "Viewport height in pixels."
    },
    "theme": {
      "type": "string",
      "enum": ["light", "dark"],
      "description": "Theme override."
    },
    "save_to": {
      "type": "string",
      "description": "Local destination file path (only supported via the studio mcp stdio client)."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_export",
			description: "Export an artifact to a target format and return a signed downloadUrl.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "required": ["artifact_id", "format"],
  "properties": {
    "artifact_id": {
      "type": "string",
      "description": "Artifact ID."
    },
    "format": {
      "type": "string",
      "enum": ["png", "pdf", "html", "figma-html", "zip", "pptx", "docx", "md", "xlsx", "csv", "json", "svg", "mp4", "gif", "css", "design-md"],
      "description": "Export format."
    },
    "width": {
      "type": "integer",
      "minimum": 1,
      "description": "Render width in pixels."
    },
    "height": {
      "type": "integer",
      "minimum": 1,
      "description": "Render height in pixels."
    },
    "theme": {
      "type": "string",
      "enum": ["light", "dark"],
      "description": "Theme override."
    },
    "landscape": {
      "type": "boolean",
      "description": "Use landscape orientation for PDF exports."
    },
    "fps": {
      "type": "integer",
      "minimum": 1,
      "description": "Frames per second for motion video/GIF exports."
    },
    "duration_sec": {
      "type": "number",
      "description": "Duration in seconds for motion exports."
    },
    "sheet_name": {
      "type": "string",
      "description": "Sheet name for spreadsheet exports."
    },
    "save_to": {
      "type": "string",
      "description": "Local destination file path (only supported via the studio mcp stdio client)."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_upload",
			description: "Upload binary bytes to content-addressed blob storage and return the SHA-256 digest for use in studio_publish.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "content_base64": {
      "type": "string",
      "description": "Base64-encoded binary content to upload."
    },
    "local_path": {
      "type": "string",
      "description": "Local file path to stream (only supported via the studio mcp stdio client)."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_data",
			description: "Read or mutate structured JSON data files (db/, doc/, sheet/, project/tokens.json, .artifact.json) inside an artifact.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "required": ["action", "artifact_id"],
  "properties": {
    "action": {
      "type": "string",
      "enum": ["get", "list", "set", "patch", "delete", "batch"],
      "description": "Data operation to perform."
    },
    "artifact_id": {
      "type": "string",
      "description": "Artifact ID."
    },
    "path": {
      "type": "string",
      "description": "Relative JSON data file or directory path."
    },
    "value": {
      "description": "Arbitrary JSON value to store (required for set)."
    },
    "patch": {
      "type": "object",
      "description": "JSON Merge Patch object (required for patch)."
    },
    "operations": {
      "type": "array",
      "description": "Atomic batch operations (required for batch).",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["action", "path"],
        "properties": {
          "action": {
            "type": "string",
            "enum": ["set", "patch", "delete"]
          },
          "path": {
            "type": "string"
          },
          "value": {
            "description": "JSON value or patch object for set/patch operations."
          }
        }
      }
    },
    "base_version": {
      "type": "integer",
      "minimum": 1,
      "description": "Optional expected version number for optimistic locking on writes."
    },
    "message": {
      "type": "string",
      "description": "Optional commit message for write actions."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_comments",
			description: "List, add, reply to, resolve, or check pending review comments on artifacts.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "required": ["action"],
  "properties": {
    "action": {
      "type": "string",
      "enum": ["list", "add", "reply", "resolve", "pending"],
      "description": "Comment action to perform."
    },
    "artifact_id": {
      "type": "string",
      "description": "Artifact ID (required for list, add, reply, resolve; optional filter for pending)."
    },
    "project": {
      "type": "string",
      "description": "Project ID or slug filter (pending action only)."
    },
    "comment_id": {
      "type": "string",
      "description": "Target comment ID (required for reply and resolve)."
    },
    "body": {
      "type": "string",
      "description": "Comment text (required for add and reply)."
    },
    "anchor": {
      "type": "object",
      "additionalProperties": false,
      "description": "Optional spatial, element, or timeline anchor (add and reply only).",
      "properties": {
        "artboard": { "type": "string" },
        "selector": { "type": "string" },
        "summary": { "type": "string" },
        "x": { "type": "number" },
        "y": { "type": "number" },
        "width": { "type": "number" },
        "height": { "type": "number" },
        "time_sec": { "type": "number" },
        "tab_id": { "type": "string" },
        "cell_ref": { "type": "string" }
      }
    },
    "version": {
      "type": "integer",
      "minimum": 1,
      "description": "Artifact version number the comment references (add action only)."
    },
    "include_resolved": {
      "type": "boolean",
      "description": "Include resolved comments (list action only)."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_project",
			description: "List, create, or update Artifact Studio projects.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "required": ["action"],
  "properties": {
    "action": {
      "type": "string",
      "enum": ["list", "create", "update"],
      "description": "Project action to perform."
    },
    "project": {
      "type": "string",
      "description": "Project ID or slug (required for update)."
    },
    "name": {
      "type": "string",
      "description": "Project display name (required for create; optional for update)."
    },
    "slug": {
      "type": "string",
      "description": "Optional project slug (create only)."
    },
    "description": {
      "type": "string",
      "description": "Project description (create or update)."
    },
    "design_system_id": {
      "type": "string",
      "description": "Default design-system artifact ID for the project (empty string on update clears it)."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_design_system",
			description: "Check design-system status, install or sync a design system, generate design-system CSS/docs from tokens, or extract taste tokens from a URL.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "required": ["action", "artifact_id"],
  "properties": {
    "action": {
      "type": "string",
      "enum": ["status", "install", "generate", "taste"],
      "description": "Design system action to perform."
    },
    "artifact_id": {
      "type": "string",
      "description": "Target artifact ID."
    },
    "design_system_id": {
      "type": "string",
      "description": "Design-system artifact ID (install only; defaults to project default)."
    },
    "base_version": {
      "type": "integer",
      "minimum": 1,
      "description": "Optional expected version number for optimistic locking (install only)."
    },
    "url": {
      "type": "string",
      "description": "Target URL to extract visual taste tokens from (required for taste)."
    },
    "apply_to_tokens": {
      "type": "boolean",
      "description": "Write extracted taste tokens into a design-system artifact (taste only)."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
		{
			name:        "studio_share",
			description: "Create, list, or revoke share links for an artifact. kind=view (default) creates a read-only page for people; kind=agent creates a pull manifest URL another agent can download files and exports from. Revoke to disable.",
			schema: `{
  "type": "object",
  "additionalProperties": false,
  "required": ["action", "artifact_id"],
  "properties": {
    "action": {
      "type": "string",
      "enum": ["create", "list", "revoke"],
      "description": "Share action to perform."
    },
    "artifact_id": {
      "type": "string",
      "description": "Target artifact ID."
    },
    "share_id": {
      "type": "string",
      "description": "Share ID to revoke (required for revoke)."
    },
    "expires_in_hours": {
      "type": "integer",
      "minimum": 1,
      "maximum": 8760,
      "description": "Optional link lifetime in hours, 1..8760 (create only)."
    },
    "label": {
      "type": "string",
      "maxLength": 80,
      "description": "Optional short label for the share link, up to 80 characters (create only)."
    },
    "kind": {
      "type": "string",
      "enum": ["view", "agent"],
      "description": "Share kind (create only): view = read-only page for people (default); agent = JSON pull manifest other agents can download files and exports from."
    },
    "agent": {
      "type": "string",
      "maxLength": 64,
      "description": "Optional agent label override."
    }
  }
}`,
		},
	}
}

func buildMCPTool(def mcpToolDef) mcp.Tool {
	return mcp.NewToolWithRawSchema(def.name, def.description, json.RawMessage(def.schema))
}

// Strict argument validation helpers for MCP tool calls.

func extractArgMap(req mcp.CallToolRequest) (map[string]any, error) {
	if req.Params.Arguments == nil {
		return map[string]any{}, nil
	}
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("arguments must be a JSON object")
	}
	return args, nil
}

func rejectUnknownKeys(args map[string]any, allowed ...string) error {
	set := make(map[string]struct{}, len(allowed))
	for _, k := range allowed {
		set[k] = struct{}{}
	}
	for k := range args {
		if _, ok := set[k]; !ok {
			return fmt.Errorf("unexpected parameter %q", k)
		}
	}
	return nil
}

func optString(args map[string]any, key string) (string, bool, error) {
	raw, exists := args[key]
	if !exists {
		return "", false, nil
	}
	val, ok := raw.(string)
	if !ok {
		return "", true, fmt.Errorf("parameter %q must be a string", key)
	}
	return val, true, nil
}

func reqString(args map[string]any, key string) (string, error) {
	val, exists, err := optString(args, key)
	if err != nil {
		return "", err
	}
	if !exists || strings.TrimSpace(val) == "" {
		return "", fmt.Errorf("parameter %q is required and must be a non-empty string", key)
	}
	return val, nil
}

func optBool(args map[string]any, key string) (bool, bool, error) {
	raw, exists := args[key]
	if !exists {
		return false, false, nil
	}
	val, ok := raw.(bool)
	if !ok {
		return false, true, fmt.Errorf("parameter %q must be a boolean", key)
	}
	return val, true, nil
}

func optInt(args map[string]any, key string, minVal, maxVal int) (*int, error) {
	raw, exists := args[key]
	if !exists {
		return nil, nil
	}
	var num int
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
			return nil, fmt.Errorf("parameter %q must be an integer", key)
		}
		num = int(v)
	case json.Number:
		i, err := v.Int64()
		if err != nil {
			return nil, fmt.Errorf("parameter %q must be an integer", key)
		}
		num = int(i)
	case int:
		num = v
	case int64:
		num = int(v)
	default:
		return nil, fmt.Errorf("parameter %q must be an integer", key)
	}
	if minVal != 0 && num < minVal {
		return nil, fmt.Errorf("parameter %q must be >= %d", key, minVal)
	}
	if maxVal != 0 && num > maxVal {
		return nil, fmt.Errorf("parameter %q must be <= %d", key, maxVal)
	}
	return &num, nil
}

func optFloat(args map[string]any, key string) (*float64, error) {
	raw, exists := args[key]
	if !exists {
		return nil, nil
	}
	var num float64
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("parameter %q must be a finite number", key)
		}
		num = v
	case json.Number:
		f, err := v.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("parameter %q must be a finite number", key)
		}
		num = f
	case int:
		num = float64(v)
	default:
		return nil, fmt.Errorf("parameter %q must be a number", key)
	}
	return &num, nil
}

func optStringSlice(args map[string]any, key string) ([]string, bool, error) {
	raw, exists := args[key]
	if !exists {
		return nil, false, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, true, fmt.Errorf("parameter %q must be an array of strings", key)
	}
	out := make([]string, 0, len(items))
	for i, item := range items {
		s, ok := item.(string)
		if !ok {
			return nil, true, fmt.Errorf("parameter %q[%d] must be a string", key, i)
		}
		out = append(out, s)
	}
	return out, true, nil
}

func optEnum(args map[string]any, key string, allowed ...string) (string, bool, error) {
	val, exists, err := optString(args, key)
	if err != nil || !exists {
		return "", exists, err
	}
	for _, candidate := range allowed {
		if val == candidate {
			return val, true, nil
		}
	}
	return "", true, fmt.Errorf("parameter %q must be one of: %s", key, strings.Join(allowed, ", "))
}

func optAgent(args map[string]any) (string, error) {
	val, exists, err := optString(args, "agent")
	if err != nil || !exists {
		return "", err
	}
	if len([]rune(val)) > 64 {
		return "", fmt.Errorf("parameter \"agent\" must be at most 64 characters")
	}
	return val, nil
}
