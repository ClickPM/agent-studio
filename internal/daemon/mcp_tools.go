package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/artifact-studio/studio/internal/types"
	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

func (s *Server) registerMCPTools(srv *mcpserver.MCPServer) {
	handlers := map[string]mcpserver.ToolHandlerFunc{
		"studio_quickstart":    s.mcpQuickstart,
		"studio_publish":       s.mcpPublish,
		"studio_edit":          s.mcpEdit,
		"studio_read":          s.mcpRead,
		"studio_list":          s.mcpList,
		"studio_history":       s.mcpHistory,
		"studio_rollback":      s.mcpRollback,
		"studio_delete":        s.mcpDelete,
		"studio_open":          s.mcpOpen,
		"studio_check":         s.mcpCheck,
		"studio_snapshot":      s.mcpSnapshot,
		"studio_export":        s.mcpExport,
		"studio_upload":        s.mcpUpload,
		"studio_data":          s.mcpData,
		"studio_comments":      s.mcpComments,
		"studio_project":       s.mcpProject,
		"studio_design_system": s.mcpDesignSystem,
		"studio_share":         s.mcpShare,
	}
	for _, def := range mcpToolDefs() {
		handler, ok := handlers[def.name]
		if !ok {
			continue
		}
		srv.AddTool(buildMCPTool(def), handler)
	}
}

func (s *Server) mcpQuickstart(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if err := rejectUnknownKeys(args, "type", "intent", "project", "agent"); err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)
	typeArg, _, err := optString(args, "type")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	intent, _, err := optString(args, "intent")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	projectRef, _, err := optString(args, "project")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}

	payload := quickstartRequest{
		Type:    typeArg,
		Intent:  intent,
		Project: projectRef,
	}
	status, body, err := s.invokeAPIHandler(ctx, s.quickstart, http.MethodPost, "/api/quickstart", nil, payload, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if status >= 400 {
		return mcpErrorFromHTTP(status, body, nil), nil
	}
	return mcpToolRawJSON(body), nil
}

func (s *Server) mcpPublish(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if err := rejectUnknownKeys(args,
		"artifact_id", "project", "type", "title", "design_system_id",
		"files", "delete", "replace_all", "base_version", "message",
		"check", "prefer_embedded", "agent",
	); err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	artifactID, hasArtifactID, err := optString(args, "artifact_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	artifactID = strings.TrimSpace(artifactID)
	isUpdate := hasArtifactID && artifactID != ""

	project, hasProject, err := optString(args, "project")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	typeStr, hasType, err := optString(args, "type")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	title, hasTitle, err := optString(args, "title")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	dsID, hasDSID, err := optString(args, "design_system_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	delPaths, hasDelete, err := optStringSlice(args, "delete")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	replaceAll, _, err := optBool(args, "replace_all")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	baseVersion, err := optInt(args, "base_version", 1, 0)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	message, _, err := optString(args, "message")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	checkVal, hasCheck, err := optBool(args, "check")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	preferEmbedded, _, err := optBool(args, "prefer_embedded")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}

	var files []fileInput
	if rawFiles, exists := args["files"]; exists {
		list, ok := rawFiles.([]any)
		if !ok {
			return mcpInvalidParams("parameter \"files\" must be an array"), nil
		}
		files = make([]fileInput, 0, len(list))
		for i, item := range list {
			obj, ok := item.(map[string]any)
			if !ok {
				return mcpInvalidParams("files[%d] must be an object", i), nil
			}
			if err := rejectUnknownKeys(obj, "path", "content", "encoding", "blob", "local_path"); err != nil {
				return mcpInvalidParams("files[%d]: %v", i, err), nil
			}
			p, err := reqString(obj, "path")
			if err != nil {
				return mcpInvalidParams("files[%d]: %v", i, err), nil
			}
			lp, hasLP, err := optString(obj, "local_path")
			if err != nil {
				return mcpInvalidParams("files[%d]: %v", i, err), nil
			}
			if hasLP && strings.TrimSpace(lp) != "" {
				return mcpInvalidParams("files[%d].local_path is only supported via the local stdio client (`studio mcp`); upload bytes with studio_upload or pass inline content instead", i), nil
			}
			var contentPtr *string
			if c, hasC, err := optString(obj, "content"); err != nil {
				return mcpInvalidParams("files[%d]: %v", i, err), nil
			} else if hasC {
				cCopy := c
				contentPtr = &cCopy
			}
			enc, _, err := optEnum(obj, "encoding", "utf8", "base64")
			if err != nil {
				return mcpInvalidParams("files[%d]: %v", i, err), nil
			}
			blob, _, err := optString(obj, "blob")
			if err != nil {
				return mcpInvalidParams("files[%d]: %v", i, err), nil
			}
			files = append(files, fileInput{
				Path:     p,
				Content:  contentPtr,
				Encoding: enc,
				Blob:     blob,
			})
		}
	}

	if isUpdate {
		if hasProject || hasType || hasTitle || hasDSID {
			return mcpInvalidParams("project, type, title, and design_system_id are only valid when creating a new artifact (omit artifact_id)"), nil
		}
		payload := map[string]any{
			"files":          files,
			"delete":         delPaths,
			"replaceAll":     replaceAll,
			"message":        message,
			"preferEmbedded": preferEmbedded,
		}
		if baseVersion != nil {
			payload["baseVersion"] = *baseVersion
		}
		if hasCheck {
			payload["check"] = checkVal
		}
		status, body, err := s.invokeAPIHandler(ctx, s.publishVersion, http.MethodPost,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/versions",
			map[string]string{"id": artifactID}, payload, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, baseVersion), nil
		}
		return mcpToolRawJSON(body), nil
	}

	// Create flow.
	if baseVersion != nil || hasDelete {
		return mcpInvalidParams("base_version and delete are only valid when updating an existing artifact (provide artifact_id)"), nil
	}
	if !hasType || strings.TrimSpace(typeStr) == "" {
		return mcpInvalidParams("parameter \"type\" is required when creating a new artifact"), nil
	}
	payload := map[string]any{
		"project":        project,
		"type":           typeStr,
		"title":          title,
		"designSystemId": dsID,
		"files":          files,
		"replaceAll":     replaceAll,
		"message":        message,
		"preferEmbedded": preferEmbedded,
	}
	if hasCheck {
		payload["check"] = checkVal
	}
	status, body, err := s.invokeAPIHandler(ctx, s.createArtifact, http.MethodPost, "/api/artifacts", nil, payload, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if status >= 400 {
		return mcpErrorFromHTTP(status, body, nil), nil
	}
	return mcpToolRawJSON(body), nil
}

func (s *Server) mcpEdit(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if err := rejectUnknownKeys(args, "artifact_id", "path", "edits", "base_version", "message", "check", "prefer_embedded", "agent"); err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	artifactID, err := reqString(args, "artifact_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	filePath, err := reqString(args, "path")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	rawEdits, exists := args["edits"]
	if !exists {
		return mcpInvalidParams("parameter \"edits\" is required"), nil
	}
	editsSlice, ok := rawEdits.([]any)
	if !ok {
		return mcpInvalidParams("parameter \"edits\" must be an array"), nil
	}
	if len(editsSlice) < 1 || len(editsSlice) > 50 {
		return mcpInvalidParams("parameter \"edits\" must contain between 1 and 50 items"), nil
	}
	edits := make([]textEdit, 0, len(editsSlice))
	for i, item := range editsSlice {
		obj, ok := item.(map[string]any)
		if !ok {
			return mcpInvalidParams("edits[%d] must be an object", i), nil
		}
		if err := rejectUnknownKeys(obj, "old_string", "new_string", "replace_all"); err != nil {
			return mcpInvalidParams("edits[%d]: %v", i, err), nil
		}
		oldStr, hasOld, err := optString(obj, "old_string")
		if err != nil || !hasOld || oldStr == "" {
			return mcpInvalidParams("edits[%d].old_string is required and must be a non-empty string", i), nil
		}
		newStr, hasNew, err := optString(obj, "new_string")
		if err != nil || !hasNew {
			return mcpInvalidParams("edits[%d].new_string is required and must be a string", i), nil
		}
		repAll, _, err := optBool(obj, "replace_all")
		if err != nil {
			return mcpInvalidParams("edits[%d]: %v", i, err), nil
		}
		edits = append(edits, textEdit{OldString: oldStr, NewString: newStr, ReplaceAll: repAll})
	}
	baseVersion, err := optInt(args, "base_version", 1, 0)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	message, _, err := optString(args, "message")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	checkVal, hasCheck, err := optBool(args, "check")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	preferEmbedded, _, err := optBool(args, "prefer_embedded")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}

	payload := map[string]any{
		"path":           filePath,
		"edits":          edits,
		"message":        message,
		"preferEmbedded": preferEmbedded,
	}
	if baseVersion != nil {
		payload["baseVersion"] = *baseVersion
	}
	if hasCheck {
		payload["check"] = checkVal
	}
	status, body, err := s.invokeAPIHandler(ctx, s.editArtifact, http.MethodPost,
		"/api/artifacts/"+url.PathEscape(artifactID)+"/edits",
		map[string]string{"id": artifactID}, payload, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if status >= 400 {
		return mcpErrorFromHTTP(status, body, baseVersion), nil
	}
	return mcpToolRawJSON(body), nil
}

func (s *Server) mcpRead(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if err := rejectUnknownKeys(args, "artifact_id", "version", "path", "paths", "agent"); err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	artifactID, err := reqString(args, "artifact_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	version, err := optInt(args, "version", 1, 0)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	singlePath, hasPath, err := optString(args, "path")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	multiPaths, hasPaths, err := optStringSlice(args, "paths")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if hasPath && hasPaths {
		return mcpInvalidParams("parameters \"path\" and \"paths\" are mutually exclusive"), nil
	}
	if hasPaths && (len(multiPaths) == 0 || len(multiPaths) > 20) {
		return mcpInvalidParams("parameter \"paths\" must contain between 1 and 20 paths"), nil
	}

	if hasPath || hasPaths {
		targets := multiPaths
		if hasPath {
			if strings.TrimSpace(singlePath) == "" {
				return mcpInvalidParams("parameter \"path\" must not be empty"), nil
			}
			targets = []string{singlePath}
		}
		files := make([]map[string]any, 0, len(targets))
		for _, p := range targets {
			q := url.Values{}
			q.Set("path", p)
			if version != nil {
				q.Set("version", strconv.Itoa(*version))
			}
			status, body, err := s.invokeAPIHandler(ctx, s.getFile, http.MethodGet,
				"/api/artifacts/"+url.PathEscape(artifactID)+"/file?"+q.Encode(),
				map[string]string{"id": artifactID}, nil, nil)
			if err != nil {
				return mcpToolErr("internal_error", err.Error(), nil), nil
			}
			if status >= 400 {
				return mcpErrorFromHTTP(status, body, nil), nil
			}
			var fileObj map[string]any
			if err := json.Unmarshal(body, &fileObj); err != nil {
				return mcpToolErr("internal_error", err.Error(), nil), nil
			}
			files = append(files, fileObj)
		}
		return mcpToolJSON(map[string]any{"files": files}), nil
	}

	// Metadata + manifest read.
	status, body, err := s.invokeAPIHandler(ctx, s.getArtifact, http.MethodGet,
		"/api/artifacts/"+url.PathEscape(artifactID),
		map[string]string{"id": artifactID}, nil, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if status >= 400 {
		return mcpErrorFromHTTP(status, body, nil), nil
	}
	if version == nil {
		return mcpToolRawJSON(body), nil
	}
	// Historical version metadata + manifest.
	var metaResp map[string]any
	if err := json.Unmarshal(body, &metaResp); err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	vStatus, vBody, err := s.invokeAPIHandler(ctx, s.getVersion, http.MethodGet,
		fmt.Sprintf("/api/artifacts/%s/versions/%d", url.PathEscape(artifactID), *version),
		map[string]string{"id": artifactID, "number": strconv.Itoa(*version)}, nil, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if vStatus >= 400 {
		return mcpErrorFromHTTP(vStatus, vBody, nil), nil
	}
	var verResp map[string]any
	if err := json.Unmarshal(vBody, &verResp); err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	metaResp["version"] = verResp["version"]
	metaResp["files"] = verResp["files"]
	return mcpToolJSON(metaResp), nil
}

func (s *Server) mcpList(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if err := rejectUnknownKeys(args, "project", "type", "query", "limit", "include_deleted", "agent"); err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	project, _, err := optString(args, "project")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	typeStr, _, err := optString(args, "type")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	query, _, err := optString(args, "query")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	limit, err := optInt(args, "limit", 1, 200)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	includeDeleted, _, err := optBool(args, "include_deleted")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}

	q := url.Values{}
	if project != "" {
		q.Set("project", project)
	}
	if typeStr != "" {
		q.Set("type", typeStr)
	}
	if query != "" {
		q.Set("q", query)
	}
	if limit != nil {
		q.Set("limit", strconv.Itoa(*limit))
	}
	if includeDeleted {
		q.Set("includeDeleted", "true")
	}
	target := "/api/artifacts"
	if enc := q.Encode(); enc != "" {
		target += "?" + enc
	}
	status, body, err := s.invokeAPIHandler(ctx, s.listArtifacts, http.MethodGet, target, nil, nil, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if status >= 400 {
		return mcpErrorFromHTTP(status, body, nil), nil
	}
	return mcpToolRawJSON(body), nil
}

func (s *Server) mcpHistory(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if err := rejectUnknownKeys(args, "artifact_id", "limit", "before", "from_version", "to_version", "agent"); err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	artifactID, err := reqString(args, "artifact_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	limit, err := optInt(args, "limit", 1, 200)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	before, err := optInt(args, "before", 1, 0)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	fromVer, err := optInt(args, "from_version", 1, 0)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	toVer, err := optInt(args, "to_version", 1, 0)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if (fromVer != nil) != (toVer != nil) {
		return mcpInvalidParams("from_version and to_version must both be provided to compute a diff"), nil
	}

	q := url.Values{}
	if limit != nil {
		q.Set("limit", strconv.Itoa(*limit))
	}
	if before != nil {
		q.Set("before", strconv.Itoa(*before))
	}
	target := "/api/artifacts/" + url.PathEscape(artifactID) + "/versions"
	if enc := q.Encode(); enc != "" {
		target += "?" + enc
	}
	status, body, err := s.invokeAPIHandler(ctx, s.listVersions, http.MethodGet, target, map[string]string{"id": artifactID}, nil, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if status >= 400 {
		return mcpErrorFromHTTP(status, body, nil), nil
	}
	if fromVer == nil {
		return mcpToolRawJSON(body), nil
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	dq := url.Values{}
	dq.Set("from", strconv.Itoa(*fromVer))
	dq.Set("to", strconv.Itoa(*toVer))
	dStatus, dBody, err := s.invokeAPIHandler(ctx, s.diffArtifact, http.MethodGet,
		"/api/artifacts/"+url.PathEscape(artifactID)+"/diff?"+dq.Encode(),
		map[string]string{"id": artifactID}, nil, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if dStatus >= 400 {
		return mcpErrorFromHTTP(dStatus, dBody, nil), nil
	}
	var diffObj any
	if err := json.Unmarshal(dBody, &diffObj); err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	out["diff"] = diffObj
	return mcpToolJSON(out), nil
}

func (s *Server) mcpRollback(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if err := rejectUnknownKeys(args, "artifact_id", "to_version", "base_version", "message", "check", "prefer_embedded", "agent"); err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	artifactID, err := reqString(args, "artifact_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	toVer, err := optInt(args, "to_version", 1, 0)
	if err != nil || toVer == nil {
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		return mcpInvalidParams("parameter \"to_version\" is required"), nil
	}
	baseVer, err := optInt(args, "base_version", 1, 0)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	message, _, err := optString(args, "message")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	checkVal, hasCheck, err := optBool(args, "check")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	preferEmbedded, _, err := optBool(args, "prefer_embedded")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}

	payload := map[string]any{
		"toVersion":      *toVer,
		"message":        message,
		"preferEmbedded": preferEmbedded,
	}
	if baseVer != nil {
		payload["baseVersion"] = *baseVer
	}
	if hasCheck {
		payload["check"] = checkVal
	}
	status, body, err := s.invokeAPIHandler(ctx, s.rollbackArtifact, http.MethodPost,
		"/api/artifacts/"+url.PathEscape(artifactID)+"/rollback",
		map[string]string{"id": artifactID}, payload, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if status >= 400 {
		return mcpErrorFromHTTP(status, body, baseVer), nil
	}
	return mcpToolRawJSON(body), nil
}

func (s *Server) mcpDelete(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if err := rejectUnknownKeys(args, "artifact_id", "agent"); err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	artifactID, err := reqString(args, "artifact_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	status, body, err := s.invokeAPIHandler(ctx, s.deleteArtifact, http.MethodDelete,
		"/api/artifacts/"+url.PathEscape(artifactID),
		map[string]string{"id": artifactID}, nil, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if status >= 400 {
		return mcpErrorFromHTTP(status, body, nil), nil
	}
	return mcpToolJSON(map[string]any{
		"deleted":     true,
		"restoreHint": fmt.Sprintf("Restore via POST /api/artifacts/%s/restore or from the workbench deleted view.", artifactID),
	}), nil
}

func (s *Server) mcpOpen(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if err := rejectUnknownKeys(args, "artifact_id", "project", "prefer_embedded", "agent"); err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	artifactID, hasArtifact, err := optString(args, "artifact_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	projectRef, hasProject, err := optString(args, "project")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	preferEmbedded, _, err := optBool(args, "prefer_embedded")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if hasArtifact && strings.TrimSpace(artifactID) != "" && hasProject && strings.TrimSpace(projectRef) != "" {
		return mcpInvalidParams("parameters \"artifact_id\" and \"project\" are mutually exclusive"), nil
	}

	if hasArtifact && strings.TrimSpace(artifactID) != "" {
		payload := map[string]any{"preferEmbedded": preferEmbedded}
		status, body, err := s.invokeAPIHandler(ctx, s.openArtifact, http.MethodPost,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/open",
			map[string]string{"id": artifactID}, payload, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil
	}

	payload := map[string]any{"preferEmbedded": preferEmbedded}
	if hasProject && strings.TrimSpace(projectRef) != "" {
		payload["project"] = strings.TrimSpace(projectRef)
	}
	status, body, err := s.invokeAPIHandler(ctx, s.openWorkbench, http.MethodPost, "/api/open", nil, payload, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if status >= 400 {
		return mcpErrorFromHTTP(status, body, nil), nil
	}
	return mcpToolRawJSON(body), nil
}

func (s *Server) mcpCheck(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if err := rejectUnknownKeys(args, "artifact_id", "version", "agent"); err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	artifactID, err := reqString(args, "artifact_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	version, err := optInt(args, "version", 1, 0)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	target := "/api/artifacts/" + url.PathEscape(artifactID) + "/check"
	if version != nil {
		target += "?version=" + strconv.Itoa(*version)
	}
	status, body, err := s.invokeAPIHandler(ctx, s.checkArtifact, http.MethodPost, target, map[string]string{"id": artifactID}, nil, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if status >= 400 {
		return mcpErrorFromHTTP(status, body, nil), nil
	}
	return mcpToolRawJSON(body), nil
}

func (s *Server) mcpSnapshot(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if err := rejectUnknownKeys(args, "artifact_id", "path", "width", "height", "theme", "save_to", "agent"); err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	artifactID, err := reqString(args, "artifact_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	saveTo, hasSaveTo, err := optString(args, "save_to")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if hasSaveTo && strings.TrimSpace(saveTo) != "" {
		return mcpInvalidParams("save_to is only supported via the local stdio client (`studio mcp`); download from downloadUrl instead"), nil
	}
	relPath, _, err := optString(args, "path")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	width, err := optInt(args, "width", 1, 0)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	height, err := optInt(args, "height", 1, 0)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	theme, _, err := optEnum(args, "theme", "light", "dark")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}

	payload := map[string]any{
		"path":  relPath,
		"theme": theme,
	}
	if width != nil {
		payload["width"] = *width
	}
	if height != nil {
		payload["height"] = *height
	}
	status, body, err := s.invokeAPIHandler(ctx, s.snapshotArtifact, http.MethodPost,
		"/api/artifacts/"+url.PathEscape(artifactID)+"/snapshot",
		map[string]string{"id": artifactID}, payload, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if status >= 400 {
		return mcpErrorFromHTTP(status, body, nil), nil
	}
	var snapResp struct {
		Path        string `json:"path"`
		Size        int    `json:"size"`
		DownloadURL string `json:"downloadUrl"`
	}
	if err := json.Unmarshal(body, &snapResp); err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	pngPath := snapResp.Path
	if pngPath == "" {
		pngPath = filepath.Join(s.homeDir, "exports", artifactID, "snapshot.png")
	}
	pngBytes, err := os.ReadFile(pngPath)
	if err != nil {
		return mcpToolErr("internal_error", fmt.Sprintf("read snapshot PNG: %v", err), nil), nil
	}
	metaJSON, _ := json.Marshal(map[string]any{
		"downloadUrl": snapResp.DownloadURL,
		"size":        len(pngBytes),
	})
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.NewTextContent(string(metaJSON)),
			mcp.NewImageContent(base64.StdEncoding.EncodeToString(pngBytes), "image/png"),
		},
	}, nil
}

func (s *Server) mcpExport(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if err := rejectUnknownKeys(args, "artifact_id", "format", "width", "height", "theme", "landscape", "fps", "duration_sec", "sheet_name", "save_to", "agent"); err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	artifactID, err := reqString(args, "artifact_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	format, hasFormat, err := optEnum(args, "format",
		"png", "pdf", "html", "figma-html", "zip", "pptx", "docx", "md", "xlsx", "csv", "json", "svg", "mp4", "gif", "css", "design-md",
	)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if !hasFormat {
		return mcpInvalidParams("parameter \"format\" is required"), nil
	}
	saveTo, hasSaveTo, err := optString(args, "save_to")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if hasSaveTo && strings.TrimSpace(saveTo) != "" {
		return mcpInvalidParams("save_to is only supported via the local stdio client (`studio mcp`); download from downloadUrl instead"), nil
	}
	width, err := optInt(args, "width", 1, 0)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	height, err := optInt(args, "height", 1, 0)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	theme, _, err := optEnum(args, "theme", "light", "dark")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	landscape, _, err := optBool(args, "landscape")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	fps, err := optInt(args, "fps", 1, 0)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	durationSec, err := optFloat(args, "duration_sec")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	sheetName, _, err := optString(args, "sheet_name")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}

	payload := map[string]any{
		"format":    format,
		"theme":     theme,
		"landscape": landscape,
		"sheetName": sheetName,
	}
	if width != nil {
		payload["width"] = *width
	}
	if height != nil {
		payload["height"] = *height
	}
	if fps != nil {
		payload["fps"] = *fps
	}
	if durationSec != nil {
		payload["durationSec"] = *durationSec
	}
	status, body, err := s.invokeAPIHandler(ctx, s.exportArtifact, http.MethodPost,
		"/api/artifacts/"+url.PathEscape(artifactID)+"/export",
		map[string]string{"id": artifactID}, payload, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if status >= 400 {
		return mcpErrorFromHTTP(status, body, nil), nil
	}
	var expResp struct {
		DownloadURL string `json:"downloadUrl"`
		Size        int64  `json:"size"`
		MIMEType    string `json:"mimeType"`
	}
	if err := json.Unmarshal(body, &expResp); err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	return mcpToolJSON(map[string]any{
		"downloadUrl": expResp.DownloadURL,
		"size":        expResp.Size,
		"mimeType":    expResp.MIMEType,
	}), nil
}

func (s *Server) mcpUpload(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if err := rejectUnknownKeys(args, "content_base64", "local_path", "agent"); err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	localPath, hasLP, err := optString(args, "local_path")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if hasLP && strings.TrimSpace(localPath) != "" {
		return mcpInvalidParams("local_path is only supported via the local stdio client (`studio mcp`); send content_base64 or use studio mcp instead"), nil
	}
	b64, hasB64, err := optString(args, "content_base64")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if !hasB64 {
		return mcpInvalidParams("parameter \"content_base64\" is required"), nil
	}
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return mcpInvalidParams("invalid base64 in content_base64: %v", err), nil
	}
	status, body, err := s.invokeAPIHandler(ctx, s.uploadBlob, http.MethodPost, "/api/blobs", nil, decoded, nil)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	if status >= 400 {
		return mcpErrorFromHTTP(status, body, nil), nil
	}
	var blobResp struct {
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	}
	if err := json.Unmarshal(body, &blobResp); err != nil {
		return mcpToolErr("internal_error", err.Error(), nil), nil
	}
	return mcpToolJSON(map[string]any{
		"blob": blobResp.SHA256,
		"size": blobResp.Size,
	}), nil
}

func (s *Server) mcpData(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	action, hasAction, err := optEnum(args, "action", "get", "list", "set", "patch", "delete", "batch")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if !hasAction {
		return mcpInvalidParams("parameter \"action\" is required"), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	artifactID, err := reqString(args, "artifact_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}

	switch action {
	case "get", "list":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "path", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		rel, _, err := optString(args, "path")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		if action == "list" && rel != "" && !strings.HasSuffix(rel, "/") {
			rel += "/"
		}
		q := url.Values{}
		if rel != "" {
			q.Set("path", rel)
		}
		target := "/api/artifacts/" + url.PathEscape(artifactID) + "/data"
		if enc := q.Encode(); enc != "" {
			target += "?" + enc
		}
		status, body, err := s.invokeAPIHandler(ctx, s.getData, http.MethodGet, target, map[string]string{"id": artifactID}, nil, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil

	case "set":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "path", "value", "base_version", "message", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		rel, err := reqString(args, "path")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		val, hasVal := args["value"]
		if !hasVal {
			return mcpInvalidParams("parameter \"value\" is required for action \"set\""), nil
		}
		baseVer, err := optInt(args, "base_version", 1, 0)
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		message, _, err := optString(args, "message")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		payload := map[string]any{"value": val, "message": message}
		if baseVer != nil {
			payload["baseVersion"] = *baseVer
		}
		q := url.Values{}
		q.Set("path", rel)
		status, body, err := s.invokeAPIHandler(ctx, s.setData, http.MethodPut,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/data?"+q.Encode(),
			map[string]string{"id": artifactID}, payload, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, baseVer), nil
		}
		return mcpToolRawJSON(body), nil

	case "patch":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "path", "patch", "base_version", "message", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		rel, err := reqString(args, "path")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		rawPatch, hasPatch := args["patch"]
		if !hasPatch {
			return mcpInvalidParams("parameter \"patch\" is required for action \"patch\""), nil
		}
		patchObj, ok := rawPatch.(map[string]any)
		if !ok {
			return mcpInvalidParams("parameter \"patch\" must be a JSON object"), nil
		}
		baseVer, err := optInt(args, "base_version", 1, 0)
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		message, _, err := optString(args, "message")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		payload := map[string]any{"patch": patchObj, "message": message}
		if baseVer != nil {
			payload["baseVersion"] = *baseVer
		}
		q := url.Values{}
		q.Set("path", rel)
		status, body, err := s.invokeAPIHandler(ctx, s.patchData, http.MethodPatch,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/data?"+q.Encode(),
			map[string]string{"id": artifactID}, payload, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, baseVer), nil
		}
		return mcpToolRawJSON(body), nil

	case "delete":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "path", "base_version", "message", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		rel, err := reqString(args, "path")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		baseVer, err := optInt(args, "base_version", 1, 0)
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		message, _, err := optString(args, "message")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		var payload any
		if baseVer != nil || message != "" {
			m := map[string]any{"message": message}
			if baseVer != nil {
				m["baseVersion"] = *baseVer
			}
			payload = m
		}
		q := url.Values{}
		q.Set("path", rel)
		status, body, err := s.invokeAPIHandler(ctx, s.deleteData, http.MethodDelete,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/data?"+q.Encode(),
			map[string]string{"id": artifactID}, payload, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, baseVer), nil
		}
		return mcpToolRawJSON(body), nil

	case "batch":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "operations", "base_version", "message", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		rawOps, hasOps := args["operations"]
		if !hasOps {
			return mcpInvalidParams("parameter \"operations\" is required for action \"batch\""), nil
		}
		opsSlice, ok := rawOps.([]any)
		if !ok {
			return mcpInvalidParams("parameter \"operations\" must be an array"), nil
		}
		ops := make([]map[string]any, 0, len(opsSlice))
		for i, item := range opsSlice {
			obj, ok := item.(map[string]any)
			if !ok {
				return mcpInvalidParams("operations[%d] must be an object", i), nil
			}
			if err := rejectUnknownKeys(obj, "action", "path", "value"); err != nil {
				return mcpInvalidParams("operations[%d]: %v", i, err), nil
			}
			opAction, hasOpAction, err := optEnum(obj, "action", "set", "patch", "delete")
			if err != nil || !hasOpAction {
				return mcpInvalidParams("operations[%d].action must be one of set, patch, delete", i), nil
			}
			opPath, err := reqString(obj, "path")
			if err != nil {
				return mcpInvalidParams("operations[%d]: %v", i, err), nil
			}
			opMap := map[string]any{"action": opAction, "path": opPath}
			if opAction == "set" {
				v, ok := obj["value"]
				if !ok {
					return mcpInvalidParams("operations[%d].value is required for set", i), nil
				}
				opMap["value"] = v
			} else if opAction == "patch" {
				v, ok := obj["value"]
				if !ok {
					return mcpInvalidParams("operations[%d].value is required for patch", i), nil
				}
				if _, isObj := v.(map[string]any); !isObj {
					return mcpInvalidParams("operations[%d].value must be a JSON object for patch", i), nil
				}
				opMap["value"] = v
			} else if _, hasV := obj["value"]; hasV {
				return mcpInvalidParams("operations[%d].value is not allowed for delete", i), nil
			}
			ops = append(ops, opMap)
		}
		baseVer, err := optInt(args, "base_version", 1, 0)
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		message, _, err := optString(args, "message")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		payload := map[string]any{"operations": ops, "message": message}
		if baseVer != nil {
			payload["baseVersion"] = *baseVer
		}
		status, body, err := s.invokeAPIHandler(ctx, s.batchData, http.MethodPost,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/data/batch",
			map[string]string{"id": artifactID}, payload, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, baseVer), nil
		}
		return mcpToolRawJSON(body), nil
	}
	return mcpInvalidParams("unsupported action %q", action), nil
}

func parseMCPAnchor(args map[string]any) (*types.CommentAnchor, error) {
	raw, exists := args["anchor"]
	if !exists {
		return nil, nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("parameter \"anchor\" must be an object")
	}
	if err := rejectUnknownKeys(obj, "artboard", "selector", "summary", "x", "y", "width", "height", "time_sec", "tab_id", "cell_ref"); err != nil {
		return nil, fmt.Errorf("anchor: %v", err)
	}
	anchor := &types.CommentAnchor{}
	if v, _, err := optString(obj, "artboard"); err != nil {
		return nil, err
	} else {
		anchor.Artboard = v
	}
	if v, _, err := optString(obj, "selector"); err != nil {
		return nil, err
	} else {
		anchor.Selector = v
	}
	if v, _, err := optString(obj, "summary"); err != nil {
		return nil, err
	} else {
		anchor.Summary = v
	}
	if v, err := optFloat(obj, "x"); err != nil {
		return nil, err
	} else if v != nil {
		anchor.X = *v
	}
	if v, err := optFloat(obj, "y"); err != nil {
		return nil, err
	} else if v != nil {
		anchor.Y = *v
	}
	if v, err := optFloat(obj, "width"); err != nil {
		return nil, err
	} else if v != nil {
		anchor.Width = *v
	}
	if v, err := optFloat(obj, "height"); err != nil {
		return nil, err
	} else if v != nil {
		anchor.Height = *v
	}
	if v, err := optFloat(obj, "time_sec"); err != nil {
		return nil, err
	} else if v != nil {
		anchor.TimeSec = *v
	}
	if v, _, err := optString(obj, "tab_id"); err != nil {
		return nil, err
	} else {
		anchor.TabID = v
	}
	if v, _, err := optString(obj, "cell_ref"); err != nil {
		return nil, err
	} else {
		anchor.CellRef = v
	}
	return anchor, nil
}

func (s *Server) mcpComments(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	action, hasAction, err := optEnum(args, "action", "list", "add", "reply", "resolve", "pending")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if !hasAction {
		return mcpInvalidParams("parameter \"action\" is required"), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	switch action {
	case "list":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "include_resolved", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		artifactID, err := reqString(args, "artifact_id")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		inc, _, err := optBool(args, "include_resolved")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		target := "/api/artifacts/" + url.PathEscape(artifactID) + "/comments"
		if inc {
			target += "?includeResolved=1"
		}
		status, body, err := s.invokeAPIHandler(ctx, s.listComments, http.MethodGet, target, map[string]string{"id": artifactID}, nil, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil

	case "add":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "body", "anchor", "version", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		artifactID, err := reqString(args, "artifact_id")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		bodyText, err := reqString(args, "body")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		anchor, err := parseMCPAnchor(args)
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		ver, err := optInt(args, "version", 1, 0)
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		payload := map[string]any{"body": bodyText}
		if anchor != nil {
			payload["anchor"] = anchor
		}
		if ver != nil {
			payload["versionNumber"] = *ver
		}
		status, body, err := s.invokeAPIHandler(ctx, s.addComment, http.MethodPost,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/comments",
			map[string]string{"id": artifactID}, payload, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil

	case "reply":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "comment_id", "body", "anchor", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		artifactID, err := reqString(args, "artifact_id")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		commentID, err := reqString(args, "comment_id")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		bodyText, err := reqString(args, "body")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		anchor, err := parseMCPAnchor(args)
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		payload := map[string]any{"body": bodyText}
		if anchor != nil {
			payload["anchor"] = anchor
		}
		status, body, err := s.invokeAPIHandler(ctx, s.replyComment, http.MethodPost,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/comments/"+url.PathEscape(commentID)+"/reply",
			map[string]string{"id": artifactID, "commentId": commentID}, payload, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil

	case "resolve":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "comment_id", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		artifactID, err := reqString(args, "artifact_id")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		commentID, err := reqString(args, "comment_id")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		status, body, err := s.invokeAPIHandler(ctx, s.resolveComment, http.MethodPost,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/comments/"+url.PathEscape(commentID)+"/resolve",
			map[string]string{"id": artifactID, "commentId": commentID}, nil, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil

	case "pending":
		if err := rejectUnknownKeys(args, "action", "project", "artifact_id", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		project, _, err := optString(args, "project")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		artifactID, _, err := optString(args, "artifact_id")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		q := url.Values{}
		if project != "" {
			q.Set("project", project)
		}
		if artifactID != "" {
			q.Set("artifact", artifactID)
		}
		target := "/api/comments/pending"
		if enc := q.Encode(); enc != "" {
			target += "?" + enc
		}
		status, body, err := s.invokeAPIHandler(ctx, s.pendingComments, http.MethodGet, target, nil, nil, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil
	}
	return mcpInvalidParams("unsupported action %q", action), nil
}

func (s *Server) mcpProject(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	action, hasAction, err := optEnum(args, "action", "list", "create", "update")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if !hasAction {
		return mcpInvalidParams("parameter \"action\" is required"), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	switch action {
	case "list":
		if err := rejectUnknownKeys(args, "action", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		status, body, err := s.invokeAPIHandler(ctx, s.listProjects, http.MethodGet, "/api/projects", nil, nil, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil

	case "create":
		if err := rejectUnknownKeys(args, "action", "name", "slug", "description", "design_system_id", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		name, err := reqString(args, "name")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		slug, _, err := optString(args, "slug")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		desc, _, err := optString(args, "description")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		dsID, hasDS, err := optString(args, "design_system_id")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		payload := map[string]any{
			"name":        name,
			"slug":        slug,
			"description": desc,
		}
		if hasDS && strings.TrimSpace(dsID) != "" {
			payload["designSystemId"] = dsID
		}
		status, body, err := s.invokeAPIHandler(ctx, s.createProject, http.MethodPost, "/api/projects", nil, payload, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil

	case "update":
		if err := rejectUnknownKeys(args, "action", "project", "name", "description", "design_system_id", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		projectRef, err := reqString(args, "project")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		payload := map[string]any{}
		if name, hasName, err := optString(args, "name"); err != nil {
			return mcpInvalidParams("%v", err), nil
		} else if hasName {
			payload["name"] = name
		}
		if desc, hasDesc, err := optString(args, "description"); err != nil {
			return mcpInvalidParams("%v", err), nil
		} else if hasDesc {
			payload["description"] = desc
		}
		if dsID, hasDS, err := optString(args, "design_system_id"); err != nil {
			return mcpInvalidParams("%v", err), nil
		} else if hasDS {
			if strings.TrimSpace(dsID) == "" {
				payload["designSystemId"] = nil
			} else {
				payload["designSystemId"] = dsID
			}
		}
		status, body, err := s.invokeAPIHandler(ctx, s.updateProject, http.MethodPatch,
			"/api/projects/"+url.PathEscape(projectRef),
			map[string]string{"idOrSlug": projectRef}, payload, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil
	}
	return mcpInvalidParams("unsupported action %q", action), nil
}

func (s *Server) mcpDesignSystem(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	action, hasAction, err := optEnum(args, "action", "status", "install", "generate", "taste")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	if !hasAction {
		return mcpInvalidParams("parameter \"action\" is required"), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	artifactID, err := reqString(args, "artifact_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}

	switch action {
	case "status":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		status, body, err := s.invokeAPIHandler(ctx, s.getDesignSystemStatus, http.MethodGet,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/design-system",
			map[string]string{"id": artifactID}, nil, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil

	case "install":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "design_system_id", "base_version", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		dsID, _, err := optString(args, "design_system_id")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		baseVer, err := optInt(args, "base_version", 1, 0)
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		payload := map[string]any{}
		if strings.TrimSpace(dsID) != "" {
			payload["designSystemId"] = dsID
		}
		if baseVer != nil {
			payload["baseVersion"] = *baseVer
		}
		status, body, err := s.invokeAPIHandler(ctx, s.installDesignSystem, http.MethodPost,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/design-system/install",
			map[string]string{"id": artifactID}, payload, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, baseVer), nil
		}
		return mcpToolRawJSON(body), nil

	case "generate":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		status, body, err := s.invokeAPIHandler(ctx, s.generateDesignSystem, http.MethodPost,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/design-system/generate",
			map[string]string{"id": artifactID}, map[string]any{}, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil

	case "taste":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "url", "apply_to_tokens", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		targetURL, err := reqString(args, "url")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		applyToTokens, _, err := optBool(args, "apply_to_tokens")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		payload := map[string]any{
			"url":           targetURL,
			"applyToTokens": applyToTokens,
		}
		status, body, err := s.invokeAPIHandler(ctx, s.tasteArtifact, http.MethodPost,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/taste",
			map[string]string{"id": artifactID}, payload, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil
	}
	return mcpInvalidParams("unsupported action %q", action), nil
}

func (s *Server) mcpShare(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := extractArgMap(req)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	action, err := reqString(args, "action")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	agent, err := optAgent(args)
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}
	ctx = mcpPrincipalForCall(ctx, agent)

	artifactID, err := reqString(args, "artifact_id")
	if err != nil {
		return mcpInvalidParams("%v", err), nil
	}

	switch action {
	case "create":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "expires_in_hours", "label", "kind", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		expiresInHours, err := optInt(args, "expires_in_hours", minShareExpiryHours, maxShareExpiryHours)
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		label, hasLabel, err := optString(args, "label")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		kind, hasKind, err := optString(args, "kind")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		if hasKind && kind != "view" && kind != "agent" {
			return mcpInvalidParams("kind must be %q or %q", "view", "agent"), nil
		}
		payload := map[string]any{}
		if expiresInHours != nil {
			payload["expiresInHours"] = *expiresInHours
		}
		if hasLabel {
			payload["label"] = label
		}
		if hasKind {
			payload["kind"] = kind
		}
		status, body, err := s.invokeAPIHandler(ctx, s.createShare, http.MethodPost,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/shares",
			map[string]string{"id": artifactID}, payload, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil

	case "list":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		status, body, err := s.invokeAPIHandler(ctx, s.listShares, http.MethodGet,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/shares",
			map[string]string{"id": artifactID}, nil, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil

	case "revoke":
		if err := rejectUnknownKeys(args, "action", "artifact_id", "share_id", "agent"); err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		shareID, err := reqString(args, "share_id")
		if err != nil {
			return mcpInvalidParams("%v", err), nil
		}
		status, body, err := s.invokeAPIHandler(ctx, s.revokeShare, http.MethodDelete,
			"/api/artifacts/"+url.PathEscape(artifactID)+"/shares/"+url.PathEscape(shareID),
			map[string]string{"id": artifactID, "shareId": shareID}, nil, nil)
		if err != nil {
			return mcpToolErr("internal_error", err.Error(), nil), nil
		}
		if status >= 400 {
			return mcpErrorFromHTTP(status, body, nil), nil
		}
		return mcpToolRawJSON(body), nil
	}
	return mcpInvalidParams("unsupported action %q", action), nil
}
