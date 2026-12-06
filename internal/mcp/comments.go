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

// ArtifactComments executes review-comment and session-queue actions.
func (s *Server) ArtifactComments(ctx context.Context, args map[string]any) (any, error) {
	action := strings.ToLower(strings.TrimSpace(argString(args, "action")))
	if action == "pending" {
		sessionID := argStringAny(args, "session_id", "sessionId")
		if sessionID == "" {
			return nil, fmt.Errorf("sessionId is required for pending")
		}
		comments, err := s.store.PendingCommentsForSession(sessionID)
		if err != nil {
			return nil, err
		}
		if comments == nil {
			comments = make([]*types.Comment, 0)
		}
		return map[string]any{"comments": comments}, nil
	}
	artifact, err := s.requireArtifact(args)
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
	base := "/api/artifacts/" + url.PathEscape(artifact.ID) + "/comments"
	if s.daemonReachable(ctx) {
		var result map[string]any
		switch action {
		case "list":
			path := base + "?includeResolved=0"
			if includeResolved {
				path = base + "?includeResolved=1"
			}
			err = s.doDaemonJSON(ctx, http.MethodGet, path, nil, &result)
		case "add":
			err = s.doDaemonJSON(ctx, http.MethodPost, base, map[string]any{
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
			err = s.doDaemonJSON(ctx, http.MethodPost, base+"/"+url.PathEscape(commentID)+"/reply", map[string]any{"author": author, "body": body, "anchor": anchor}, &result)
		case "resolve":
			commentID := argStringAny(args, "comment_id", "commentId")
			if commentID == "" {
				return nil, fmt.Errorf("commentId is required for resolve")
			}
			err = s.doDaemonJSON(ctx, http.MethodPost, base+"/"+url.PathEscape(commentID)+"/resolve", map[string]any{}, &result)
		default:
			return nil, fmt.Errorf("unsupported ArtifactComments action %q", action)
		}
		if err != nil {
			return nil, err
		}
		return result, nil
	}
	switch action {
	case "list":
		comments, err := s.store.ListComments(artifact.ID, includeResolved)
		if err != nil {
			return nil, err
		}
		if comments == nil {
			comments = make([]*types.Comment, 0)
		}
		return map[string]any{"comments": comments}, nil
	case "add":
		if strings.TrimSpace(body) == "" {
			return nil, fmt.Errorf("body is required")
		}
		var comment *types.Comment
		if parentID != "" {
			parent, err := s.store.GetComment(parentID)
			if err != nil {
				return nil, err
			}
			if parent.ArtifactID != artifact.ID {
				return nil, fmt.Errorf("parent comment belongs to another artifact")
			}
			comment, err = s.store.ReplyComment(parentID, author, body, anchor)
			if err != nil {
				return nil, err
			}
		} else {
			comment, err = s.store.AddComment(&types.Comment{ArtifactID: artifact.ID, Author: author, Body: body, Anchor: anchor})
			if err != nil {
				return nil, err
			}
		}
		return map[string]any{"comment": comment}, nil
	case "reply":
		commentID := argStringAny(args, "comment_id", "commentId")
		if commentID == "" {
			commentID = parentID
		}
		if commentID == "" {
			return nil, fmt.Errorf("commentId or parentId is required for reply")
		}
		if strings.TrimSpace(body) == "" {
			return nil, fmt.Errorf("body is required")
		}
		parent, err := s.store.GetComment(commentID)
		if err != nil {
			return nil, err
		}
		if parent.ArtifactID != artifact.ID {
			return nil, fmt.Errorf("parent comment belongs to another artifact")
		}
		comment, err := s.store.ReplyComment(commentID, author, body, anchor)
		if err != nil {
			return nil, err
		}
		return map[string]any{"comment": comment}, nil
	case "resolve":
		commentID := argStringAny(args, "comment_id", "commentId")
		if commentID == "" {
			return nil, fmt.Errorf("commentId is required for resolve")
		}
		comment, err := s.store.GetComment(commentID)
		if err != nil {
			return nil, err
		}
		if comment.ArtifactID != artifact.ID {
			return nil, fmt.Errorf("comment belongs to another artifact")
		}
		if err := s.store.ResolveComment(commentID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	default:
		return nil, fmt.Errorf("unsupported ArtifactComments action %q", action)
	}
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
