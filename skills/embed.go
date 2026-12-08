package skills

import _ "embed"

// StudioSkill is the canonical agent-facing Artifact Studio workflow.
//
//go:embed studio/SKILL.md
var StudioSkill []byte
