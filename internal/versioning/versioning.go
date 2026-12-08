// Package versioning implements Platform v2's single atomic write path,
// immutable version history, diffing, rollback, and work-tree materialization.
package versioning

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"mime"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/artifact-studio/studio/internal/blobstore"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/google/uuid"
)

// Default manifest limits from platform-v2 §5.3.
const (
	DefaultMaxVersionFiles = 5000
	DefaultMaxVersionBytes = int64(1 << 30) // 1 GiB
)

// UnsafePathError is returned when a path violates §5.3 path rules or causes a
// case-folding / file-vs-directory collision in the resulting manifest.
type UnsafePathError = store.UnsafePathError

// ValidatePath validates a single artifact-relative path against §5.3 rules.
func ValidatePath(p string) error { return store.ValidatePath(p) }

// ConflictError reports an optimistic concurrency mismatch on BaseVersion.
type ConflictError struct {
	Current int
	Base    int
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("version conflict: artifact is at v%d, base_version was %d", e.Current, e.Base)
}

// BlobMissingError reports a Change referencing a BlobSHA256 absent from the blobstore.
type BlobMissingError struct {
	SHA256 string
}

func (e *BlobMissingError) Error() string {
	return fmt.Sprintf("blob missing: %s", e.SHA256)
}

// PathNotFoundError reports a delete targeting a path absent from the artifact manifest.
type PathNotFoundError struct {
	Path string
}

func (e *PathNotFoundError) Error() string {
	return fmt.Sprintf("path not found: %s", e.Path)
}

// TooLargeError reports a blob, file-count, or total-bytes limit violation.
type TooLargeError struct {
	Reason string
}

func (e *TooLargeError) Error() string { return e.Reason }

// InvalidRequestError reports malformed commit arguments.
type InvalidRequestError struct {
	Reason string
}

func (e *InvalidRequestError) Error() string { return e.Reason }

// Principal identifies who initiated a commit.
type Principal struct {
	TokenName    string `json:"tokenName"`
	Actor        string `json:"actor"` // "agent" | "user" | "system"
	AgentLabel   string `json:"agentLabel"`
	MCPSessionID string `json:"mcpSessionId,omitempty"`
}

// Change describes one file write or deletion inside a CommitRequest.
// For non-deletes, either Content or BlobSHA256 is used (never both).
type Change struct {
	Path       string
	Delete     bool
	Content    []byte
	BlobSHA256 string
}

// CreateSpec provides metadata when creating a new artifact with version 1 in
// the same atomic commit transaction.
type CreateSpec struct {
	ProjectID string // ID or slug; empty selects the default project
	Type      types.ArtifactTypeID
	Title     string
}

// MetadataUpdate optionally updates artifact metadata columns inside the same
// SQLite transaction as a Commit.
type MetadataUpdate struct {
	DesignSystemID      *string // nil = leave unchanged; "" = clear; non-empty = set
	DesignSystemVersion *int    // nil = leave unchanged; <=0 = clear; >0 = set
}

// CommitRequest describes one atomic versioned mutation (or artifact creation).
type CommitRequest struct {
	ArtifactID    string
	BaseVersion   *int
	Kind          string
	Message       string
	Principal     Principal
	Changes       []Change
	ReplaceAll    bool
	StrictDeletes bool
	Create        *CreateSpec
	Metadata      *MetadataUpdate
	RestoredFrom  *int
}

// VersionChanges lists paths added, modified, and deleted relative to the prior version.
type VersionChanges struct {
	Added    []string `json:"added"`
	Modified []string `json:"modified"`
	Deleted  []string `json:"deleted"`
}

// VersionMeta describes one committed immutable version.
type VersionMeta struct {
	ID           string         `json:"-"`
	ArtifactID   string         `json:"-"`
	Number       int            `json:"number"`
	Kind         string         `json:"kind"`
	Message      string         `json:"message"`
	Actor        string         `json:"actor"`
	TokenName    string         `json:"tokenName"`
	AgentLabel   string         `json:"agentLabel"`
	MCPSessionID string         `json:"-"`
	RestoredFrom *int           `json:"restoredFrom,omitempty"`
	FileCount    int            `json:"fileCount"`
	TotalBytes   int64          `json:"totalBytes"`
	CreatedAt    time.Time      `json:"createdAt"`
	Changes      VersionChanges `json:"changes"`
}

// CommitResult is returned by Commit and Rollback.
type CommitResult struct {
	Artifact       *types.Artifact
	Version        *VersionMeta
	Unchanged      bool
	MaterializeErr error `json:"-"`
}

// FileMeta describes one file in a version manifest.
type FileMeta struct {
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	ContentType string `json:"contentType"`
}

// ModifiedFile describes a file whose blob changed between two versions.
type ModifiedFile struct {
	Path string   `json:"path"`
	From FileMeta `json:"from"`
	To   FileMeta `json:"to"`
}

// Diff is the file-level delta between two versions of an artifact.
type Diff struct {
	From     int            `json:"from"`
	To       int            `json:"to"`
	Added    []FileMeta     `json:"added"`
	Deleted  []FileMeta     `json:"deleted"`
	Modified []ModifiedFile `json:"modified"`
}

// Limits configures per-version safety ceilings.
type Limits struct {
	MaxVersionFiles int
	MaxVersionBytes int64
}

// OnCommitFunc is invoked after a new version is committed (even if work-tree
// materialization failed and will be repaired on the next read or startup).
type OnCommitFunc func(result *CommitResult)

// Config configures a versioning Service.
type Config struct {
	Store    *store.Store
	Blobs    *blobstore.Store
	Limits   Limits
	OnCommit OnCommitFunc
}

type artifactLock struct {
	mu   sync.Mutex
	refs int
}

// Service coordinates all versioned artifact mutations and work-tree materialization.
type Service struct {
	store    *store.Store
	blobs    *blobstore.Store
	limits   Limits
	onCommit OnCommitFunc

	locksMu sync.Mutex
	locks   map[string]*artifactLock

	gcMu sync.RWMutex
}

// testHookBeforeCommitTx, when non-nil, is invoked in commitLocked right
// before the commit transaction starts, while the GC read-lock is held.
var testHookBeforeCommitTx func()

// New creates a Service backed by cfg.Store and cfg.Blobs.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("versioning: store is required")
	}
	blobs := cfg.Blobs
	if blobs == nil {
		var err error
		blobs, err = blobstore.New(cfg.Store.HomeDir())
		if err != nil {
			return nil, fmt.Errorf("versioning: open blobstore: %w", err)
		}
	}
	limits := cfg.Limits
	if limits.MaxVersionFiles <= 0 {
		limits.MaxVersionFiles = DefaultMaxVersionFiles
	}
	if limits.MaxVersionBytes <= 0 {
		limits.MaxVersionBytes = DefaultMaxVersionBytes
	}
	return &Service{
		store:    cfg.Store,
		blobs:    blobs,
		limits:   limits,
		onCommit: cfg.OnCommit,
		locks:    make(map[string]*artifactLock),
	}, nil
}

// SetOnCommit installs a callback invoked after each new committed version.
func (s *Service) SetOnCommit(fn OnCommitFunc) {
	s.onCommit = fn
}

// Blobs returns the underlying content-addressed blob store.
func (s *Service) Blobs() *blobstore.Store { return s.blobs }

// DeleteUnreferencedBlob removes the blobs row and file for sha when no version references it.
// It excludes in-flight commits, so a commit that dedups onto sha either lands first (blob kept) or sees it missing.
func (s *Service) DeleteUnreferencedBlob(ctx context.Context, sha string) (freed int64, deleted bool, err error) {
	s.gcMu.Lock()
	defer s.gcMu.Unlock()

	rowDeleted, err := s.store.DeleteUnreferencedBlob(ctx, sha)
	if err != nil {
		return 0, false, err
	}
	if !rowDeleted {
		return 0, false, nil
	}
	freed, err = s.blobs.Delete(sha)
	if err != nil {
		return 0, false, err
	}
	return freed, true, nil
}

// DeleteUntrackedBlobFile removes the on-disk blob for sha when neither a blobs row nor a version_files row tracks it.
func (s *Service) DeleteUntrackedBlobFile(ctx context.Context, sha string) (freed int64, deleted bool, err error) {
	s.gcMu.Lock()
	defer s.gcMu.Unlock()

	tracked, err := s.store.HasBlobRow(ctx, sha)
	if err != nil {
		return 0, false, err
	}
	if tracked {
		return 0, false, nil
	}
	if !s.blobs.Has(sha) {
		return 0, false, nil
	}
	freed, err = s.blobs.Delete(sha)
	if err != nil {
		return 0, false, err
	}
	return freed, true, nil
}

func (s *Service) lockArtifact(id string) func() {
	s.locksMu.Lock()
	entry := s.locks[id]
	if entry == nil {
		entry = &artifactLock{}
		s.locks[id] = entry
	}
	entry.refs++
	s.locksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		s.locksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(s.locks, id)
		}
		s.locksMu.Unlock()
	}
}

type manifestEntry struct {
	Path       string
	BlobSHA256 string
	Size       int64
}

var allowedKinds = map[string]bool{
	"create":      true,
	"publish":     true,
	"edit":        true,
	"rollback":    true,
	"file":        true,
	"dc_patch":    true,
	"data":        true,
	"csv_import":  true,
	"ds_generate": true,
	"ds_install":  true,
	"taste":       true,
	"migrate":     true,
}

var allowedActors = map[string]bool{
	"agent":  true,
	"user":   true,
	"system": true,
}

// Commit applies Changes atomically, creating a new immutable version unless
// the resulting manifest and metadata are identical to HEAD.
func (s *Service) Commit(ctx context.Context, req CommitRequest) (*CommitResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := s.commitLocked(ctx, req)
	if err != nil {
		return nil, err
	}
	if !res.Unchanged && s.onCommit != nil {
		s.onCommit(res)
	}
	return res, nil
}

func (s *Service) commitLocked(ctx context.Context, req CommitRequest) (*CommitResult, error) {
	isCreate := req.Create != nil
	if isCreate {
		if req.Kind == "" {
			req.Kind = "create"
		}
		if req.ArtifactID == "" {
			req.ArtifactID = uuid.NewString()
		}
		if strings.TrimSpace(string(req.Create.Type)) == "" {
			return nil, &InvalidRequestError{Reason: "artifact type is required"}
		}
		if strings.TrimSpace(req.Create.Title) == "" {
			return nil, &InvalidRequestError{Reason: "artifact title is required"}
		}
	} else if strings.TrimSpace(req.ArtifactID) == "" {
		return nil, &InvalidRequestError{Reason: "artifact id is required"}
	}

	if !allowedKinds[req.Kind] {
		return nil, &InvalidRequestError{Reason: fmt.Sprintf("unsupported version kind %q", req.Kind)}
	}
	if !allowedActors[req.Principal.Actor] {
		return nil, &InvalidRequestError{Reason: fmt.Sprintf("unsupported actor %q", req.Principal.Actor)}
	}
	if strings.TrimSpace(req.Principal.TokenName) == "" {
		return nil, &InvalidRequestError{Reason: "principal tokenName is required"}
	}

	var projectID string
	if isCreate {
		projectRef := strings.TrimSpace(req.Create.ProjectID)
		if projectRef == "" {
			projectRef = store.DefaultProjectSlug
		}
		proj, err := s.store.GetProject(ctx, projectRef)
		if err != nil {
			return nil, err
		}
		projectID = proj.ID
	}

	unlock := s.lockArtifact(req.ArtifactID)
	defer unlock()

	var currentArtifact *types.Artifact
	headManifest := make(map[string]manifestEntry)
	if !isCreate {
		var err error
		currentArtifact, err = s.store.GetContext(ctx, req.ArtifactID)
		if err != nil {
			return nil, err
		}
		if req.BaseVersion != nil && *req.BaseVersion != currentArtifact.CurrentVersion {
			return nil, &ConflictError{Current: currentArtifact.CurrentVersion, Base: *req.BaseVersion}
		}
		rows, err := s.store.LoadVersionManifest(ctx, req.ArtifactID, currentArtifact.CurrentVersion)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			headManifest[row.Path] = manifestEntry{
				Path:       row.Path,
				BlobSHA256: row.BlobSHA256,
				Size:       row.Size,
			}
		}
	}

	nextManifest := make(map[string]manifestEntry, len(headManifest)+len(req.Changes))
	if !isCreate && !req.ReplaceAll {
		for k, v := range headManifest {
			nextManifest[k] = v
		}
	}

	// Hold the GC read-lock from the blob PutBytes/Stat pre-pass through the
	// commit transaction, so GC cannot delete a blob this commit dedups onto
	// or re-tracks. Released right after WithTx returns, before materialization.
	s.gcMu.RLock()
	holdingGC := true
	releaseGC := func() {
		if holdingGC {
			holdingGC = false
			s.gcMu.RUnlock()
		}
	}
	defer releaseGC()

	blobsToEnsure := make(map[string]int64)
	for _, ch := range req.Changes {
		if err := ValidatePath(ch.Path); err != nil {
			return nil, err
		}
		if ch.Delete {
			if req.StrictDeletes {
				if _, exists := headManifest[ch.Path]; !exists {
					return nil, &PathNotFoundError{Path: ch.Path}
				}
			}
			delete(nextManifest, ch.Path)
			continue
		}
		if ch.BlobSHA256 != "" && ch.Content != nil {
			return nil, &InvalidRequestError{Reason: fmt.Sprintf("change %q sets both content and blobSha256", ch.Path)}
		}
		if ch.BlobSHA256 != "" {
			size, err := s.blobs.Stat(ch.BlobSHA256)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) || errors.Is(err, blobstore.ErrInvalidHash) {
					return nil, &BlobMissingError{SHA256: ch.BlobSHA256}
				}
				return nil, fmt.Errorf("versioning: stat blob %s: %w", ch.BlobSHA256, err)
			}
			nextManifest[ch.Path] = manifestEntry{Path: ch.Path, BlobSHA256: ch.BlobSHA256, Size: size}
			blobsToEnsure[ch.BlobSHA256] = size
			continue
		}
		sha, size, err := s.blobs.PutBytes(ch.Content)
		if err != nil {
			if errors.Is(err, blobstore.ErrTooLarge) {
				return nil, &TooLargeError{Reason: err.Error()}
			}
			return nil, fmt.Errorf("versioning: store blob for %q: %w", ch.Path, err)
		}
		nextManifest[ch.Path] = manifestEntry{Path: ch.Path, BlobSHA256: sha, Size: size}
		blobsToEnsure[sha] = size
	}

	totalBytes, err := validateManifest(nextManifest, s.limits)
	if err != nil {
		return nil, err
	}

	changes := diffManifestMaps(headManifest, nextManifest)

	// Resolve resulting DS metadata.
	var finalDSID string
	var finalDSVer int
	if currentArtifact != nil {
		finalDSID = currentArtifact.DesignSystemID
		finalDSVer = currentArtifact.DesignSystemVersion
	}
	metadataChanged := false
	if req.Metadata != nil {
		if req.Metadata.DesignSystemID != nil && *req.Metadata.DesignSystemID != finalDSID {
			finalDSID = *req.Metadata.DesignSystemID
			metadataChanged = true
		}
		if req.Metadata.DesignSystemVersion != nil && *req.Metadata.DesignSystemVersion != finalDSVer {
			finalDSVer = *req.Metadata.DesignSystemVersion
			metadataChanged = true
		}
	}

	if !isCreate && len(changes.Added) == 0 && len(changes.Modified) == 0 && len(changes.Deleted) == 0 && !metadataChanged {
		vr, err := s.store.LoadVersionMeta(ctx, req.ArtifactID, currentArtifact.CurrentVersion)
		if err != nil {
			return nil, err
		}
		return &CommitResult{
			Artifact:  currentArtifact,
			Version:   versionMetaFromRow(vr, emptyChanges()),
			Unchanged: true,
		}, nil
	}

	// Ensure every referenced blob in the resulting manifest is present in blobs table.
	for _, entry := range nextManifest {
		blobsToEnsure[entry.BlobSHA256] = entry.Size
	}

	sortedPaths := make([]string, 0, len(nextManifest))
	for p := range nextManifest {
		sortedPaths = append(sortedPaths, p)
	}
	sort.Strings(sortedPaths)

	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	versionID := uuid.NewString()
	nextNum := 1
	prevCurrent := 0
	prevMaterialized := 0
	if !isCreate {
		prevCurrent = currentArtifact.CurrentVersion
		prevMaterialized = currentArtifact.MaterializedVersion
		nextNum = prevCurrent + 1
		projectID = currentArtifact.ProjectID
	}

	var dsIDVal any
	if finalDSID != "" {
		dsIDVal = finalDSID
	}
	var dsVerVal any
	if finalDSVer > 0 {
		dsVerVal = finalDSVer
	}
	var restoredFromVal any
	if req.RestoredFrom != nil {
		restoredFromVal = *req.RestoredFrom
	}

	if testHookBeforeCommitTx != nil {
		testHookBeforeCommitTx()
	}

	var updatedArtifact *types.Artifact
	txErr := s.store.WithTx(ctx, func(tx *sql.Tx) error {
		for sha, size := range blobsToEnsure {
			if err := s.store.EnsureBlobTx(ctx, tx, sha, size, now); err != nil {
				return err
			}
		}
		if isCreate {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO artifacts
				 (id, project_id, type, title, current_version, materialized_version, design_system_id, design_system_version, created_by, created_at, updated_at, deleted_at)
				 VALUES (?, ?, ?, ?, 1, 0, ?, ?, ?, ?, ?, NULL)`,
				req.ArtifactID, projectID, string(req.Create.Type), strings.TrimSpace(req.Create.Title),
				dsIDVal, dsVerVal, req.Principal.TokenName, nowStr, nowStr,
			); err != nil {
				return fmt.Errorf("versioning: insert artifact: %w", err)
			}
		} else {
			res, err := tx.ExecContext(ctx,
				`UPDATE artifacts SET current_version = ?, updated_at = ?, design_system_id = ?, design_system_version = ?
				 WHERE id = ? AND deleted_at IS NULL`,
				nextNum, nowStr, dsIDVal, dsVerVal, req.ArtifactID,
			)
			if err != nil {
				return fmt.Errorf("versioning: update artifact: %w", err)
			}
			affected, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if affected == 0 {
				return fmt.Errorf("versioning: artifact %q: %w", req.ArtifactID, os.ErrNotExist)
			}
		}

		if _, err := tx.ExecContext(ctx,
			`INSERT INTO versions
			 (id, artifact_id, number, kind, message, actor, token_name, agent_label, mcp_session_id, restored_from, file_count, total_bytes, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			versionID, req.ArtifactID, nextNum, req.Kind, req.Message,
			req.Principal.Actor, req.Principal.TokenName, req.Principal.AgentLabel, req.Principal.MCPSessionID,
			restoredFromVal, len(nextManifest), totalBytes, nowStr,
		); err != nil {
			return fmt.Errorf("versioning: insert version: %w", err)
		}

		for _, p := range sortedPaths {
			entry := nextManifest[p]
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO version_files (version_id, path, blob_sha256, size) VALUES (?, ?, ?, ?)`,
				versionID, entry.Path, entry.BlobSHA256, entry.Size,
			); err != nil {
				return fmt.Errorf("versioning: insert version_file %q: %w", p, err)
			}
		}

		if _, err := tx.ExecContext(ctx,
			`INSERT INTO activity (ts, actor, token_name, agent_label, project_id, artifact_id, action, version_number)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			nowStr, req.Principal.Actor, req.Principal.TokenName, req.Principal.AgentLabel,
			projectID, req.ArtifactID, req.Kind, nextNum,
		); err != nil {
			return fmt.Errorf("versioning: insert activity: %w", err)
		}

		var err error
		updatedArtifact, err = s.store.GetTx(ctx, tx, req.ArtifactID)
		return err
	})
	releaseGC()
	if txErr != nil {
		return nil, txErr
	}

	// Materialize the committed version to <home>/artifacts/<id>/.
	workDir := s.store.ArtifactWorkDir(req.ArtifactID)
	var rawMatErr error
	if !isCreate && prevMaterialized == prevCurrent && prevCurrent > 0 && isDirectory(workDir) {
		rawMatErr = s.materializeIncremental(workDir, changes, nextManifest)
	} else {
		rawMatErr = s.materializeFullRebuild(workDir, nextManifest)
	}
	var matErr error
	if rawMatErr != nil {
		// Committed version is NOT rolled back; materialized_version remains stale
		// so EnsureMaterialized / startup RepairAll will rebuild on next access.
		matErr = fmt.Errorf("versioning: materialize v%d for %s: %w", nextNum, req.ArtifactID, rawMatErr)
		log.Printf("versioning: materialize failed for artifact %s v%d: %v", req.ArtifactID, nextNum, rawMatErr)
	} else if err := s.store.UpdateMaterializedVersion(ctx, req.ArtifactID, nextNum); err != nil {
		matErr = fmt.Errorf("versioning: update materialized_version v%d for %s: %w", nextNum, req.ArtifactID, err)
		log.Printf("versioning: update materialized_version failed for artifact %s v%d: %v", req.ArtifactID, nextNum, err)
	} else {
		updatedArtifact.MaterializedVersion = nextNum
	}

	var restoredCopy *int
	if req.RestoredFrom != nil {
		n := *req.RestoredFrom
		restoredCopy = &n
	}
	meta := &VersionMeta{
		ID:           versionID,
		ArtifactID:   req.ArtifactID,
		Number:       nextNum,
		Kind:         req.Kind,
		Message:      req.Message,
		Actor:        req.Principal.Actor,
		TokenName:    req.Principal.TokenName,
		AgentLabel:   req.Principal.AgentLabel,
		MCPSessionID: req.Principal.MCPSessionID,
		RestoredFrom: restoredCopy,
		FileCount:    len(nextManifest),
		TotalBytes:   totalBytes,
		CreatedAt:    now,
		Changes:      changes,
	}
	return &CommitResult{
		Artifact:       updatedArtifact,
		Version:        meta,
		Unchanged:      false,
		MaterializeErr: matErr,
	}, nil
}

// Rollback creates a new version whose manifest equals target version `to` and
// sets restored_from = to.
func (s *Service) Rollback(ctx context.Context, artifactID string, to int, base *int, p Principal, msg string) (*CommitResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if to < 1 {
		return nil, &InvalidRequestError{Reason: "rollback target version must be >= 1"}
	}
	targetRows, err := s.store.LoadVersionManifest(ctx, artifactID, to)
	if err != nil {
		return nil, err
	}
	changes := make([]Change, 0, len(targetRows))
	for _, row := range targetRows {
		changes = append(changes, Change{Path: row.Path, BlobSHA256: row.BlobSHA256})
	}
	if msg == "" {
		msg = fmt.Sprintf("Rolled back to version %d", to)
	}
	restoredFrom := to
	return s.Commit(ctx, CommitRequest{
		ArtifactID:   artifactID,
		BaseVersion:  base,
		Kind:         "rollback",
		Message:      msg,
		Principal:    p,
		Changes:      changes,
		ReplaceAll:   true,
		RestoredFrom: &restoredFrom,
	})
}

// Diff returns the file-level delta between versions from and to.
func (s *Service) Diff(ctx context.Context, artifactID string, from, to int) (*Diff, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fromFiles, err := s.Manifest(ctx, artifactID, from)
	if err != nil {
		return nil, err
	}
	toFiles, err := s.Manifest(ctx, artifactID, to)
	if err != nil {
		return nil, err
	}
	fromMap := make(map[string]FileMeta, len(fromFiles))
	for _, f := range fromFiles {
		fromMap[f.Path] = f
	}
	toMap := make(map[string]FileMeta, len(toFiles))
	for _, f := range toFiles {
		toMap[f.Path] = f
	}
	result := &Diff{
		From:     from,
		To:       to,
		Added:    make([]FileMeta, 0),
		Deleted:  make([]FileMeta, 0),
		Modified: make([]ModifiedFile, 0),
	}
	for _, f := range toFiles {
		prev, exists := fromMap[f.Path]
		if !exists {
			result.Added = append(result.Added, f)
		} else if prev.SHA256 != f.SHA256 {
			result.Modified = append(result.Modified, ModifiedFile{Path: f.Path, From: prev, To: f})
		}
	}
	for _, f := range fromFiles {
		if _, exists := toMap[f.Path]; !exists {
			result.Deleted = append(result.Deleted, f)
		}
	}
	return result, nil
}

// Manifest returns the sorted file listing for (artifactID, version). Passing
// version <= 0 selects the artifact's HEAD version.
func (s *Service) Manifest(ctx context.Context, artifactID string, version int) ([]FileMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := s.store.LoadVersionManifest(ctx, artifactID, version)
	if err != nil {
		return nil, err
	}
	out := make([]FileMeta, 0, len(rows))
	for _, row := range rows {
		out = append(out, FileMeta{
			Path:        row.Path,
			Size:        row.Size,
			SHA256:      row.BlobSHA256,
			ContentType: detectContentType(row.Path),
		})
	}
	return out, nil
}

// ReadFile reads one file's bytes from the blob store using the manifest for
// (artifactID, version). Passing version <= 0 selects HEAD.
func (s *Service) ReadFile(ctx context.Context, artifactID string, version int, relPath string) ([]byte, FileMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ValidatePath(relPath); err != nil {
		return nil, FileMeta{}, err
	}
	rows, err := s.store.LoadVersionManifest(ctx, artifactID, version)
	if err != nil {
		return nil, FileMeta{}, err
	}
	for _, row := range rows {
		if row.Path == relPath {
			data, err := s.blobs.ReadBytes(row.BlobSHA256)
			if err != nil {
				return nil, FileMeta{}, fmt.Errorf("versioning: read blob %s for %q: %w", row.BlobSHA256, relPath, err)
			}
			return data, FileMeta{
				Path:        row.Path,
				Size:        row.Size,
				SHA256:      row.BlobSHA256,
				ContentType: detectContentType(row.Path),
			}, nil
		}
	}
	return nil, FileMeta{}, fmt.Errorf("versioning: file %q not found in artifact %q: %w", relPath, artifactID, os.ErrNotExist)
}

// GetVersionMeta returns metadata for (artifactID, version) including its
// file-level change summary relative to version-1. Passing version <= 0 selects HEAD.
func (s *Service) GetVersionMeta(ctx context.Context, artifactID string, version int) (*VersionMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	row, err := s.store.LoadVersionMeta(ctx, artifactID, version)
	if err != nil {
		return nil, err
	}
	currMap, err := s.loadManifestMap(ctx, artifactID, row.Number)
	if err != nil {
		return nil, err
	}
	prevMap := make(map[string]manifestEntry)
	if row.Number > 1 {
		prevMap, err = s.loadManifestMap(ctx, artifactID, row.Number-1)
		if err != nil {
			return nil, err
		}
	}
	return versionMetaFromRow(row, diffManifestMaps(prevMap, currMap)), nil
}

// ListVersions returns versions for artifactID newest-first with per-version
// changes relative to number-1, plus nextBefore (the smallest version number on
// the page when older versions exist, or nil on the final page).
func (s *Service) ListVersions(ctx context.Context, artifactID string, limit, before int) ([]*VersionMeta, *int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.store.ListVersions(ctx, artifactID, limit+1, before)
	if err != nil {
		return nil, nil, err
	}
	var nextBefore *int
	if len(rows) > limit {
		rows = rows[:limit]
		minNum := rows[len(rows)-1].Number
		nextBefore = &minNum
	}
	if len(rows) == 0 {
		return make([]*VersionMeta, 0), nil, nil
	}

	// Preload manifests for each version on the page and the preceding version of the oldest one.
	manifests := make(map[int]map[string]manifestEntry, len(rows)+1)
	for _, row := range rows {
		m, err := s.loadManifestMap(ctx, artifactID, row.Number)
		if err != nil {
			return nil, nil, err
		}
		manifests[row.Number] = m
	}
	oldestNum := rows[len(rows)-1].Number
	if oldestNum > 1 {
		if _, loaded := manifests[oldestNum-1]; !loaded {
			m, err := s.loadManifestMap(ctx, artifactID, oldestNum-1)
			if err != nil {
				return nil, nil, err
			}
			manifests[oldestNum-1] = m
		}
	}

	out := make([]*VersionMeta, 0, len(rows))
	for _, row := range rows {
		curr := manifests[row.Number]
		var prev map[string]manifestEntry
		if row.Number > 1 {
			prev = manifests[row.Number-1]
			if prev == nil {
				var err error
				prev, err = s.loadManifestMap(ctx, artifactID, row.Number-1)
				if err != nil {
					return nil, nil, err
				}
				manifests[row.Number-1] = prev
			}
		} else {
			prev = make(map[string]manifestEntry)
		}
		out = append(out, versionMetaFromRow(row, diffManifestMaps(prev, curr)))
	}
	return out, nextBefore, nil
}

func (s *Service) loadManifestMap(ctx context.Context, artifactID string, version int) (map[string]manifestEntry, error) {
	rows, err := s.store.LoadVersionManifest(ctx, artifactID, version)
	if err != nil {
		return nil, err
	}
	m := make(map[string]manifestEntry, len(rows))
	for _, row := range rows {
		m[row.Path] = manifestEntry{
			Path:       row.Path,
			BlobSHA256: row.BlobSHA256,
			Size:       row.Size,
		}
	}
	return m, nil
}

// SoftDeleteArtifact marks a live artifact as soft-deleted under its per-ID lock.
// Versions, blobs, and work-tree files are retained for restore or later GC.
func (s *Service) SoftDeleteArtifact(ctx context.Context, artifactID string) (*types.Artifact, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	unlock := s.lockArtifact(artifactID)
	defer unlock()
	return s.store.SoftDeleteArtifact(ctx, artifactID)
}

// RestoreArtifact restores a soft-deleted artifact under its per-ID lock and
// guarantees its HEAD work tree is materialized.
func (s *Service) RestoreArtifact(ctx context.Context, artifactID string) (*types.Artifact, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	unlock := s.lockArtifact(artifactID)
	artifact, err := s.store.RestoreArtifact(ctx, artifactID)
	unlock()
	if err != nil {
		return nil, err
	}
	if _, err := s.EnsureMaterialized(ctx, artifactID); err != nil {
		return nil, err
	}
	return artifact, nil
}

func validateManifest(manifest map[string]manifestEntry, limits Limits) (int64, error) {
	if len(manifest) > limits.MaxVersionFiles {
		return 0, &TooLargeError{Reason: fmt.Sprintf("version file count %d exceeds limit %d", len(manifest), limits.MaxVersionFiles)}
	}
	paths := make([]string, 0, len(manifest))
	var totalBytes int64
	for p, entry := range manifest {
		paths = append(paths, p)
		totalBytes += entry.Size
	}
	if totalBytes > limits.MaxVersionBytes {
		return 0, &TooLargeError{Reason: fmt.Sprintf("version total size %d exceeds limit %d bytes", totalBytes, limits.MaxVersionBytes)}
	}
	sort.Strings(paths)

	type dirOwner struct {
		rawPrefix string
		fullPath  string
	}
	foldedFiles := make(map[string]string, len(paths))
	foldedDirs := make(map[string]dirOwner)
	for _, p := range paths {
		fold := store.PathCollisionKey(p)
		if existing, exists := foldedFiles[fold]; exists && existing != p {
			return 0, &UnsafePathError{Path: p, Reason: fmt.Sprintf("path collision with %q", existing)}
		}
		foldedFiles[fold] = p
		// Record every ancestor directory prefix under the NFC + case-folded collision key.
		for idx := strings.IndexByte(p, '/'); idx >= 0; {
			rawPrefix := p[:idx]
			foldPrefix := store.PathCollisionKey(rawPrefix)
			if existing, ok := foldedDirs[foldPrefix]; ok {
				if existing.rawPrefix != rawPrefix {
					return 0, &UnsafePathError{Path: p, Reason: fmt.Sprintf("directory collision with %q", existing.fullPath)}
				}
			} else {
				foldedDirs[foldPrefix] = dirOwner{rawPrefix: rawPrefix, fullPath: p}
			}
			next := strings.IndexByte(p[idx+1:], '/')
			if next < 0 {
				break
			}
			idx += 1 + next
		}
	}
	for _, p := range paths {
		fold := store.PathCollisionKey(p)
		if conflict, isDir := foldedDirs[fold]; isDir {
			return 0, &UnsafePathError{Path: p, Reason: fmt.Sprintf("file path conflicts with directory in %q", conflict.fullPath)}
		}
	}
	return totalBytes, nil
}

func diffManifestMaps(prev, next map[string]manifestEntry) VersionChanges {
	changes := emptyChanges()
	for p, entry := range next {
		old, existed := prev[p]
		if !existed {
			changes.Added = append(changes.Added, p)
		} else if old.BlobSHA256 != entry.BlobSHA256 {
			changes.Modified = append(changes.Modified, p)
		}
	}
	for p := range prev {
		if _, exists := next[p]; !exists {
			changes.Deleted = append(changes.Deleted, p)
		}
	}
	sort.Strings(changes.Added)
	sort.Strings(changes.Modified)
	sort.Strings(changes.Deleted)
	return changes
}

func emptyChanges() VersionChanges {
	return VersionChanges{
		Added:    make([]string, 0),
		Modified: make([]string, 0),
		Deleted:  make([]string, 0),
	}
}

func versionMetaFromRow(row *store.VersionRow, changes VersionChanges) *VersionMeta {
	return &VersionMeta{
		ID:           row.ID,
		ArtifactID:   row.ArtifactID,
		Number:       row.Number,
		Kind:         row.Kind,
		Message:      row.Message,
		Actor:        row.Actor,
		TokenName:    row.TokenName,
		AgentLabel:   row.AgentLabel,
		MCPSessionID: row.MCPSessionID,
		RestoredFrom: row.RestoredFrom,
		FileCount:    row.FileCount,
		TotalBytes:   row.TotalBytes,
		CreatedAt:    row.CreatedAt,
		Changes:      changes,
	}
}

func detectContentType(relPath string) string {
	lower := strings.ToLower(relPath)
	switch {
	case strings.HasSuffix(lower, ".html"), strings.HasSuffix(lower, ".htm"):
		return "text/html; charset=utf-8"
	case strings.HasSuffix(lower, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(lower, ".js"), strings.HasSuffix(lower, ".mjs"):
		return "text/javascript; charset=utf-8"
	case strings.HasSuffix(lower, ".json"):
		return "application/json"
	case strings.HasSuffix(lower, ".md"):
		return "text/markdown; charset=utf-8"
	case strings.HasSuffix(lower, ".txt"):
		return "text/plain; charset=utf-8"
	case strings.HasSuffix(lower, ".csv"):
		return "text/csv; charset=utf-8"
	case strings.HasSuffix(lower, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(lower, ".png"):
		return "image/png"
	case strings.HasSuffix(lower, ".jpg"), strings.HasSuffix(lower, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(lower, ".gif"):
		return "image/gif"
	case strings.HasSuffix(lower, ".webp"):
		return "image/webp"
	case strings.HasSuffix(lower, ".pdf"):
		return "application/pdf"
	case strings.HasSuffix(lower, ".xml"):
		return "application/xml"
	}
	if ct := mime.TypeByExtension(path.Ext(lower)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}
