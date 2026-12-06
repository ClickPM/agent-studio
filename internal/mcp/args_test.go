package mcp

import (
	"encoding/json"
	"testing"
)

func TestAliasAwareArguments(t *testing.T) {
	args := map[string]any{
		"prefer_embedded":  true,
		"design_system_id": "ds-1",
		"session_id":       "session-1",
		"agent_name":       "agent-1",
		"output_path":      "/tmp/out.html",
		"duration_sec":     json.Number("2.5"),
		"sheet_name":       "Sheet 1",
	}
	if !argBoolAny(args, false, "prefer_embedded", "preferEmbedded") {
		t.Fatal("snake_case boolean alias was not accepted")
	}
	if got := argStringAny(args, "design_system_id", "designSystemId"); got != "ds-1" {
		t.Fatalf("string alias = %q", got)
	}
	if got := argIntAny(map[string]any{"width": "32"}, 0, "width"); got != 32 {
		t.Fatalf("integer string conversion = %d", got)
	}
	if got := argFloatAny(args, 0, "duration_sec", "durationSec"); got != 2.5 {
		t.Fatalf("float alias = %v", got)
	}
	if got := argStringAny(map[string]any{"outputPath": "camel"}, "output_path", "outputPath"); got != "camel" {
		t.Fatalf("camelCase fallback = %q", got)
	}
}
