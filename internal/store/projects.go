package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/artifact-studio/studio/internal/types"
	"github.com/google/uuid"
)

const maxProjectSlugLen = 63

var projectSlugRegexp = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
var nonSlugRunRegexp = regexp.MustCompile(`[^a-z0-9]+`)

var (
	// ErrInvalidProjectSlug indicates a project slug failed §5.2/§7.2 rules.
	ErrInvalidProjectSlug = errors.New("store: invalid project slug")
	// ErrProjectConflict indicates an explicit project slug is already taken.
	ErrProjectConflict = errors.New("store: project slug already exists")
)

// ValidateProjectSlug validates slug against ^[a-z0-9][a-z0-9-]{0,62}$.
func ValidateProjectSlug(slug string) error {
	if !projectSlugRegexp.MatchString(slug) {
		return fmt.Errorf("%w: %q must match ^[a-z0-9][a-z0-9-]{0,62}$", ErrInvalidProjectSlug, slug)
	}
	return nil
}

// DeriveProjectSlug derives a valid base slug from a human project name per §7.2:
// lowercase, replace non-[a-z0-9] runs with '-', trim leading/trailing '-'.
func DeriveProjectSlug(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = nonSlugRunRegexp.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > maxProjectSlugLen {
		s = strings.TrimRight(s[:maxProjectSlugLen], "-")
	}
	if s == "" {
		return "project"
	}
	return s
}

func slugWithSuffix(base string, n int) string {
	suffix := fmt.Sprintf("-%d", n)
	maxBase := maxProjectSlugLen - len(suffix)
	prefix := base
	if len(prefix) > maxBase {
		prefix = strings.TrimRight(prefix[:maxBase], "-")
	}
	if prefix == "" {
		prefix = "project"
	}
	return prefix + suffix
}

// CreateProjectInput specifies fields for creating a new project.
type CreateProjectInput struct {
	Name           string
	Slug           string // empty => derive from Name with -2, -3... collision suffixes
	Description    string
	DesignSystemID string
	CreatedBy      string
}

// CreateProject inserts a new project row and returns the persisted Project.
func (s *Store) CreateProject(ctx context.Context, input CreateProjectInput) (*types.Project, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, errors.New("store: project name is required")
	}
	createdBy := strings.TrimSpace(input.CreatedBy)
	if createdBy == "" {
		return nil, errors.New("store: project createdBy is required")
	}
	explicitSlug := input.Slug != ""
	if explicitSlug {
		if err := ValidateProjectSlug(input.Slug); err != nil {
			return nil, err
		}
	}

	now := time.Now().UTC()
	nowStr := formatTime(now)
	id := uuid.NewString()
	var created *types.Project

	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		slug := input.Slug
		if !explicitSlug {
			base := DeriveProjectSlug(name)
			candidate := base
			for suffix := 2; ; suffix++ {
				var exists int
				err := tx.QueryRowContext(ctx, `SELECT 1 FROM projects WHERE slug = ?`, candidate).Scan(&exists)
				if errors.Is(err, sql.ErrNoRows) {
					slug = candidate
					break
				}
				if err != nil {
					return fmt.Errorf("store: check project slug: %w", err)
				}
				candidate = slugWithSuffix(base, suffix)
			}
		} else {
			var exists int
			err := tx.QueryRowContext(ctx, `SELECT 1 FROM projects WHERE slug = ?`, slug).Scan(&exists)
			if err == nil {
				return fmt.Errorf("%w: %q", ErrProjectConflict, slug)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("store: check project slug: %w", err)
			}
		}

		if _, err := tx.ExecContext(ctx,
			`INSERT INTO projects (id, slug, name, description, design_system_id, created_by, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			id, slug, name, input.Description, nullableString(input.DesignSystemID), createdBy, nowStr, nowStr,
		); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: %q", ErrProjectConflict, slug)
			}
			return fmt.Errorf("store: insert project: %w", err)
		}

		var dsPtr *string
		if input.DesignSystemID != "" {
			v := input.DesignSystemID
			dsPtr = &v
		}
		created = &types.Project{
			ID:             id,
			Slug:           slug,
			Name:           name,
			Description:    input.Description,
			DesignSystemID: dsPtr,
			ArtifactCount:  0,
			CreatedBy:      createdBy,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// ListProjects returns all projects with their live artifact counts.
func (s *Store) ListProjects(ctx context.Context) ([]*types.Project, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT p.id, p.slug, p.name, p.description, p.design_system_id,
		        COALESCE(ac.cnt, 0) AS artifact_count,
		        p.created_by, p.created_at, p.updated_at
		 FROM projects p
		 LEFT JOIN (
		   SELECT project_id, COUNT(*) AS cnt FROM artifacts WHERE deleted_at IS NULL GROUP BY project_id
		 ) ac ON ac.project_id = p.id
		 ORDER BY CASE WHEN p.slug = 'default' THEN 0 ELSE 1 END, p.updated_at DESC, p.slug ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: list projects: %w", err)
	}
	defer rows.Close()
	projects := make([]*types.Project, 0)
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		projects = append(projects, p)
	}
	return projects, rows.Err()
}

// ProjectPatch describes partial updates to a project.
type ProjectPatch struct {
	Name              *string
	Description       *string
	DesignSystemIDSet bool
	DesignSystemID    *string // nil or "" clears design_system_id when DesignSystemIDSet is true
}

// UpdateProject updates name, description, and/or designSystemId on a project.
func (s *Store) UpdateProject(ctx context.Context, idOrSlug string, patch ProjectPatch) (*types.Project, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	proj, err := s.GetProject(ctx, idOrSlug)
	if err != nil {
		return nil, err
	}
	var setClauses []string
	var args []any
	if patch.Name != nil {
		trimmed := strings.TrimSpace(*patch.Name)
		if trimmed == "" {
			return nil, errors.New("store: project name cannot be empty")
		}
		setClauses = append(setClauses, "name = ?")
		args = append(args, trimmed)
	}
	if patch.Description != nil {
		setClauses = append(setClauses, "description = ?")
		args = append(args, *patch.Description)
	}
	if patch.DesignSystemIDSet {
		if patch.DesignSystemID == nil || strings.TrimSpace(*patch.DesignSystemID) == "" {
			setClauses = append(setClauses, "design_system_id = NULL")
		} else {
			setClauses = append(setClauses, "design_system_id = ?")
			args = append(args, strings.TrimSpace(*patch.DesignSystemID))
		}
	}
	if len(setClauses) == 0 {
		return proj, nil
	}
	setClauses = append(setClauses, "updated_at = ?")
	args = append(args, formatTime(time.Now().UTC()), proj.ID)
	if _, err := s.db.ExecContext(ctx, `UPDATE projects SET `+strings.Join(setClauses, ", ")+` WHERE id = ?`, args...); err != nil {
		return nil, fmt.Errorf("store: update project: %w", err)
	}
	return s.GetProject(ctx, proj.ID)
}

// SoftDeleteArtifact marks a live artifact as soft-deleted without deleting its
// versions, blobs, or materialized work tree.
func (s *Store) SoftDeleteArtifact(ctx context.Context, id string) (*types.Artifact, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	artifact, err := s.GetContext(ctx, id)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	nowStr := formatTime(now)
	res, err := s.db.ExecContext(ctx,
		`UPDATE artifacts SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		nowStr, nowStr, id)
	if err != nil {
		return nil, fmt.Errorf("store: soft delete artifact: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, fmt.Errorf("store: artifact %q: %w", id, os.ErrNotExist)
	}
	artifact.DeletedAt = &now
	artifact.UpdatedAt = now
	return artifact, nil
}

// RestoreArtifact clears deleted_at on a soft-deleted artifact and returns it.
func (s *Store) RestoreArtifact(ctx context.Context, id string) (*types.Artifact, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := s.GetIncludingDeleted(ctx, id); err != nil {
		return nil, err
	}
	nowStr := formatTime(time.Now().UTC())
	if _, err := s.db.ExecContext(ctx,
		`UPDATE artifacts SET deleted_at = NULL, updated_at = ? WHERE id = ?`,
		nowStr, id); err != nil {
		return nil, fmt.Errorf("store: restore artifact: %w", err)
	}
	return s.GetContext(ctx, id)
}

// ActivityInput describes one row to insert into the activity table.
type ActivityInput struct {
	Actor         string
	TokenName     string
	AgentLabel    string
	ProjectID     string
	ArtifactID    string
	Action        string
	VersionNumber *int
}

// RecordActivity appends one row to the activity log.
func (s *Store) RecordActivity(ctx context.Context, input ActivityInput) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var verVal any
	if input.VersionNumber != nil {
		verVal = *input.VersionNumber
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO activity (ts, actor, token_name, agent_label, project_id, artifact_id, action, version_number)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		formatTime(time.Now().UTC()), input.Actor, input.TokenName, input.AgentLabel,
		nullableString(input.ProjectID), nullableString(input.ArtifactID), input.Action, verVal,
	); err != nil {
		return fmt.Errorf("store: record activity: %w", err)
	}
	return nil
}

// ActivityFilter narrows ListActivity results.
type ActivityFilter struct {
	ProjectID string
	Limit     int
}

// ListActivity returns activity rows newest-first, joining artifact titles
// (including soft-deleted artifacts) so clients do not need to join locally.
func (s *Store) ListActivity(ctx context.Context, filter ActivityFilter) ([]*types.ActivityEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	query := `SELECT act.id, act.ts, act.actor, act.token_name, act.agent_label,
	                 act.project_id, act.artifact_id, a.title, act.action, act.version_number
	          FROM activity act
	          LEFT JOIN artifacts a ON a.id = act.artifact_id`
	var args []any
	if filter.ProjectID != "" {
		query += ` WHERE act.project_id = ?`
		args = append(args, filter.ProjectID)
	}
	query += ` ORDER BY act.id DESC`
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	query += ` LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list activity: %w", err)
	}
	defer rows.Close()
	out := make([]*types.ActivityEntry, 0)
	for rows.Next() {
		var entry types.ActivityEntry
		var tsStr string
		var projID, artID, artTitle sql.NullString
		var verNum sql.NullInt64
		if err := rows.Scan(
			&entry.ID, &tsStr, &entry.Actor, &entry.TokenName, &entry.AgentLabel,
			&projID, &artID, &artTitle, &entry.Action, &verNum,
		); err != nil {
			return nil, err
		}
		ts, err := time.Parse(time.RFC3339Nano, tsStr)
		if err != nil {
			return nil, fmt.Errorf("store: invalid activity ts: %w", err)
		}
		entry.TS = ts
		if projID.Valid && projID.String != "" {
			v := projID.String
			entry.ProjectID = &v
		}
		if artID.Valid && artID.String != "" {
			v := artID.String
			entry.ArtifactID = &v
		}
		if artTitle.Valid && artTitle.String != "" {
			entry.ArtifactTitle = artTitle.String
		}
		if verNum.Valid {
			n := int(verNum.Int64)
			entry.VersionNumber = &n
		}
		out = append(out, &entry)
	}
	return out, rows.Err()
}
