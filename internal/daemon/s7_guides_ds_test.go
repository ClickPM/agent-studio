package daemon

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/artifact-studio/studio/internal/guides"
)

func TestS7QuickstartHTTPAndMCPParity(t *testing.T) {
	a := newTestAPI(t)
	a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{"name": "Plain"}, nil, http.StatusCreated)
	a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{"name": "Branded", "slug": "branded"}, nil, http.StatusCreated)

	c, _ := newConnectedMCPClient(t, a.http.URL, a.token, "s7-client", "1.0", nil)

	// 1. All 9 types over HTTP GET, HTTP POST, and MCP studio_quickstart in plain project.
	for _, typeID := range guides.BuiltinTypes {
		t.Run("type/"+string(typeID), func(t *testing.T) {
			_, httpGet := a.jsonRequest(http.MethodGet, "/api/quickstart?type="+string(typeID)+"&project=plain", nil, nil, http.StatusOK)
			_, httpPost := a.jsonRequest(http.MethodPost, "/api/quickstart", map[string]any{"type": string(typeID), "project": "plain"}, nil, http.StatusOK)
			_, mcpRes := mustMCPToolOK(t, c, "studio_quickstart", map[string]any{"type": string(typeID), "project": "plain"})

			for label, payload := range map[string]map[string]any{"GET": httpGet, "POST": httpPost, "MCP": mcpRes} {
				if payload["recommendedType"] != string(typeID) {
					t.Fatalf("%s recommendedType = %v, want %s", label, payload["recommendedType"], typeID)
				}
				typeSpec := payload["typeSpec"].(map[string]any)
				if typeSpec["id"] != string(typeID) {
					t.Fatalf("%s typeSpec.id = %v, want %s", label, typeSpec["id"], typeID)
				}
				if payload["designSystem"] != nil {
					t.Fatalf("%s designSystem = %v, want nil in plain project", label, payload["designSystem"])
				}
				guideText, _ := payload["guide"].(string)
				for _, heading := range guides.RequiredHeadings {
					if !hasExactLine(guideText, heading) {
						t.Errorf("%s guide for %s lacks exact heading %q", label, typeID, heading)
					}
				}
			}
			if httpGet["guide"] != mcpRes["guide"] {
				t.Fatalf("HTTP and MCP quickstart guides diverged for %s", typeID)
			}

			// Publish starter files from quickstart and assert diagnostics.passed == true.
			rawStarters := mcpRes["starterFiles"].([]any)
			files := make([]any, 0, len(rawStarters))
			for _, item := range rawStarters {
				m := item.(map[string]any)
				if content, ok := m["content"].(string); ok {
					files = append(files, map[string]any{"path": m["path"], "content": content})
				}
			}
			if len(files) == 0 {
				t.Fatalf("no starter file contents returned for %s", typeID)
			}
			_, created := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
				"project": "plain",
				"type":    string(typeID),
				"title":   "Starter " + string(typeID),
				"files":   files,
			}, nil, http.StatusCreated)
			diags := created["diagnostics"].(map[string]any)
			if diags["passed"] != true {
				t.Fatalf("%s starter files failed check: %#v", typeID, diags)
			}
		})
	}

	// 2. Intent recommendations over HTTP and MCP (all 4 §12 examples + other 5 types).
	intentCases := []struct {
		intent string
		want   string
	}{
		{"investor slide deck", "slides"},
		{"quarterly budget spreadsheet", "sheets"},
		{"brand color tokens design system", "design-system"},
		{"animated product intro video", "motion"},
		{"mobile checkout UI mockup artboard", "design"},
		{"system architecture brainstorm flowchart whiteboard", "whiteboard"},
		{"product requirements specification document", "docs"},
		{"monthly revenue KPI analytics dashboard", "data"},
		{"interactive marketing landing page website", "page"},
	}
	for _, tc := range intentCases {
		_, httpRes := a.jsonRequest(http.MethodPost, "/api/quickstart", map[string]any{"intent": tc.intent}, nil, http.StatusOK)
		_, mcpRes := mustMCPToolOK(t, c, "studio_quickstart", map[string]any{"intent": tc.intent})
		if httpRes["recommendedType"] != tc.want || mcpRes["recommendedType"] != tc.want {
			t.Errorf("intent %q: HTTP=%v MCP=%v, want %s", tc.intent, httpRes["recommendedType"], mcpRes["recommendedType"], tc.want)
		}
	}

	// 3. Branded project with generated DS exposes cssVariables (matching tokens.css) and designMd (1..4096 bytes).
	_, dsCreated := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"project": "branded",
		"type":    "design-system",
		"title":   "Brand DS",
	}, nil, http.StatusCreated)
	dsID := dsCreated["artifact"].(map[string]any)["id"].(string)
	a.jsonRequest(http.MethodPost, "/api/artifacts/"+dsID+"/design-system/generate", map[string]any{}, nil, http.StatusOK)
	a.jsonRequest(http.MethodPatch, "/api/projects/branded", map[string]any{"designSystemId": dsID}, nil, http.StatusOK)

	tokensCSSBytes, err := os.ReadFile(filepath.Join(a.server.homeDir, "artifacts", dsID, "project", "tokens.css"))
	if err != nil {
		t.Fatal(err)
	}
	tokensCSS := string(tokensCSSBytes)

	_, qsBranded := mustMCPToolOK(t, c, "studio_quickstart", map[string]any{"type": "design", "project": "branded"})
	dsSummary := qsBranded["designSystem"].(map[string]any)
	if dsSummary["id"] != dsID || dsSummary["name"] != "Brand DS" || dsSummary["version"] != float64(1) {
		t.Fatalf("unexpected branded quickstart designSystem: %#v", dsSummary)
	}
	cssVars := dsSummary["cssVariables"].([]any)
	if len(cssVars) < 5 {
		t.Fatalf("expected >= 5 cssVariables, got %d: %#v", len(cssVars), cssVars)
	}
	for _, raw := range cssVars {
		v := raw.(string)
		if !strings.HasPrefix(v, "--") || !strings.Contains(tokensCSS, v+":") {
			t.Errorf("cssVariable %q is not declared in tokens.css", v)
		}
	}
	designMD := dsSummary["designMd"].(string)
	if len(designMD) == 0 || len(designMD) > 4096 || !utf8.ValidString(designMD) {
		t.Fatalf("invalid designMd length=%d validUTF8=%v", len(designMD), utf8.ValidString(designMD))
	}
}

func TestS7QuickstartUnavailableAndUngeneratedDefaultDS(t *testing.T) {
	a := newTestAPI(t)
	c, _ := newConnectedMCPClient(t, a.http.URL, a.token, "s7-ds-warn", "1.0", nil)

	findWarning := func(resp map[string]any, code string) map[string]any {
		list, _ := resp["warnings"].([]any)
		for _, item := range list {
			m := item.(map[string]any)
			if m["code"] == code {
				return m
			}
		}
		return nil
	}

	// 1. Soft-deleted default DS -> designSystem null + ds.default_unavailable warning on both HTTP & MCP.
	dsDeleted := a.create("design-system", "Deleted DS", "")
	a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{
		"name": "Deleted DS Proj", "slug": "qs-deleted-ds", "designSystemId": dsDeleted.ID,
	}, nil, http.StatusCreated)
	a.jsonRequest(http.MethodDelete, "/api/artifacts/"+dsDeleted.ID, nil, nil, http.StatusOK)

	_, httpDel := a.jsonRequest(http.MethodGet, "/api/quickstart?type=design&project=qs-deleted-ds", nil, nil, http.StatusOK)
	_, mcpDel := mustMCPToolOK(t, c, "studio_quickstart", map[string]any{"type": "design", "project": "qs-deleted-ds"})
	for label, res := range map[string]map[string]any{"HTTP": httpDel, "MCP": mcpDel} {
		if res["designSystem"] != nil {
			t.Fatalf("%s expected nil designSystem for soft-deleted default, got %#v", label, res["designSystem"])
		}
		w := findWarning(res, "ds.default_unavailable")
		if w == nil || w["severity"] != "warning" || !strings.Contains(w["message"].(string), dsDeleted.ID) {
			t.Fatalf("%s missing ds.default_unavailable warning: %#v", label, res["warnings"])
		}
	}

	// 2. Missing and wrong-type project default DS via SQLite setup.
	db, err := sql.Open("sqlite", filepath.Join(a.server.homeDir, "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, projMissing := a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{
		"name": "Missing DS Proj", "slug": "qs-missing-ds",
	}, nil, http.StatusCreated)
	projMissingID := projMissing["project"].(map[string]any)["id"].(string)
	if _, err := db.Exec(`PRAGMA foreign_keys=OFF`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE projects SET design_system_id = ? WHERE id = ?`, "00000000-0000-0000-0000-00000000beef", projMissingID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA foreign_keys=ON`); err != nil {
		t.Fatal(err)
	}
	_, httpMissing := a.jsonRequest(http.MethodGet, "/api/quickstart?type=page&project=qs-missing-ds", nil, nil, http.StatusOK)
	if httpMissing["designSystem"] != nil || findWarning(httpMissing, "ds.default_unavailable") == nil {
		t.Fatalf("missing default DS not reported: %#v", httpMissing)
	}

	wrongArt := a.create("docs", "Not A DS", "")
	_, projWrong := a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{
		"name": "Wrong Type DS Proj", "slug": "qs-wrong-ds",
	}, nil, http.StatusCreated)
	projWrongID := projWrong["project"].(map[string]any)["id"].(string)
	if _, err := db.Exec(`UPDATE projects SET design_system_id = ? WHERE id = ?`, wrongArt.ID, projWrongID); err != nil {
		t.Fatal(err)
	}
	_, httpWrong := a.jsonRequest(http.MethodGet, "/api/quickstart?type=page&project=qs-wrong-ds", nil, nil, http.StatusOK)
	if httpWrong["designSystem"] != nil || findWarning(httpWrong, "ds.default_unavailable") == nil {
		t.Fatalf("wrong-type default DS not reported: %#v", httpWrong)
	}

	// 3. Ungenerated DS -> ds.not_generated warning (not ds.default_unavailable).
	_, bareDS := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"type":       "design-system",
		"title":      "Bare DS",
		"replaceAll": true,
		"check":      false,
		"files":      []any{map[string]any{"path": "project/tokens.json", "content": `{}`}},
	}, nil, http.StatusCreated)
	bareDSID := bareDS["artifact"].(map[string]any)["id"].(string)
	a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{
		"name": "Ungen DS Proj", "slug": "qs-ungen-ds", "designSystemId": bareDSID,
	}, nil, http.StatusCreated)
	_, httpUngen := a.jsonRequest(http.MethodGet, "/api/quickstart?type=design&project=qs-ungen-ds", nil, nil, http.StatusOK)
	if findWarning(httpUngen, "ds.not_generated") == nil {
		t.Fatalf("expected ds.not_generated warning for ungenerated DS: %#v", httpUngen["warnings"])
	}
	if findWarning(httpUngen, "ds.default_unavailable") != nil {
		t.Fatalf("ungenerated DS must not emit ds.default_unavailable: %#v", httpUngen["warnings"])
	}
}

func TestS7AutoInstallOutdatedSyncAndChecks(t *testing.T) {
	a := newTestAPI(t)
	c, _ := newConnectedMCPClient(t, a.http.URL, a.token, "s7-ds-sync", "1.0", nil)

	a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{"name": "Plain"}, nil, http.StatusCreated)
	a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{"name": "Branded", "slug": "branded"}, nil, http.StatusCreated)

	_, dsCreated := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"project": "branded", "type": "design-system", "title": "Brand DS",
	}, nil, http.StatusCreated)
	dsID := dsCreated["artifact"].(map[string]any)["id"].(string)
	a.jsonRequest(http.MethodPatch, "/api/projects/branded", map[string]any{"designSystemId": dsID}, nil, http.StatusOK)

	// Auto-install into all 5 DS-capable types in v1; clean diagnostics.
	dsTypes := []string{"data", "design", "motion", "page", "slides"}
	brandedIDs := make(map[string]string, len(dsTypes))
	for _, typ := range dsTypes {
		_, res := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
			"project": "branded", "type": typ, "title": "Branded " + typ,
		}, nil, http.StatusCreated)
		art := res["artifact"].(map[string]any)
		if art["designSystemId"] != dsID || art["designSystemVersion"] != float64(1) || art["currentVersion"] != float64(1) {
			t.Fatalf("branded %s did not auto-install DS v1 in v1: %#v", typ, art)
		}
		diags := res["diagnostics"].(map[string]any)
		if diags["passed"] != true {
			t.Fatalf("branded %s failed check: %#v", typ, diags)
		}
		brandedIDs[typ] = art["id"].(string)
	}

	// Non-DS types must NOT auto-install.
	for _, typ := range []string{"docs", "sheets", "whiteboard"} {
		_, res := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
			"project": "branded", "type": typ, "title": "Branded " + typ,
		}, nil, http.StatusCreated)
		art := res["artifact"].(map[string]any)
		if art["designSystemId"] != nil && art["designSystemId"] != "" {
			t.Fatalf("%s must not auto-install DS: %#v", typ, art)
		}
	}

	// Evolve DS -> dependent artifact becomes outdated.
	tokensPath := filepath.Join(a.server.homeDir, "artifacts", dsID, "project", "tokens.json")
	tokensRaw, err := os.ReadFile(tokensPath)
	if err != nil {
		t.Fatal(err)
	}
	updatedTokens := strings.Replace(string(tokensRaw), "#155eef", "#0b6e4f", 1)
	a.jsonRequest(http.MethodPost, "/api/artifacts/"+dsID+"/versions", map[string]any{
		"baseVersion": 1,
		"files":       []any{map[string]any{"path": "project/tokens.json", "content": updatedTokens}},
	}, nil, http.StatusCreated)
	a.jsonRequest(http.MethodPost, "/api/artifacts/"+dsID+"/design-system/generate", map[string]any{}, nil, http.StatusOK)

	pageID := brandedIDs["page"]
	_, detail := a.jsonRequest(http.MethodGet, "/api/artifacts/"+pageID, nil, nil, http.StatusOK)
	dsStat := detail["designSystem"].(map[string]any)
	if dsStat["designSystemId"] != dsID || dsStat["installedVersion"] != float64(1) || dsStat["latestVersion"] != float64(3) || dsStat["outdated"] != true {
		t.Fatalf("unexpected DSStatus after DS evolved: %#v", dsStat)
	}
	_, mcpStatus := mustMCPToolOK(t, c, "studio_design_system", map[string]any{"action": "status", "artifact_id": pageID})
	if mcpStatus["outdated"] != true {
		t.Fatalf("MCP DS status not outdated: %#v", mcpStatus)
	}

	// Stale baseVersion fails with 409 version_conflict; matching baseVersion succeeds with project default DS.
	a.jsonRequest(http.MethodPost, "/api/artifacts/"+pageID+"/design-system/install", map[string]any{
		"baseVersion": 99,
	}, nil, http.StatusConflict)
	_, installed := a.jsonRequest(http.MethodPost, "/api/artifacts/"+pageID+"/design-system/install", map[string]any{
		"baseVersion": 1,
	}, nil, http.StatusOK)
	if installed["version"].(map[string]any)["kind"] != "ds_install" {
		t.Fatalf("expected kind=ds_install, got %#v", installed["version"])
	}
	if installed["artifact"].(map[string]any)["designSystemVersion"] != float64(3) {
		t.Fatalf("expected designSystemVersion=3, got %#v", installed["artifact"])
	}

	// Checks on page/data/motion HTML entries, edit check, and check:false.
	hasDiag := func(resp map[string]any, code, file string) bool {
		diags := resp["diagnostics"].(map[string]any)["diagnostics"].([]any)
		for _, item := range diags {
			m := item.(map[string]any)
			if m["code"] == code && (file == "" || m["file"] == file) {
				return true
			}
		}
		return false
	}

	_, pgPub := a.jsonRequest(http.MethodPost, "/api/artifacts/"+pageID+"/versions", map[string]any{
		"baseVersion": 2,
		"files": []any{
			map[string]any{"path": "index.html", "content": `<!doctype html><html><head><link rel=stylesheet href=project/tokens.css></head><body><p style="color:#ff0000;background:#ffcccc">raw</p><img src="missing.png" alt="gone"></body></html>`},
			map[string]any{"path": ".artifact.json", "content": `{"version":1,"capabilities":["dom","local-storage"]}`},
		},
	}, nil, http.StatusCreated)
	for _, want := range [][2]string{
		{"ds.raw_color", "index.html"},
		{"design.missing_asset", "index.html"},
		{"contrast.below_aa", "index.html"},
		{"page.local_storage", ".artifact.json"},
	} {
		if !hasDiag(pgPub, want[0], want[1]) {
			t.Errorf("page publish missing %s on %s: %#v", want[0], want[1], pgPub["diagnostics"])
		}
	}

	// Edit away the raw color -> ds.raw_color disappears and diagnostics.passed is present.
	_, pgEdit := a.jsonRequest(http.MethodPost, "/api/artifacts/"+pageID+"/edits", map[string]any{
		"path":  "index.html",
		"edits": []any{map[string]any{"oldString": `color:#ff0000;background:#ffcccc`, "newString": `color:var(--color-primary);background:var(--color-background)`}},
	}, nil, http.StatusCreated)
	if hasDiag(pgEdit, "ds.raw_color", "") {
		t.Errorf("edit did not clear ds.raw_color: %#v", pgEdit["diagnostics"])
	}
	if _, ok := pgEdit["diagnostics"].(map[string]any)["passed"]; !ok {
		t.Errorf("edit result missing diagnostics.passed: %#v", pgEdit)
	}

	// check:false omits diagnostics key on publish, edit, and create.
	_, skipPub := a.jsonRequest(http.MethodPost, "/api/artifacts/"+pageID+"/versions", map[string]any{
		"baseVersion": 4,
		"check":       false,
		"files":       []any{map[string]any{"path": "notes.txt", "content": "x"}},
	}, nil, http.StatusCreated)
	if _, exists := skipPub["diagnostics"]; exists {
		t.Fatalf("check:false on publish must omit diagnostics key: %#v", skipPub)
	}
	_, skipEdit := a.jsonRequest(http.MethodPost, "/api/artifacts/"+pageID+"/edits", map[string]any{
		"path":  "notes.txt",
		"check": false,
		"edits": []any{map[string]any{"oldString": "x", "newString": "y"}},
	}, nil, http.StatusCreated)
	if _, exists := skipEdit["diagnostics"]; exists {
		t.Fatalf("check:false on edit must omit diagnostics key: %#v", skipEdit)
	}
	_, skipCreate := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"project": "plain",
		"type":    "page",
		"title":   "Skip Check Page",
		"check":   false,
	}, nil, http.StatusCreated)
	if _, exists := skipCreate["diagnostics"]; exists {
		t.Fatalf("check:false on create must omit diagnostics key: %#v", skipCreate)
	}

	// Data and motion raw color checks.
	_, dataPub := a.jsonRequest(http.MethodPost, "/api/artifacts/"+brandedIDs["data"]+"/versions", map[string]any{
		"baseVersion": 1,
		"files":       []any{map[string]any{"path": "project/dashboard.html", "content": `<!doctype html><html><body><p style="color:#ff0000">raw</p></body></html>`}},
	}, nil, http.StatusCreated)
	if !hasDiag(dataPub, "ds.raw_color", "project/dashboard.html") {
		t.Errorf("data publish missing ds.raw_color: %#v", dataPub["diagnostics"])
	}

	_, motionPub := a.jsonRequest(http.MethodPost, "/api/artifacts/"+brandedIDs["motion"]+"/versions", map[string]any{
		"baseVersion": 1,
		"files":       []any{map[string]any{"path": "project/scenes/scene-01.html", "content": `<!doctype html><html><body><p style="color:#ff0000">raw</p></body></html>`}},
	}, nil, http.StatusCreated)
	if !hasDiag(motionPub, "ds.raw_color", "project/scenes/scene-01.html") {
		t.Errorf("motion publish missing ds.raw_color: %#v", motionPub["diagnostics"])
	}

	// Plain page without DS must NOT report ds.raw_color.
	_, plainPage := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"project": "plain",
		"type":    "page",
		"title":   "No DS Page",
		"files":   []any{map[string]any{"path": "index.html", "content": `<!doctype html><html><body><p style="color:#ff0000">raw</p></body></html>`}},
	}, nil, http.StatusCreated)
	if hasDiag(plainPage, "ds.raw_color", "") {
		t.Errorf("plain page without DS must not flag ds.raw_color: %#v", plainPage["diagnostics"])
	}
}

func TestS7MCPInstructionsAndSkill(t *testing.T) {
	if len(mcpInstructions) == 0 || len(mcpInstructions) > 1500 {
		t.Fatalf("mcpInstructions length = %d, want 1..1500", len(mcpInstructions))
	}
	for _, needle := range []string{
		"studio_quickstart",
		"studio_publish",
		"studio_edit",
		"base_version",
		"version_conflict",
		"viewUrl",
		"studio_history",
		"studio_rollback",
		"studio_upload",
	} {
		if !strings.Contains(mcpInstructions, needle) {
			t.Errorf("mcpInstructions missing %q", needle)
		}
	}

	skillPath := filepath.Join("..", "..", "skills", "studio", "SKILL.md")
	skillBytes, err := os.ReadFile(skillPath)
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	if len(skillBytes) == 0 || len(skillBytes) > 600 {
		t.Fatalf("SKILL.md length = %d, want 1..600", len(skillBytes))
	}
	skillText := string(skillBytes)
	if !strings.Contains(skillText, "initialize") || !strings.Contains(skillText, "instructions") {
		t.Errorf("SKILL.md must defer to server initialize instructions: %q", skillText)
	}
}

func hasExactLine(text, want string) bool {
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if line == want {
			return true
		}
	}
	return false
}
