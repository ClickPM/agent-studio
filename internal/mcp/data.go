package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

type dataOperation struct {
	Action string `json:"action"`
	Path   string `json:"path"`
	Value  any    `json:"value,omitempty"`
}

// ArtifactData executes confined structured-data actions through the daemon HTTP API.
func (s *Server) ArtifactData(ctx context.Context, args map[string]any) (any, error) {
	action := strings.ToLower(strings.TrimSpace(argString(args, "action")))
	id, err := requireID(args)
	if err != nil {
		return nil, err
	}
	if err := s.ensureDaemon(ctx); err != nil {
		return nil, err
	}
	rel := argString(args, "path")
	base := "/api/artifacts/" + url.PathEscape(id) + "/data"
	headers := agentHeaders(args)
	var result map[string]any

	switch action {
	case "get":
		err = s.doDaemonJSON(ctx, http.MethodGet, base+"?path="+url.QueryEscape(rel), nil, &result)
	case "list":
		dir := rel
		if dir != "" && !strings.HasSuffix(dir, "/") {
			dir += "/"
		}
		err = s.doDaemonJSON(ctx, http.MethodGet, base+"?path="+url.QueryEscape(dir), nil, &result)
	case "set":
		value, ok := args["value"]
		if !ok {
			return nil, fmt.Errorf("value is required")
		}
		err = s.doDaemonJSONWithHeaders(ctx, http.MethodPut, base+"?path="+url.QueryEscape(rel), headers, map[string]any{"value": value}, &result)
	case "patch":
		patch, ok := args["patch"].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("patch must be a JSON object")
		}
		err = s.doDaemonJSONWithHeaders(ctx, http.MethodPatch, base+"?path="+url.QueryEscape(rel), headers, map[string]any{"patch": patch}, &result)
	case "delete":
		err = s.doDaemonJSONWithHeaders(ctx, http.MethodDelete, base+"?path="+url.QueryEscape(rel), headers, nil, &result)
	case "batch":
		operations, parseErr := dataOperations(args["operations"])
		if parseErr != nil {
			return nil, parseErr
		}
		err = s.doDaemonJSONWithHeaders(ctx, http.MethodPost, base+"/batch", headers, map[string]any{"operations": operations}, &result)
	default:
		return nil, fmt.Errorf("unsupported ArtifactData action %q", action)
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

func dataOperations(value any) ([]dataOperation, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var operations []dataOperation
	if err := json.Unmarshal(data, &operations); err != nil {
		return nil, fmt.Errorf("invalid operations: %w", err)
	}
	for _, operation := range operations {
		switch operation.Action {
		case "set", "patch", "delete":
		default:
			return nil, fmt.Errorf("unsupported batch action %q", operation.Action)
		}
	}
	return operations, nil
}
