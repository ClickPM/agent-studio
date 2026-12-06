package daemon

import (
	"context"
	"log"
	"net/url"

	"github.com/agent-studio/studio/internal/auth"
)

// Presented describes how the workbench/browser was notified for an artifact
// write or open action (§7.3, §8).
type Presented struct {
	Mode        string `json:"mode"`
	ClientCount int    `json:"clientCount"`
	ViewURL     string `json:"viewUrl"`
	LoginURL    string `json:"loginUrl,omitempty"`
	Hint        string `json:"hint,omitempty"`
}

// presenter coordinates live presentation of artifacts to connected workbench
// tabs or system browsers (§8). Slice S3 implements §8 rule 3 (mode "none" with
// connected WS count, viewUrl, fresh 120s loginUrl, and hint); S6 extends
// Present with following-tab navigation and local browser opening.
type presenter struct {
	hub          *eventHub
	auth         *auth.Service
	publicOrigin func() string
}

func newPresenter(hub *eventHub, authSvc *auth.Service, publicOrigin func() string) *presenter {
	return &presenter{
		hub:          hub,
		auth:         authSvc,
		publicOrigin: publicOrigin,
	}
}

func (p *presenter) Present(ctx context.Context, principal auth.Principal, artifactID string, preferEmbedded bool) Presented {
	origin := p.publicOrigin()
	nextPath := "/a/" + url.PathEscape(artifactID)
	viewURL := origin + nextPath
	clientCount := 0
	if p.hub != nil {
		clientCount = p.hub.ClientCount()
	}

	var loginURL string
	if p.auth != nil && principal.TokenName != "" && origin != "" {
		link, err := p.auth.CreateLoginLink(ctx, principal.TokenName, nextPath, origin)
		if err != nil {
			log.Printf("presenter: create login link for artifact %s: %v", artifactID, err)
		} else if link != nil {
			loginURL = link.URL
		}
	}

	hint := "Open viewUrl in your browser or use loginUrl for one-time sign-in."
	if preferEmbedded {
		hint = "Embedded presentation requested; open viewUrl directly."
	} else if clientCount > 0 {
		hint = "Workbench is connected; open viewUrl or use loginUrl to view this artifact."
	}

	return Presented{
		Mode:        "none",
		ClientCount: clientCount,
		ViewURL:     viewURL,
		LoginURL:    loginURL,
		Hint:        hint,
	}
}
