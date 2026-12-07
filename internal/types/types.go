package types

import "time"

// ArtifactTypeID identifies one of the 9 built-in types or a custom type.
type ArtifactTypeID string

const (
	TypeDesign       ArtifactTypeID = "design"
	TypeDesignSystem ArtifactTypeID = "design-system"
	TypeSlides       ArtifactTypeID = "slides"
	TypeWhiteboard   ArtifactTypeID = "whiteboard"
	TypeDocs         ArtifactTypeID = "docs"
	TypeSheets       ArtifactTypeID = "sheets"
	TypeData         ArtifactTypeID = "data"
	TypeMotion       ArtifactTypeID = "motion"
	TypePage         ArtifactTypeID = "page"
)

// StorageKind describes how an artifact's payload is persisted on disk.
type StorageKind string

const (
	StorageFiles StorageKind = "files" // project/ or index.html directly editable by agents
	StorageJSON  StorageKind = "json"  // structured JSON documents under db/, doc/, or sheet/
)

// TypeSpec describes a registered artifact type (built-in or custom).
type TypeSpec struct {
	ID            ArtifactTypeID `json:"id"`
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	Storage       StorageKind    `json:"storage"`
	MarkerFile    string         `json:"markerFile"`
	Exports       []string       `json:"exports"`
	SupportsDS    bool           `json:"supportsDesignSystem"`
	Custom        bool           `json:"custom,omitempty"`
	CustomDir     string         `json:"customDir,omitempty"`
	Capabilities  []string       `json:"capabilities,omitempty"`
	DefaultWidth  int            `json:"defaultWidth,omitempty"`
	DefaultHeight int            `json:"defaultHeight,omitempty"`
}

// Project groups related artifacts and optionally declares a default design system.
type Project struct {
	ID             string    `json:"id"`
	Slug           string    `json:"slug"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	DesignSystemID *string   `json:"designSystemId"`
	ArtifactCount  int       `json:"artifactCount"`
	CreatedBy      string    `json:"createdBy"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// Artifact is the indexed record stored in SQLite and returned via API/MCP.
type Artifact struct {
	ID                  string         `json:"id"`
	ProjectID           string         `json:"projectId"`
	Type                ArtifactTypeID `json:"type"`
	Title               string         `json:"title"`
	RootDir             string         `json:"-"`
	CurrentVersion      int            `json:"currentVersion"`
	MaterializedVersion int            `json:"-"`
	DesignSystemID      string         `json:"designSystemId,omitempty"`
	DesignSystemVersion int            `json:"designSystemVersion,omitempty"`
	CreatedBy           string         `json:"createdBy,omitempty"`
	SessionID           string         `json:"sessionId,omitempty"`
	AgentName           string         `json:"agentName,omitempty"`
	CreatedAt           time.Time      `json:"createdAt"`
	UpdatedAt           time.Time      `json:"updatedAt"`
	DeletedAt           *time.Time     `json:"deletedAt,omitempty"`
}

// ActivityEntry records one audited project or artifact mutation.
type ActivityEntry struct {
	ID            int64     `json:"id"`
	TS            time.Time `json:"ts"`
	Actor         string    `json:"actor"`
	TokenName     string    `json:"tokenName"`
	AgentLabel    string    `json:"agentLabel"`
	ProjectID     *string   `json:"projectId"`
	ArtifactID    *string   `json:"artifactId"`
	ArtifactTitle string    `json:"artifactTitle,omitempty"`
	Action        string    `json:"action"`
	VersionNumber *int      `json:"versionNumber"`
}

// Diagnostic represents a structured check/conformance finding.
type Diagnostic struct {
	Code     string `json:"code"`
	Severity string `json:"severity"` // "error" | "warning" | "info"
	File     string `json:"file"`
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
	Message  string `json:"message"`
	Fix      string `json:"fix,omitempty"`
}

// Comment represents a spatial, element-anchored, or timeline-anchored comment.
type Comment struct {
	ID            string         `json:"id"`
	ArtifactID    string         `json:"artifactId"`
	VersionNumber int            `json:"versionNumber"`
	ParentID      string         `json:"parentId,omitempty"`
	Actor         string         `json:"actor,omitempty"`
	TokenName     string         `json:"tokenName,omitempty"`
	Author        string         `json:"author"` // display name
	Body          string         `json:"body"`
	Status        string         `json:"status"` // "open" | "resolved"
	Anchor        *CommentAnchor `json:"anchor,omitempty"`
	CreatedAt     time.Time      `json:"createdAt"`
	UpdatedAt     time.Time      `json:"updatedAt"`
}

// CommentAnchor pins a comment to a canvas box, artboard DOM selector, or motion timestamp.
type CommentAnchor struct {
	Artboard string  `json:"artboard,omitempty"`
	Selector string  `json:"selector,omitempty"`
	Summary  string  `json:"summary,omitempty"`
	X        float64 `json:"x,omitempty"`
	Y        float64 `json:"y,omitempty"`
	Width    float64 `json:"width,omitempty"`
	Height   float64 `json:"height,omitempty"`
	TimeSec  float64 `json:"timeSec,omitempty"`
	TabID    string  `json:"tabId,omitempty"`
	CellRef  string  `json:"cellRef,omitempty"`
}

// EventActor identifies who triggered a WebSocket event (§8).
type EventActor struct {
	Actor      string `json:"actor"`
	TokenName  string `json:"tokenName"`
	AgentLabel string `json:"agentLabel"`
}

// Event is broadcast over WebSocket to all connected workbench clients.
type Event struct {
	Type       string      `json:"type"`
	ProjectID  string      `json:"projectId,omitempty"`
	ArtifactID string      `json:"artifactId,omitempty"`
	Actor      *EventActor `json:"actor,omitempty"`
	Payload    any         `json:"payload,omitempty"`
	Timestamp  int64       `json:"timestamp"`
}
