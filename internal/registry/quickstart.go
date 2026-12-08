package registry

import (
	"fmt"
	"sort"
	"strings"

	"github.com/artifact-studio/studio/internal/types"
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
	normalizedPhrase := strings.Join(terms, " ")
	termSet := make(map[string]struct{}, len(terms))
	for _, term := range terms {
		termSet[term] = struct{}{}
	}
	matchesKeyword := func(keyword string) (bool, int) {
		if strings.Contains(keyword, " ") {
			if strings.Contains(" "+normalizedPhrase+" ", " "+keyword+" ") {
				return true, 6 + len([]rune(keyword))/6
			}
			return false, 0
		}
		if _, ok := termSet[keyword]; ok {
			return true, 4 + len([]rune(keyword))/8
		}
		// Match hyphenated/compound tokens or inflection prefixes (e.g. "animated" for "animate").
		if len(keyword) >= 4 {
			for _, candidate := range terms {
				if strings.HasPrefix(candidate, keyword) {
					return true, 3 + len([]rune(keyword))/8
				}
			}
		}
		return false, 0
	}

	keywords := map[types.ArtifactTypeID][]string{
		types.TypeDesignSystem: {"design system", "design-system", "designsystem", "color tokens", "style guide", "styleguide", "tokens", "token", "theme", "theming", "palette", "typography", "brand"},
		types.TypeSlides:       {"slide deck", "pitch deck", "slide", "slides", "deck", "presentation", "pitch", "keynote", "ppt", "investor"},
		types.TypeWhiteboard:   {"mind map", "flow chart", "sticky note", "whiteboard", "board", "brainstorm", "mindmap", "sticky", "diagram", "flowchart", "architecture"},
		types.TypeDocs:         {"product spec", "design doc", "doc", "docs", "document", "article", "readme", "guide", "notes", "wiki", "prd", "spec", "specification", "proposal", "memo", "handbook", "rfc"},
		types.TypeSheets:       {"sheet", "sheets", "spreadsheet", "excel", "csv", "table", "budget", "formula", "formulas", "calculator", "workbook", "ledger", "forecast"},
		types.TypeData:         {"analytics dashboard", "data", "dashboard", "analytics", "chart", "charts", "graph", "metrics", "dataset", "datasets", "kpi", "telemetry", "visualization"},
		types.TypeMotion:       {"intro video", "product intro", "motion", "animation", "animate", "animated", "video", "film", "timeline", "gif", "transition", "reel", "storyboard", "scene"},
		types.TypePage:         {"landing page", "web page", "web app", "page", "website", "webpage", "landing", "html", "site", "webapp", "prototype", "microsite", "interactive"},
		types.TypeDesign:       {"design", "canvas", "artboard", "mockup", "ui", "ux", "poster", "banner", "wireframe", "hero", "screen", "component"},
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
		bestWeight := 0
		matched := ""
		for _, keyword := range keywords[spec.ID] {
			if ok, weight := matchesKeyword(keyword); ok {
				score += weight
				if weight >= bestWeight {
					bestWeight = weight
					matched = keyword
				}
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
