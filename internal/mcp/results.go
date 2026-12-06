package mcp

import (
	"encoding/json"

	mcp "github.com/mark3labs/mcp-go/mcp"
)

func mcpJSONResult(value any) (*mcp.CallToolResult, error) {
	text, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultStructured(value, string(text)), nil
}

func mcpErrorResult(err error) *mcp.CallToolResult {
	return mcp.NewToolResultErrorf("%v", err)
}
