package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/agent-studio/studio/internal/store"
)

// ArtifactData executes confined structured-data actions directly on Store.
func (s *Server) ArtifactData(ctx context.Context, args map[string]any) (any, error) {
	action := strings.ToLower(strings.TrimSpace(argString(args, "action")))
	artifact, err := s.requireArtifact(args)
	if err != nil {
		return nil, err
	}
	rel := argString(args, "path")
	switch action {
	case "get":
		value, err := s.store.GetData(artifact, rel)
		if err != nil {
			return nil, err
		}
		return map[string]any{"path": rel, "value": value}, nil
	case "list":
		entries, err := s.store.ListData(artifact, rel)
		if err != nil {
			return nil, err
		}
		if entries == nil {
			entries = make([]store.DataEntry, 0)
		}
		return map[string]any{"entries": entries}, nil
	case "set":
		value, ok := args["value"]
		if !ok {
			return nil, fmt.Errorf("value is required")
		}
		if err := s.store.SetData(artifact, rel, value); err != nil {
			return nil, err
		}
		s.notifyDaemon(ctx, artifact.ID, "files.changed", map[string]any{"paths": []string{rel}})
		return map[string]any{"ok": true}, nil
	case "patch":
		patch, ok := args["patch"].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("patch must be a JSON object")
		}
		if err := s.store.PatchData(artifact, rel, patch); err != nil {
			return nil, err
		}
		s.notifyDaemon(ctx, artifact.ID, "files.changed", map[string]any{"paths": []string{rel}})
		return map[string]any{"ok": true}, nil
	case "delete":
		if err := s.store.DeleteData(artifact, rel); err != nil {
			return nil, err
		}
		s.notifyDaemon(ctx, artifact.ID, "files.changed", map[string]any{"paths": []string{rel}})
		return map[string]any{"ok": true}, nil
	case "batch":
		operations, err := dataOperations(args["operations"])
		if err != nil {
			return nil, err
		}
		if err := s.store.BatchData(artifact, operations); err != nil {
			return nil, err
		}
		paths := make([]string, 0, len(operations))
		for _, operation := range operations {
			paths = append(paths, operation.Path)
		}
		s.notifyDaemon(ctx, artifact.ID, "files.changed", map[string]any{"paths": paths})
		return map[string]any{"ok": true}, nil
	default:
		return nil, fmt.Errorf("unsupported ArtifactData action %q", action)
	}
}

func dataOperations(value any) ([]store.DataOperation, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var operations []store.DataOperation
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
