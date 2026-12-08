package daemon

import (
	"time"

	"github.com/artifact-studio/studio/internal/types"
	"github.com/artifact-studio/studio/internal/versioning"
)

type agentActivityEvent struct {
	Actor         string
	TokenName     string
	AgentLabel    string
	ProjectID     string
	ArtifactID    string
	ArtifactTitle string
	Action        string
	VersionNumber *int
}

func (s *Server) emitAgentActivity(ev agentActivityEvent) {
	payload := map[string]any{
		"action":     ev.Action,
		"projectId":  ev.ProjectID,
		"artifactId": ev.ArtifactID,
	}
	if ev.ArtifactTitle != "" {
		payload["artifactTitle"] = ev.ArtifactTitle
	}
	if ev.VersionNumber != nil {
		payload["versionNumber"] = *ev.VersionNumber
	}
	s.hub.Broadcast(types.Event{
		Type:       "agent.activity",
		ProjectID:  ev.ProjectID,
		ArtifactID: ev.ArtifactID,
		Actor: &types.EventActor{
			Actor:      ev.Actor,
			TokenName:  ev.TokenName,
			AgentLabel: ev.AgentLabel,
		},
		Payload:   payload,
		Timestamp: time.Now().UnixMilli(),
	})
}

func (s *Server) emitVersionActivity(res *versioning.CommitResult) {
	if res == nil || res.Unchanged || res.Artifact == nil || res.Version == nil {
		return
	}
	verNum := res.Version.Number
	s.emitAgentActivity(agentActivityEvent{
		Actor:         res.Version.Actor,
		TokenName:     res.Version.TokenName,
		AgentLabel:    res.Version.AgentLabel,
		ProjectID:     res.Artifact.ProjectID,
		ArtifactID:    res.Artifact.ID,
		ArtifactTitle: res.Artifact.Title,
		Action:        res.Version.Kind,
		VersionNumber: &verNum,
	})
}
