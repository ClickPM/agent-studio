package registry

import "encoding/json"

// DesignTokens is the canonical on-disk tokens.json shape. Theme values are
// intentionally maps so newly introduced token groups remain forward compatible.
type DesignTokens struct {
	Name          string                     `json:"name,omitempty"`
	Version       int                        `json:"version,omitempty"`
	Themes        map[string]json.RawMessage `json:"themes"`
	ContrastPairs []ContrastPair             `json:"contrastPairs,omitempty"`
	Metadata      map[string]any             `json:"metadata,omitempty"`
}

// ContrastPair declares a foreground/background relationship to validate.
// Foreground and Background may be literal CSS colors or dotted paths relative
// to the selected theme's colors object (for example "colors.foreground").
type ContrastPair struct {
	Name         string `json:"name,omitempty"`
	Theme        string `json:"theme,omitempty"`
	Foreground   string `json:"foreground"`
	Background   string `json:"background"`
	Size         string `json:"size,omitempty"` // normal (default) or large
	ForegroundID string `json:"foregroundId,omitempty"`
	BackgroundID string `json:"backgroundId,omitempty"`
}
