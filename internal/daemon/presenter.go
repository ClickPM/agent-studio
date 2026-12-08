package daemon

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"strings"
	"sync"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/opener"
	"github.com/artifact-studio/studio/internal/types"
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

type presenterConfig struct {
	hub          *eventHub
	auth         *auth.Service
	publicOrigin func() string
	mode         string
	openBrowser  string
	opener       func(string) error
}

type presentRequest struct {
	Principal      auth.Principal
	TargetPath     string
	ProjectID      string
	ArtifactID     string
	Reason         string
	PreferEmbedded bool
	ExplicitOpen   bool
}

// presenter coordinates live presentation of artifacts to connected workbench
// tabs or system browsers (§8 rules 1-4).
type presenter struct {
	hub          *eventHub
	auth         *auth.Service
	publicOrigin func() string
	mode         string
	openBrowser  string
	openURL      func(string) error

	mu             sync.Mutex
	openedSessions map[string]bool
}

func newPresenter(cfg presenterConfig) *presenter {
	openFn := cfg.opener
	if openFn == nil {
		openFn = opener.Open
	}
	mode := cfg.mode
	if mode == "" {
		mode = ModeLocal
	}
	openBrowser := cfg.openBrowser
	if openBrowser == "" {
		if mode == ModeRemote {
			openBrowser = OpenBrowserNever
		} else {
			openBrowser = OpenBrowserAuto
		}
	}
	return &presenter{
		hub:            cfg.hub,
		auth:           cfg.auth,
		publicOrigin:   cfg.publicOrigin,
		mode:           mode,
		openBrowser:    openBrowser,
		openURL:        openFn,
		openedSessions: make(map[string]bool),
	}
}

func presenterSessionKey(principal auth.Principal) string {
	if sid := strings.TrimSpace(principal.MCPSessionID); sid != "" {
		return "mcp:" + sid
	}
	return "tok:" + principal.TokenName + "|" + principal.AgentLabel
}

// ForgetSession removes an MCP session key from the in-memory opened-browser
// tracking map when the session closes.
func (p *presenter) ForgetSession(mcpSessionID string) {
	sid := strings.TrimSpace(mcpSessionID)
	if sid == "" {
		return
	}
	p.mu.Lock()
	delete(p.openedSessions, "mcp:"+sid)
	p.mu.Unlock()
}

// Present applies §8 presenter rules for an artifact write.
func (p *presenter) Present(ctx context.Context, principal auth.Principal, artifactID string, preferEmbedded bool) Presented {
	return p.PresentArtifact(ctx, principal, "", artifactID, "write", preferEmbedded, false)
}

// PresentArtifact applies §8 presenter rules for an artifact write or open.
func (p *presenter) PresentArtifact(
	ctx context.Context,
	principal auth.Principal,
	projectID string,
	artifactID string,
	reason string,
	preferEmbedded bool,
	explicitOpen bool,
) Presented {
	presented, _ := p.PresentPath(ctx, presentRequest{
		Principal:      principal,
		TargetPath:     "/a/" + url.PathEscape(artifactID),
		ProjectID:      projectID,
		ArtifactID:     artifactID,
		Reason:         reason,
		PreferEmbedded: preferEmbedded,
		ExplicitOpen:   explicitOpen,
	})
	return presented
}

// PresentPath applies §8 presenter rules for any workbench path (`/a/{id}`,
// `/p/{slug}`, or `/`). It returns any CreateLoginLink error alongside the
// Presented value so explicit open handlers can report auth/DB failures.
func (p *presenter) PresentPath(ctx context.Context, req presentRequest) (Presented, error) {
	origin := ""
	if p.publicOrigin != nil {
		origin = p.publicOrigin()
	}
	targetPath := strings.TrimSpace(req.TargetPath)
	if targetPath == "" || !strings.HasPrefix(targetPath, "/") || strings.HasPrefix(targetPath, "//") {
		targetPath = "/"
	}
	viewURL := origin + targetPath
	reason := req.Reason
	if reason == "" {
		reason = "write"
	}

	// Non-agent writes (e.g. workbench user cookie edits) do not hijack tabs or
	// open new browser windows (§8 triggers on agent writes and explicit open).
	if !req.ExplicitOpen && req.Principal.Actor == auth.ActorUser {
		clientCount := 0
		if p.hub != nil {
			clientCount = p.hub.ClientCount()
		}
		return Presented{
			Mode:        "none",
			ClientCount: clientCount,
			ViewURL:     viewURL,
			Hint:        "Workbench user action; browser presentation skipped.",
		}, nil
	}

	var actor *types.EventActor
	if req.Principal.Actor != "" || req.Principal.TokenName != "" {
		actor = &types.EventActor{
			Actor:      req.Principal.Actor,
			TokenName:  req.Principal.TokenName,
			AgentLabel: req.Principal.AgentLabel,
		}
	}

	// Rule 1: connected tab(s) with follow=true -> pick most recently focused.
	var target FollowingTarget
	if p.hub != nil {
		target = p.hub.PresentToFollowing(targetPath, reason, req.ProjectID, req.ArtifactID, actor)
	}
	if target.HasFollower {
		if target.AlreadyVisible {
			return Presented{
				Mode:        "already_visible",
				ClientCount: target.ClientCount,
				ViewURL:     viewURL,
			}, nil
		}
		if target.Sent {
			return Presented{
				Mode:        "navigated",
				ClientCount: target.ClientCount,
				ViewURL:     viewURL,
			}, nil
		}
	}

	// Helper to issue a fresh 120s one-time login link for modes that need one.
	issueLoginLink := func() (string, error) {
		if p.auth == nil || req.Principal.TokenName == "" || origin == "" {
			return "", nil
		}
		link, err := p.auth.CreateLoginLink(ctx, req.Principal.TokenName, targetPath, origin)
		if err != nil {
			log.Printf("presenter: create login link for %s: %v", targetPath, err)
			return "", err
		}
		if link == nil {
			return "", nil
		}
		return link.URL, nil
	}

	// Rule 4: connected workbench tabs exist, but all have follow disabled.
	if target.ClientCount > 0 {
		loginURL, linkErr := issueLoginLink()
		return Presented{
			Mode:        "none",
			ClientCount: target.ClientCount,
			ViewURL:     viewURL,
			LoginURL:    loginURL,
			Hint:        "All connected workbench tabs have follow disabled; enable Follow or open viewUrl directly.",
		}, linkErr
	}

	// Rule 3: no connected tabs, check conditions that suppress local auto-open.
	if req.PreferEmbedded {
		loginURL, linkErr := issueLoginLink()
		return Presented{
			Mode:        "none",
			ClientCount: 0,
			ViewURL:     viewURL,
			LoginURL:    loginURL,
			Hint:        "Embedded presentation requested (prefer_embedded); open viewUrl or use loginUrl.",
		}, linkErr
	}
	if p.mode == ModeRemote {
		loginURL, linkErr := issueLoginLink()
		return Presented{
			Mode:        "none",
			ClientCount: 0,
			ViewURL:     viewURL,
			LoginURL:    loginURL,
			Hint:        "Daemon is running in remote mode; open viewUrl or use loginUrl in your local browser.",
		}, linkErr
	}
	if p.openBrowser == OpenBrowserNever {
		loginURL, linkErr := issueLoginLink()
		return Presented{
			Mode:        "none",
			ClientCount: 0,
			ViewURL:     viewURL,
			LoginURL:    loginURL,
			Hint:        "Browser auto-open is disabled (--open-browser never); open viewUrl or use loginUrl.",
		}, linkErr
	}

	// Rule 2: local mode, --open-browser auto, not prefer_embedded, no connected
	// tabs. Open once per session key; explicit open bypasses the once-per-session limit.
	sessionKey := presenterSessionKey(req.Principal)
	reserved := false
	if !req.ExplicitOpen {
		p.mu.Lock()
		if p.openedSessions[sessionKey] {
			p.mu.Unlock()
			loginURL, linkErr := issueLoginLink()
			return Presented{
				Mode:        "none",
				ClientCount: 0,
				ViewURL:     viewURL,
				LoginURL:    loginURL,
				Hint:        "No workbench tabs are connected and this session already opened a browser window; open viewUrl or use loginUrl.",
			}, linkErr
		}
		p.openedSessions[sessionKey] = true
		reserved = true
		p.mu.Unlock()
	}

	loginURL, linkErr := issueLoginLink()
	if linkErr != nil {
		if reserved {
			p.mu.Lock()
			delete(p.openedSessions, sessionKey)
			p.mu.Unlock()
		}
		return Presented{
			Mode:        "none",
			ClientCount: 0,
			ViewURL:     viewURL,
			Hint:        fmt.Sprintf("Could not create login link (%v); open viewUrl directly.", linkErr),
		}, linkErr
	}

	openTarget := loginURL
	if openTarget == "" {
		openTarget = viewURL
	}
	if openTarget == "" {
		if reserved {
			p.mu.Lock()
			delete(p.openedSessions, sessionKey)
			p.mu.Unlock()
		}
		return Presented{
			Mode:        "none",
			ClientCount: 0,
			ViewURL:     viewURL,
			Hint:        "No workbench tabs are connected and no public URL is configured.",
		}, nil
	}

	if err := p.openURL(openTarget); err != nil {
		log.Printf("presenter: open browser for %s: %v", targetPath, err)
		if reserved {
			p.mu.Lock()
			delete(p.openedSessions, sessionKey)
			p.mu.Unlock()
		}
		return Presented{
			Mode:        "none",
			ClientCount: 0,
			ViewURL:     viewURL,
			LoginURL:    loginURL,
			Hint:        fmt.Sprintf("No workbench tabs are connected and system browser opener failed (%v); open viewUrl or use loginUrl.", err),
		}, nil
	}

	p.mu.Lock()
	p.openedSessions[sessionKey] = true
	p.mu.Unlock()

	return Presented{
		Mode:        "opened_browser",
		ClientCount: 0,
		ViewURL:     viewURL,
	}, nil
}
