package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/agent-studio/studio/internal/types"
)

// ArtifactComments executes review-comment and pending-queue actions through
// the daemon HTTP API.
func (s *Server) ArtifactComments(ctx context.Context, args map[string]any) (any, error) {
	action := strings.ToLower(strings.TrimSpace(argString(args, "action")))
	if err := s.ensureDaemon(ctx); err != nil {
		return nil, err
	}
	if action == "pending" {
		query := url.Values{}
		if sid := argStringAny(args, "session_id", "sessionId"); sid != "" {
			query.Set("sessionId", sid)
		}
		if proj := argString(args, "project"); proj != "" {
			query.Set("project", proj)
		}
		if artID := argStringAny(args, "artifact_id", "artifactId", "artifact", "id"); artID != "" {
			query.Set("artifact", artID)
		}
		if len(query) == 0 {
			return nil, fmt.Errorf("sessionId, project, or artifact is required for pending")
		}
		var result map[string]any
		if err := s.doDaemonJSON(ctx, http.MethodGet, "/api/comments/pending?"+query.Encode(), nil, &result); err != nil {
			return nil, err
		}
		return result, nil
	}

	id, err := requireID(args)
	if err != nil {
		return nil, err
	}
	anchor, err := commentAnchor(args["anchor"])
	if err != nil {
		return nil, err
	}
	author := argString(args, "author")
	if author == "" {
		author = "user"
	}
	body := argString(args, "body")
	parentID := argStringAny(args, "parent_id", "parentId")
	includeResolved := argBoolAny(args, false, "include_resolved", "includeResolved")
	base := "/api/artifacts/" + url.PathEscape(id) + "/comments"
	headers := agentHeaders(args)

	var result map[string]any
	switch action {
	case "list":
		path := base + "?includeResolved=0"
		if includeResolved {
			path = base + "?includeResolved=1"
		}
		err = s.doDaemonJSON(ctx, http.MethodGet, path, nil, &result)
	case "add":
		err = s.doDaemonJSONWithHeaders(ctx, http.MethodPost, base, headers, map[string]any{
			"author": author, "body": body, "parentId": parentID, "anchor": anchor,
		}, &result)
	case "reply":
		commentID := argStringAny(args, "comment_id", "commentId")
		if commentID == "" {
			commentID = parentID
		}
		if commentID == "" {
			return nil, fmt.Errorf("commentId or parentId is required for reply")
		}
		err = s.doDaemonJSONWithHeaders(ctx, http.MethodPost, base+"/"+url.PathEscape(commentID)+"/reply", headers, map[string]any{
			"author": author, "body": body, "anchor": anchor,
		}, &result)
	case "resolve":
		commentID := argStringAny(args, "comment_id", "commentId")
		if commentID == "" {
			return nil, fmt.Errorf("commentId is required for resolve")
		}
		err = s.doDaemonJSONWithHeaders(ctx, http.MethodPost, base+"/"+url.PathEscape(commentID)+"/resolve", headers, map[string]any{}, &result)
	default:
		return nil, fmt.Errorf("unsupported ArtifactComments action %q", action)
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

func commentAnchor(value any) (*types.CommentAnchor, error) {
	if value == nil {
		return nil, nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var anchor types.CommentAnchor
	if err := json.Unmarshal(data, &anchor); err != nil {
		return nil, fmt.Errorf("invalid comment anchor: %w", err)
	}
	return &anchor, nil
}
