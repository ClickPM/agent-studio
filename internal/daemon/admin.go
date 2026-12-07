package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultGCPurgeAfter is the default retention for soft-deleted artifacts (§5.4).
	DefaultGCPurgeAfter = 30 * 24 * time.Hour
	// DefaultGCBlobGrace is the default minimum age before unreferenced blobs are deleted (§5.4).
	DefaultGCBlobGrace = 24 * time.Hour
	// DefaultGCInterval is the daemon's periodic background GC cadence (§5.4).
	DefaultGCInterval = 6 * time.Hour
)

// GCResult summarizes one garbage-collection pass (§5.4).
type GCResult struct {
	PurgedArtifacts int   `json:"purgedArtifacts"`
	DeletedBlobs    int   `json:"deletedBlobs"`
	FreedBytes      int64 `json:"freedBytes"`
}

// ParseDurationWithDays parses a non-negative duration supporting Go's
// time.ParseDuration units plus day suffixes ("d" = 24h), such as "30d",
// "1d12h", "24h", or "0s".
func ParseDurationWithDays(raw string) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("duration is empty")
	}
	if strings.HasPrefix(s, "-") {
		return 0, fmt.Errorf("duration %q must not be negative", raw)
	}
	if s == "0" {
		return 0, nil
	}
	if !strings.ContainsRune(s, 'd') {
		d, err := time.ParseDuration(s)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q: %w", raw, err)
		}
		if d < 0 {
			return 0, fmt.Errorf("duration %q must not be negative", raw)
		}
		return d, nil
	}

	var total time.Duration
	i := 0
	for i < len(s) {
		numStart := i
		hasDot := false
		for i < len(s) {
			c := s[i]
			if c >= '0' && c <= '9' {
				i++
				continue
			}
			if c == '.' && !hasDot {
				hasDot = true
				i++
				continue
			}
			break
		}
		if i == numStart {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
		numStr := s[numStart:i]
		unitStart := i
		for i < len(s) && (s[i] < '0' || s[i] > '9') && s[i] != '.' {
			i++
		}
		unit := s[unitStart:i]
		if unit == "" {
			return 0, fmt.Errorf("invalid duration %q: missing unit", raw)
		}
		var seg time.Duration
		if unit == "d" {
			val, err := strconv.ParseFloat(numStr, 64)
			if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
				return 0, fmt.Errorf("invalid duration %q", raw)
			}
			ns := val * float64(24*time.Hour)
			if ns > float64(math.MaxInt64) {
				return 0, fmt.Errorf("duration %q overflows", raw)
			}
			seg = time.Duration(ns)
		} else {
			d, err := time.ParseDuration(numStr + unit)
			if err != nil || d < 0 {
				return 0, fmt.Errorf("invalid duration %q: %w", raw, err)
			}
			seg = d
		}
		if total > math.MaxInt64-seg {
			return 0, fmt.Errorf("duration %q overflows", raw)
		}
		total += seg
	}
	return total, nil
}

// RunGC hard-deletes soft-deleted artifacts older than purgeAfter (including
// versions, version_files, comments, activity rows, work tree, and export cache),
// deletes unreferenced blobs older than blobGrace (rows and files), and prunes
// expired browser sessions and login codes.
func (s *Server) RunGC(ctx context.Context, purgeAfter, blobGrace time.Duration) (GCResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if purgeAfter < 0 {
		return GCResult{}, fmt.Errorf("%w: purgeAfter must not be negative", errInvalidRequest)
	}
	if blobGrace < 0 {
		return GCResult{}, fmt.Errorf("%w: blobGrace must not be negative", errInvalidRequest)
	}

	s.gcMu.Lock()
	defer s.gcMu.Unlock()

	now := s.nowTime()
	purgeCutoff := now.Add(-purgeAfter)
	blobCutoff := now.Add(-blobGrace)

	var res GCResult

	// 1. Hard-delete soft-deleted artifacts older than purgeAfter.
	purgedIDs, err := s.store.PurgeSoftDeletedArtifacts(ctx, purgeCutoff)
	if err != nil {
		return res, err
	}
	for _, id := range purgedIDs {
		workDir := filepath.Join(s.homeDir, "artifacts", id)
		if err := os.RemoveAll(workDir); err != nil {
			log.Printf("daemon: gc remove work tree %s: %v", workDir, err)
		}
		exportDir := filepath.Join(s.homeDir, "exports", id)
		if err := os.RemoveAll(exportDir); err != nil {
			log.Printf("daemon: gc remove export cache %s: %v", exportDir, err)
		}
	}
	res.PurgedArtifacts = len(purgedIDs)

	// 2. Delete unreferenced blobs tracked in SQLite that are older than blobGrace.
	unreferenced, err := s.store.ListUnreferencedBlobs(ctx)
	if err != nil {
		return res, err
	}
	for _, blob := range unreferenced {
		if blob.CreatedAt.After(blobCutoff) {
			continue
		}
		freed, deleted, err := s.versioning.DeleteUnreferencedBlob(ctx, blob.SHA256)
		if err != nil {
			return res, err
		}
		if !deleted {
			continue
		}
		res.DeletedBlobs++
		res.FreedBytes += freed
	}

	// 3. Delete stray on-disk blobs with no DB row (e.g. after a rolled-back migration, §13.7).
	if err := s.blobs.Walk(func(sha string, _ int64, modTime time.Time) error {
		if modTime.After(blobCutoff) {
			return nil
		}
		freed, deleted, err := s.versioning.DeleteUntrackedBlobFile(ctx, sha)
		if err != nil {
			return err
		}
		if !deleted {
			return nil
		}
		res.DeletedBlobs++
		res.FreedBytes += freed
		return nil
	}); err != nil {
		return res, err
	}

	// 4. Prune expired sessions and expired/used login codes (§4.2).
	if err := s.store.PurgeExpiredAuth(ctx, now); err != nil {
		log.Printf("daemon: gc purge expired auth: %v", err)
	}

	return res, nil
}

func (s *Server) adminGC(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PurgeAfter string `json:"purgeAfter"`
		BlobGrace  string `json:"blobGrace"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := s.decodeJSON(r, &body); err != nil {
			writeServiceError(w, err)
			return
		}
	}

	purgeAfter := DefaultGCPurgeAfter
	if strings.TrimSpace(body.PurgeAfter) != "" {
		parsed, err := ParseDurationWithDays(body.PurgeAfter)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("invalid purgeAfter: %v", err))
			return
		}
		purgeAfter = parsed
	}

	blobGrace := DefaultGCBlobGrace
	if strings.TrimSpace(body.BlobGrace) != "" {
		parsed, err := ParseDurationWithDays(body.BlobGrace)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("invalid blobGrace: %v", err))
			return
		}
		blobGrace = parsed
	}

	res, err := s.RunGC(r.Context(), purgeAfter, blobGrace)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) adminShutdown(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"stopping": true})
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	go s.requestShutdown()
}

func removeOwnDaemonMetadata(homeDir string, pid int) {
	path := filepath.Join(homeDir, "daemon.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var metadata struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(data, &metadata) == nil && metadata.PID == pid {
		_ = os.Remove(path)
	}
}
