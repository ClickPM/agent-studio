package client

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const inlineUploadThreshold = 256 * 1024 // stream blobs above 256 KiB or when binary

// PublishDirOptions configures Client.PublishDirectory.
type PublishDirOptions struct {
	ArtifactID     string
	Project        string
	Type           string
	Title          string
	DesignSystemID string
	Dir            string
	Message        string
	BaseVersion    *int
	ReplaceAll     bool
	Check          *bool
	PreferEmbedded bool
}

// PublishDirectory walks opts.Dir, uploads binary/large files as blobs, and
// either creates a new artifact or publishes a new version of opts.ArtifactID.
func (c *Client) PublishDirectory(ctx context.Context, opts PublishDirOptions) (map[string]any, error) {
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		return nil, fmt.Errorf("--dir is required")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%q is not a directory", dir)
	}

	type diskFile struct {
		rel  string
		full string
	}
	var files []diskFile
	err = filepath.WalkDir(dir, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == dir {
			return nil
		}
		name := entry.Name()
		if entry.IsDir() {
			if name == ".git" || name == ".studio" {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlinks are not allowed in publish directory: %s", current)
		}
		rel, err := filepath.Rel(dir, current)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if strings.HasPrefix(relSlash, ".studio/") || relSlash == ".studio" {
			return nil
		}
		files = append(files, diskFile{rel: relSlash, full: current})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })

	inputs := make([]map[string]any, 0, len(files))
	for _, f := range files {
		fi, err := os.Stat(f.full)
		if err != nil {
			return nil, err
		}
		useBlob := fi.Size() > inlineUploadThreshold
		var data []byte
		if !useBlob {
			data, err = os.ReadFile(f.full)
			if err != nil {
				return nil, err
			}
			if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
				useBlob = true
			}
		}
		if useBlob {
			sha, _, err := c.UploadLocalFile(ctx, f.full)
			if err != nil {
				return nil, fmt.Errorf("upload %s: %w", f.rel, err)
			}
			inputs = append(inputs, map[string]any{
				"path": f.rel,
				"blob": sha,
			})
		} else {
			inputs = append(inputs, map[string]any{
				"path":     f.rel,
				"content":  string(data),
				"encoding": "utf8",
			})
		}
	}

	if strings.TrimSpace(opts.ArtifactID) == "" {
		if strings.TrimSpace(opts.Type) == "" {
			return nil, fmt.Errorf("--type is required when publishing a new artifact")
		}
		body := map[string]any{
			"project":        opts.Project,
			"type":           opts.Type,
			"title":          opts.Title,
			"designSystemId": opts.DesignSystemID,
			"files":          inputs,
			"replaceAll":     opts.ReplaceAll,
			"message":        opts.Message,
			"preferEmbedded": opts.PreferEmbedded,
		}
		if opts.Check != nil {
			body["check"] = *opts.Check
		}
		var result map[string]any
		if err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts", nil, body, &result); err != nil {
			return nil, err
		}
		return result, nil
	}

	baseVersion := opts.BaseVersion
	if baseVersion == nil {
		art, err := c.GetArtifact(ctx, opts.ArtifactID)
		if err != nil {
			return nil, err
		}
		if artObj, ok := art["artifact"].(map[string]any); ok {
			if cv, ok := artObj["currentVersion"].(float64); ok && cv >= 1 {
				v := int(cv)
				baseVersion = &v
			}
		}
	}
	if baseVersion == nil {
		return nil, fmt.Errorf("could not determine current version of artifact %s", opts.ArtifactID)
	}
	body := map[string]any{
		"baseVersion":    *baseVersion,
		"files":          inputs,
		"replaceAll":     opts.ReplaceAll,
		"message":        opts.Message,
		"preferEmbedded": opts.PreferEmbedded,
	}
	if opts.Check != nil {
		body["check"] = *opts.Check
	}
	var result map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(opts.ArtifactID)+"/versions", nil, body, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// Projects

func (c *Client) ListProjects(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodGet, "/api/projects", nil, nil, &out)
	return out, err
}

func (c *Client) CreateProject(ctx context.Context, name, slug, description, designSystemID string) (map[string]any, error) {
	body := map[string]any{
		"name":        name,
		"slug":        slug,
		"description": description,
	}
	if strings.TrimSpace(designSystemID) != "" {
		body["designSystemId"] = designSystemID
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/projects", nil, body, &out)
	return out, err
}

// Artifacts & Versions

func (c *Client) CreateArtifact(ctx context.Context, project, typeID, title, dsID string) (map[string]any, error) {
	body := map[string]any{
		"project":        project,
		"type":           typeID,
		"title":          title,
		"designSystemId": dsID,
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts", nil, body, &out)
	return out, err
}

func (c *Client) ListArtifacts(ctx context.Context, project, typeID, query string, includeDeleted bool, limit int) (map[string]any, error) {
	q := url.Values{}
	if project != "" {
		q.Set("project", project)
	}
	if typeID != "" {
		q.Set("type", typeID)
	}
	if query != "" {
		q.Set("q", query)
	}
	if includeDeleted {
		q.Set("includeDeleted", "true")
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/api/artifacts"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodGet, path, nil, nil, &out)
	return out, err
}

func (c *Client) GetArtifact(ctx context.Context, id string) (map[string]any, error) {
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodGet, "/api/artifacts/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

func (c *Client) OpenArtifact(ctx context.Context, id string, preferEmbedded bool) (map[string]any, error) {
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(id)+"/open", nil, map[string]any{
		"preferEmbedded": preferEmbedded,
	}, &out)
	return out, err
}

func (c *Client) CheckArtifact(ctx context.Context, id string, version int) (map[string]any, error) {
	path := "/api/artifacts/" + url.PathEscape(id) + "/check"
	if version > 0 {
		path += "?version=" + strconv.Itoa(version)
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, path, nil, nil, &out)
	return out, err
}

func (c *Client) History(ctx context.Context, id string, limit, before, fromVer, toVer int) (map[string]any, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if before > 0 {
		q.Set("before", strconv.Itoa(before))
	}
	path := "/api/artifacts/" + url.PathEscape(id) + "/versions"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out map[string]any
	if err := c.DoJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	if fromVer > 0 {
		dq := url.Values{}
		dq.Set("from", strconv.Itoa(fromVer))
		if toVer > 0 {
			dq.Set("to", strconv.Itoa(toVer))
		}
		var diff any
		if err := c.DoJSON(ctx, http.MethodGet, "/api/artifacts/"+url.PathEscape(id)+"/diff?"+dq.Encode(), nil, nil, &diff); err != nil {
			return nil, err
		}
		out["diff"] = diff
	}
	return out, nil
}

func (c *Client) Rollback(ctx context.Context, id string, toVersion int, baseVersion *int, message string) (map[string]any, error) {
	body := map[string]any{
		"toVersion": toVersion,
		"message":   message,
	}
	if baseVersion != nil {
		body["baseVersion"] = *baseVersion
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(id)+"/rollback", nil, body, &out)
	return out, err
}

// Rendering & Exports

func (c *Client) Snapshot(ctx context.Context, id, relPath string, width, height int, theme string) (map[string]any, error) {
	body := map[string]any{
		"path":   relPath,
		"width":  width,
		"height": height,
		"theme":  theme,
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(id)+"/snapshot", nil, body, &out)
	return out, err
}

func (c *Client) Export(ctx context.Context, id, format string, width, height, fps int, durationSec float64, theme string, landscape bool, sheetName string) (map[string]any, error) {
	body := map[string]any{
		"format":      format,
		"width":       width,
		"height":      height,
		"fps":         fps,
		"durationSec": durationSec,
		"theme":       theme,
		"landscape":   landscape,
		"sheetName":   sheetName,
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(id)+"/export", nil, body, &out)
	return out, err
}

// Data

func (c *Client) GetData(ctx context.Context, id, relPath string) (map[string]any, error) {
	q := url.Values{}
	if relPath != "" {
		q.Set("path", relPath)
	}
	path := "/api/artifacts/" + url.PathEscape(id) + "/data"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodGet, path, nil, nil, &out)
	return out, err
}

func (c *Client) ListData(ctx context.Context, id, relPath string) (map[string]any, error) {
	if relPath != "" && !strings.HasSuffix(relPath, "/") {
		relPath += "/"
	}
	return c.GetData(ctx, id, relPath)
}

func (c *Client) SetData(ctx context.Context, id, relPath string, value any) (map[string]any, error) {
	q := url.Values{}
	q.Set("path", relPath)
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPut, "/api/artifacts/"+url.PathEscape(id)+"/data?"+q.Encode(), nil, map[string]any{"value": value}, &out)
	return out, err
}

func (c *Client) PatchData(ctx context.Context, id, relPath string, patch map[string]any) (map[string]any, error) {
	q := url.Values{}
	q.Set("path", relPath)
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPatch, "/api/artifacts/"+url.PathEscape(id)+"/data?"+q.Encode(), nil, map[string]any{"patch": patch}, &out)
	return out, err
}

func (c *Client) DeleteData(ctx context.Context, id, relPath string) (map[string]any, error) {
	q := url.Values{}
	q.Set("path", relPath)
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodDelete, "/api/artifacts/"+url.PathEscape(id)+"/data?"+q.Encode(), nil, nil, &out)
	return out, err
}

// Comments

func (c *Client) ListComments(ctx context.Context, id string, includeResolved bool) (map[string]any, error) {
	path := "/api/artifacts/" + url.PathEscape(id) + "/comments"
	if includeResolved {
		path += "?includeResolved=1"
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodGet, path, nil, nil, &out)
	return out, err
}

func (c *Client) AddComment(ctx context.Context, id, body string, anchor any) (map[string]any, error) {
	payload := map[string]any{"body": body}
	if anchor != nil {
		payload["anchor"] = anchor
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(id)+"/comments", nil, payload, &out)
	return out, err
}

func (c *Client) ReplyComment(ctx context.Context, id, commentID, body string, anchor any) (map[string]any, error) {
	payload := map[string]any{"body": body}
	if anchor != nil {
		payload["anchor"] = anchor
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(id)+"/comments/"+url.PathEscape(commentID)+"/reply", nil, payload, &out)
	return out, err
}

func (c *Client) ResolveComment(ctx context.Context, id, commentID string) (map[string]any, error) {
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(id)+"/comments/"+url.PathEscape(commentID)+"/resolve", nil, map[string]any{}, &out)
	return out, err
}

func (c *Client) PendingComments(ctx context.Context, project, artifactID string) (map[string]any, error) {
	q := url.Values{}
	if project != "" {
		q.Set("project", project)
	}
	if artifactID != "" {
		q.Set("artifact", artifactID)
	}
	path := "/api/comments/pending"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodGet, path, nil, nil, &out)
	return out, err
}

// Design System & Taste

func (c *Client) GenerateDesignSystem(ctx context.Context, dsID string) (map[string]any, error) {
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(dsID)+"/design-system/generate", nil, map[string]any{}, &out)
	return out, err
}

func (c *Client) InstallDesignSystem(ctx context.Context, dsID, targetID string) (map[string]any, error) {
	body := map[string]any{}
	if strings.TrimSpace(dsID) != "" {
		body["designSystemId"] = dsID
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(targetID)+"/design-system/install", nil, body, &out)
	return out, err
}

func (c *Client) Taste(ctx context.Context, targetURL, applyDSID string) (map[string]any, error) {
	if strings.TrimSpace(applyDSID) != "" {
		var out map[string]any
		err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(applyDSID)+"/taste", nil, map[string]any{
			"url":           targetURL,
			"applyToTokens": true,
		}, &out)
		return out, err
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/taste", nil, map[string]any{"url": targetURL}, &out)
	return out, err
}

// Auth

func (c *Client) CreateToken(ctx context.Context, name, role string) (map[string]any, error) {
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/tokens", nil, map[string]any{"name": name, "role": role}, &out)
	return out, err
}

func (c *Client) ListTokens(ctx context.Context, includeRevoked bool) (map[string]any, error) {
	path := "/api/tokens"
	if includeRevoked {
		path += "?includeRevoked=1"
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodGet, path, nil, nil, &out)
	return out, err
}

func (c *Client) RevokeToken(ctx context.Context, name string) (map[string]any, error) {
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodDelete, "/api/tokens/"+url.PathEscape(name), nil, nil, &out)
	return out, err
}

func (c *Client) CreateLoginLink(ctx context.Context, next string) (map[string]any, error) {
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/auth/login-links", nil, map[string]any{"next": next}, &out)
	return out, err
}

// Admin operations (§5.4)

// GC invokes POST /api/admin/gc with optional purgeAfter and blobGrace durations.
func (c *Client) GC(ctx context.Context, purgeAfter, blobGrace string) (map[string]any, error) {
	body := map[string]any{}
	if strings.TrimSpace(purgeAfter) != "" {
		body["purgeAfter"] = strings.TrimSpace(purgeAfter)
	}
	if strings.TrimSpace(blobGrace) != "" {
		body["blobGrace"] = strings.TrimSpace(blobGrace)
	}
	var out map[string]any
	err := c.DoJSON(ctx, http.MethodPost, "/api/admin/gc", nil, body, &out)
	return out, err
}

// Stop requests a graceful shutdown via POST /api/admin/shutdown and waits for
// a local daemon to exit cleanly. It never auto-starts a daemon; when no local
// daemon is running it returns {"running": false}, nil.
func (c *Client) Stop(ctx context.Context) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.explicitServer {
		var out map[string]any
		if err := c.doJSONDirect(ctx, c.BaseURL(), http.MethodPost, "/api/admin/shutdown", nil, map[string]any{}, &out); err != nil {
			return nil, err
		}
		return map[string]any{"running": true, "stopped": true}, nil
	}

	meta, ok := c.readDaemonMetadata()
	if !ok {
		return map[string]any{"running": false}, nil
	}
	selfPID := os.Getpid()
	alive := meta.PID > 0 && meta.PID != selfPID && processAlive(meta.PID)
	if !c.healthzOK(ctx, meta.URL) {
		if !alive {
			return map[string]any{"running": false}, nil
		}
	}

	var out map[string]any
	if err := c.doJSONDirect(ctx, meta.URL, http.MethodPost, "/api/admin/shutdown", nil, map[string]any{}, &out); err != nil {
		// If the daemon exited concurrently with our request, treat as stopped.
		var apiErr *APIError
		if !isAPIError(err, &apiErr) && !c.healthzOK(ctx, meta.URL) && !(meta.PID > 0 && meta.PID != selfPID && processAlive(meta.PID)) {
			return map[string]any{"running": false}, nil
		}
		return nil, err
	}

	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	stopped := func() bool {
		if meta.PID > 0 && meta.PID != selfPID && processAlive(meta.PID) {
			return false
		}
		if c.daemonMetadataMatchesPID(meta.PID) {
			return false
		}
		return !c.healthzOK(ctx, meta.URL)
	}

	for {
		if stopped() {
			return map[string]any{
				"running": true,
				"stopped": true,
				"pid":     meta.PID,
			}, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, fmt.Errorf("daemon (pid %d) did not exit within 15s", meta.PID)
		case <-ticker.C:
		}
	}
}

func isAPIError(err error, target **APIError) bool {
	if err == nil {
		return false
	}
	if apiErr, ok := err.(*APIError); ok {
		*target = apiErr
		return true
	}
	return false
}

// CreateShare creates a read-only share link for artifactID.
func (c *Client) CreateShare(ctx context.Context, artifactID string, expiresInHours *int, label, kind string) (map[string]any, error) {
	body := map[string]any{}
	if expiresInHours != nil {
		body["expiresInHours"] = *expiresInHours
	}
	if strings.TrimSpace(label) != "" {
		body["label"] = strings.TrimSpace(label)
	}
	if strings.TrimSpace(kind) != "" {
		body["kind"] = strings.TrimSpace(kind)
	}
	var out map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(artifactID)+"/shares", nil, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListShares lists share links for artifactID.
func (c *Client) ListShares(ctx context.Context, artifactID string) (map[string]any, error) {
	var out map[string]any
	if err := c.DoJSON(ctx, http.MethodGet, "/api/artifacts/"+url.PathEscape(artifactID)+"/shares", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// RevokeShare revokes shareID on artifactID.
func (c *Client) RevokeShare(ctx context.Context, artifactID, shareID string) (map[string]any, error) {
	var out map[string]any
	if err := c.DoJSON(ctx, http.MethodDelete, "/api/artifacts/"+url.PathEscape(artifactID)+"/shares/"+url.PathEscape(shareID), nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}
