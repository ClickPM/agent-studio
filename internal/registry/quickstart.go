package registry

import (
	"fmt"
	"sort"
	"strings"

	"github.com/agent-studio/studio/internal/types"
)

// Recommendation is a deterministic quickstart suggestion. RelatedDesignSystems
// contains reusable design-system artifacts, best match first.
type Recommendation struct {
	TypeID               types.ArtifactTypeID   `json:"typeId"`
	Type                 *types.TypeSpec        `json:"type"`
	Score                int                    `json:"score"`
	Reason               string                 `json:"reason"`
	RelatedDesignSystems []*types.Artifact      `json:"relatedDesignSystems"`
	DesignSystems        []*types.Artifact      `json:"-"`
	AlternativeTypeIDs   []types.ArtifactTypeID `json:"alternativeTypeIds,omitempty"`
}

// Quickstart recommends a built-in artifact type from natural-language intent.
func Quickstart(intent string, existing []*types.Artifact) Recommendation {
	return NewRegistry().Quickstart(intent, existing)
}

// Quickstart uses the receiver's catalogue, including loaded custom types.
func (r *Registry) Quickstart(intent string, existing []*types.Artifact) Recommendation {
	intent = strings.ToLower(strings.TrimSpace(intent))
	terms := strings.FieldsFunc(intent, func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-'
	})
	contains := func(term string) bool {
		for _, candidate := range terms {
			if candidate == term || strings.Contains(candidate, term) {
				return true
			}
		}
		return false
	}

	keywords := map[types.ArtifactTypeID][]string{
		types.TypeDesignSystem: {"design-system", "designsystem", "tokens", "token", "theme", "theming", "palette", "typography", "style guide", "styleguide"},
		types.TypeSlides:       {"slide", "slides", "deck", "presentation", "pitch", "keynote", "ppt"},
		types.TypeWhiteboard:   {"whiteboard", "board", "brainstorm", "mindmap", "sticky", "diagram", "flowchart"},
		types.TypeDocs:         {"doc", "docs", "document", "article", "readme", "guide", "notes", "wiki", "prd"},
		types.TypeSheets:       {"sheet", "sheets", "spreadsheet", "excel", "csv", "table", "budget", "formula", "calculator"},
		types.TypeData:         {"data", "dashboard", "analytics", "chart", "charts", "graph", "metrics", "report", "dataset", "kpi"},
		types.TypeMotion:       {"motion", "animation", "animate", "video", "film", "timeline", "gif", "transition"},
		types.TypePage:         {"page", "website", "webpage", "landing", "html", "site", "app", "prototype"},
		types.TypeDesign:       {"design", "canvas", "artboard", "mockup", "ui", "ux", "poster", "banner", "wireframe", "hero"},
	}

	type scored struct {
		spec   *types.TypeSpec
		score  int
		reason string
	}
	var candidates []scored
	for _, spec := range r.Types() {
		if spec.Custom {
			continue
		}
		score := 0
		matched := ""
		for _, keyword := range keywords[spec.ID] {
			if contains(keyword) || strings.Contains(intent, keyword) {
				score += 3 + len([]rune(keyword))/8
				matched = keyword
			}
		}
		// Generic short words should not overpower specific intent.
		if intent == "" && spec.ID == types.TypeDesign {
			score = 1
			matched = "a flexible visual starting point"
		}
		if score > 0 {
			candidates = append(candidates, scored{spec, score, matched})
		}
	}
	if len(candidates) == 0 {
		if spec, ok := r.Get(types.TypeDesign); ok {
			candidates = append(candidates, scored{spec, 1, "a flexible default"})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		// Deterministic ties prefer structured output for document/data intents
		// and otherwise use the registry order.
		return candidates[i].spec.ID < candidates[j].spec.ID
	})
	best := candidates[0]
	alternatives := make([]types.ArtifactTypeID, 0, 2)
	for _, candidate := range candidates[1:] {
		alternatives = append(alternatives, candidate.spec.ID)
		if len(alternatives) == 2 {
			break
		}
	}
	result := Recommendation{
		TypeID: best.spec.ID,
		Type:   best.spec, Score: best.score,
		Reason:               fmt.Sprintf("Matched %q to the %s artifact type.", best.reason, best.spec.Name),
		RelatedDesignSystems: relatedDesignSystems(intent, existing),
		AlternativeTypeIDs:   alternatives,
	}
	result.DesignSystems = result.RelatedDesignSystems
	return result
}

func relatedDesignSystems(intent string, existing []*types.Artifact) []*types.Artifact {
	terms := strings.FieldsFunc(strings.ToLower(intent), func(r rune) bool { return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') })
	var out []*types.Artifact
	for _, artifact := range existing {
		if artifact == nil || artifact.Type != types.TypeDesignSystem {
			continue
		}
		out = append(out, artifact)
	}
	sort.SliceStable(out, func(i, j int) bool {
		left := strings.ToLower(out[i].Title + " " + out[i].ID)
		right := strings.ToLower(out[j].Title + " " + out[j].ID)
		leftScore, rightScore := 0, 0
		for _, term := range terms {
			if len(term) < 2 {
				continue
			}
			if strings.Contains(left, term) {
				leftScore++
			}
			if strings.Contains(right, term) {
				rightScore++
			}
		}
		if leftScore != rightScore {
			return leftScore > rightScore
		}
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}
