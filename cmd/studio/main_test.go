package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/daemon"
)

func executeCLI(t *testing.T, home, addr string, args ...string) (string, error) {
	t.Helper()
	command := newRootCommand()
	arguments := []string{"--home", home, "--addr", addr}
	arguments = append(arguments, args...)
	command.SetArgs(arguments)
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&output)
	err := command.ExecuteContext(context.Background())
	return output.String(), err
}

func startCLITestDaemon(t *testing.T, home string) (string, context.CancelFunc) {
	t.Helper()
	server, err := daemon.New(daemon.Config{HomeDir: home, Addr: "127.0.0.1:0", Opener: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Start(ctx) }()
	deadline := time.Now().Add(3 * time.Second)
	for server.Addr() == "127.0.0.1:0" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if server.Addr() == "127.0.0.1:0" {
		cancel()
		t.Fatal("daemon did not start")
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	return server.Addr(), cancel
}

func TestWaitForListenAddrHandlesHostEphemeralPort(t *testing.T) {
	server, err := daemon.New(daemon.Config{HomeDir: t.TempDir(), Addr: "127.0.0.1:0", Opener: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	addr, err := waitForListenAddr(ctx, server, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if addr == "" || strings.HasSuffix(addr, ":0") {
		t.Fatalf("ephemeral listen address = %q", addr)
	}
}

func TestCLITypesCreateListCheckDataCommentsExportAndSkill(t *testing.T) {
	home := t.TempDir()
	addr, _ := startCLITestDaemon(t, home)

	output, err := executeCLI(t, home, addr, "types", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var typeList struct {
		Types []struct {
			ID string `json:"id"`
		} `json:"types"`
	}
	if err := json.Unmarshal([]byte(output), &typeList); err != nil {
		t.Fatalf("types list JSON: %v\n%s", err, output)
	}
	if len(typeList.Types) != 9 {
		t.Fatalf("got %d types, want 9", len(typeList.Types))
	}

	output, err = executeCLI(t, home, addr, "create", "design-system", "--title", "CLI Design System", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Artifact struct {
			ID string `json:"id"`
		} `json:"artifact"`
	}
	if err := json.Unmarshal([]byte(output), &created); err != nil {
		t.Fatalf("create JSON: %v\n%s", err, output)
	}
	if created.Artifact.ID == "" {
		t.Fatalf("create returned no artifact: %s", output)
	}
	for _, file := range []string{"tokens.css", "DESIGN.md"} {
		if _, err := os.Stat(filepath.Join(home, "artifacts", created.Artifact.ID, "project", file)); err != nil {
			t.Fatal(err)
		}
	}

	output, err = executeCLI(t, home, addr, "create", "whiteboard", "--title", "CLI Board", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(output), &created); err != nil {
		t.Fatal(err)
	}
	boardID := created.Artifact.ID
	output, err = executeCLI(t, home, addr, "list", "--type", "whiteboard", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Artifacts []struct {
			ID string `json:"id"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal([]byte(output), &listed); err != nil || len(listed.Artifacts) != 1 || listed.Artifacts[0].ID != boardID {
		t.Fatalf("list JSON: %v\n%s", err, output)
	}

	output, err = executeCLI(t, home, addr, "check", created.Artifact.ID, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, `"passed": true`) {
		t.Fatalf("check did not pass: %s", output)
	}

	items := `{"width":800,"height":600,"items":[{"id":"one","type":"rect","x":10,"y":20,"width":100,"height":50,"fill":"#155eef"}]}`
	if output, err = executeCLI(t, home, addr, "data", "set", boardID, "db/board/items.json", items); err != nil {
		t.Fatalf("data set: %v\n%s", err, output)
	}
	output, err = executeCLI(t, home, addr, "data", "get", boardID, "db/board/items.json")
	if err != nil || !strings.Contains(output, `"one"`) {
		t.Fatalf("data get: %v\n%s", err, output)
	}
	if _, err := executeCLI(t, home, addr, "data", "patch", boardID, "db/board/items.json", `{"width":900}`); err != nil {
		t.Fatal(err)
	}
	if _, err := executeCLI(t, home, addr, "data", "list", boardID, "db/board/"); err != nil {
		t.Fatal(err)
	}
	if _, err := executeCLI(t, home, addr, "data", "set", boardID, "db/board/temp.json", `{"ok":true}`); err != nil {
		t.Fatal(err)
	}
	if _, err := executeCLI(t, home, addr, "data", "delete", boardID, "db/board/temp.json"); err != nil {
		t.Fatal(err)
	}

	output, err = executeCLI(t, home, addr, "comments", "add", boardID, "--author", "reviewer", "--body", "CLI review", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var commentResult struct {
		Comment struct {
			ID string `json:"id"`
		} `json:"comment"`
	}
	if err := json.Unmarshal([]byte(output), &commentResult); err != nil || commentResult.Comment.ID == "" {
		t.Fatalf("comment add: %v\n%s", err, output)
	}
	commentID := commentResult.Comment.ID
	if _, err := executeCLI(t, home, addr, "comments", "reply", boardID, commentID, "--author", "agent", "--body", "CLI reply"); err != nil {
		t.Fatal(err)
	}
	if _, err := executeCLI(t, home, addr, "comments", "resolve", boardID, commentID); err != nil {
		t.Fatal(err)
	}
	output, err = executeCLI(t, home, addr, "comments", "list", boardID, "--include-resolved")
	if err != nil || !strings.Contains(output, "CLI review") || !strings.Contains(output, "CLI reply") {
		t.Fatalf("comments list: %v\n%s", err, output)
	}

	output, err = executeCLI(t, home, addr, "export", boardID, "--format", "svg", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var exported struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(output), &exported); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exported.Path)
	if err != nil || !bytes.Contains(data, []byte("<svg")) {
		t.Fatalf("SVG export invalid: %v\n%s", err, data)
	}

	output, err = executeCLI(t, home, addr, "open", boardID, "--prefer-embedded", "--json")
	if err != nil || !strings.Contains(output, `"mode": "none"`) || !strings.Contains(output, "/a/"+boardID) {
		t.Fatalf("open embedded: %v\n%s", err, output)
	}

	skillDir := t.TempDir()
	output, err = executeCLI(t, home, addr, "skill", "install", "--target", "all", "--dir", skillDir, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var installed struct {
		Installed []string `json:"installed"`
	}
	if err := json.Unmarshal([]byte(output), &installed); err != nil || len(installed.Installed) != 3 {
		t.Fatalf("skill install: %v\n%s", err, output)
	}
	for _, path := range installed.Installed {
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(data, []byte("studio mcp")) || !bytes.Contains(data, []byte("instructions")) {
			t.Fatalf("installed skill incomplete: %v\n%s", err, data)
		}
	}

	output, err = executeCLI(t, home, addr, "version")
	if err != nil || strings.TrimSpace(output) != "studio "+version {
		t.Fatalf("version: %v\n%s", err, output)
	}
}

func TestCLITypesFromAndCheckFailure(t *testing.T) {
	home := t.TempDir()
	addr, _ := startCLITestDaemon(t, home)
	source := filepath.Join(t.TempDir(), "claude.html")
	if err := os.WriteFile(source, []byte(`<!doctype html><html><body><h1>Imported CLI Page</h1></body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	output, err := executeCLI(t, home, addr, "types", "from", source, "--id", "cli-import", "--name", "CLI Import", "--json")
	if err != nil || !strings.Contains(output, `"id": "cli-import"`) {
		t.Fatalf("types from: %v\n%s", err, output)
	}
	output, err = executeCLI(t, home, addr, "create", "cli-import", "--title", "Imported", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Artifact struct {
			ID string `json:"id"`
		} `json:"artifact"`
	}
	if err := json.Unmarshal([]byte(output), &created); err != nil {
		t.Fatal(err)
	}
	if created.Artifact.ID == "" {
		t.Fatalf("custom type create failed: %s", output)
	}
	output, err = executeCLI(t, home, addr, "create", "page", "--title", "Broken Page", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(output), &created); err != nil {
		t.Fatal(err)
	}
	if _, err := executeCLI(t, home, addr, "data", "set", created.Artifact.ID, ".artifact.json", `{"capabilities":["not-allowed"]}`); err != nil {
		t.Fatal(err)
	}
	output, err = executeCLI(t, home, addr, "check", created.Artifact.ID, "--json")
	if err == nil || !strings.Contains(output, `"passed": false`) {
		t.Fatalf("check should fail on error diagnostics: err=%v\n%s", err, output)
	}
	if !strings.Contains(err.Error(), "conformance failed") {
		t.Fatalf("unexpected check error: %v", err)
	}
}

func TestCLIDSGenerateAndInstall(t *testing.T) {
	home := t.TempDir()
	addr, _ := startCLITestDaemon(t, home)

	output, err := executeCLI(t, home, addr, "create", "design-system", "--title", "CLI Generated Design System", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Artifact struct {
			ID string `json:"id"`
		} `json:"artifact"`
	}
	if err := json.Unmarshal([]byte(output), &created); err != nil {
		t.Fatalf("create design-system JSON: %v\n%s", err, output)
	}
	if created.Artifact.ID == "" {
		t.Fatalf("create returned no design-system artifact: %s", output)
	}
	dsID := created.Artifact.ID
	dsRoot := filepath.Join(home, "artifacts", dsID)

	tokensPath := filepath.Join(dsRoot, "project", "tokens.json")
	data, err := os.ReadFile(tokensPath)
	if err != nil {
		t.Fatal(err)
	}
	var tokens map[string]any
	if err := json.Unmarshal(data, &tokens); err != nil {
		t.Fatal(err)
	}
	themes, ok := tokens["themes"].(map[string]any)
	if !ok {
		t.Fatal("tokens.json has no themes object")
	}
	light, ok := themes["light"].(map[string]any)
	if !ok {
		t.Fatal("tokens.json has no light theme")
	}
	colors, ok := light["colors"].(map[string]any)
	if !ok {
		t.Fatal("tokens.json light theme has no colors object")
	}
	colors["primary"] = "#0f766e"
	data, err = json.MarshalIndent(tokens, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := executeCLI(t, home, addr, "data", "set", dsID, "project/tokens.json", string(data)); err != nil {
		t.Fatal(err)
	}

	output, err = executeCLI(t, home, addr, "ds", "generate", dsID, "--json")
	if err != nil {
		t.Fatalf("ds generate: %v\n%s", err, output)
	}
	var generated struct {
		OK    bool     `json:"ok"`
		Files []string `json:"files"`
	}
	if err := json.Unmarshal([]byte(output), &generated); err != nil {
		t.Fatalf("ds generate JSON: %v\n%s", err, output)
	}
	if !generated.OK || len(generated.Files) != 3 {
		t.Fatalf("unexpected ds generate response: %s", output)
	}
	css, err := os.ReadFile(filepath.Join(dsRoot, "project", "tokens.css"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(css, []byte("#0f766e")) {
		t.Fatalf("generated tokens.css does not contain updated primary color:\n%s", css)
	}

	output, err = executeCLI(t, home, addr, "create", "design", "--title", "CLI Installed Design", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(output), &created); err != nil {
		t.Fatalf("create design JSON: %v\n%s", err, output)
	}
	if created.Artifact.ID == "" {
		t.Fatalf("create returned no design artifact: %s", output)
	}
	designID := created.Artifact.ID
	designRoot := filepath.Join(home, "artifacts", designID)

	output, err = executeCLI(t, home, addr, "ds", "install", dsID, designID, "--json")
	if err != nil {
		t.Fatalf("ds install: %v\n%s", err, output)
	}
	var installed struct {
		OK       bool `json:"ok"`
		Artifact struct {
			ID             string `json:"id"`
			DesignSystemID string `json:"designSystemId"`
		} `json:"artifact"`
	}
	if err := json.Unmarshal([]byte(output), &installed); err != nil {
		t.Fatalf("ds install JSON: %v\n%s", err, output)
	}
	if !installed.OK || installed.Artifact.ID != designID || installed.Artifact.DesignSystemID != dsID {
		t.Fatalf("unexpected ds install response: %s", output)
	}
	installedCSS, err := os.ReadFile(filepath.Join(designRoot, "project", "design-system", "tokens.css"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(installedCSS, []byte("#0f766e")) {
		t.Fatalf("installed tokens.css does not contain updated primary color:\n%s", installedCSS)
	}
}

func TestCLIHelpAndUnknownCommand(t *testing.T) {
	output, err := executeCLI(t, t.TempDir(), "127.0.0.1:0", "--help")
	if err != nil || !strings.Contains(output, "create") || !strings.Contains(output, "serve") {
		t.Fatalf("help: %v\n%s", err, output)
	}
	_, err = executeCLI(t, t.TempDir(), "127.0.0.1:0", "does-not-exist")
	if err == nil {
		t.Fatal(fmt.Sprintf("unknown command unexpectedly succeeded"))
	}
}

func TestErrorCountFromResult(t *testing.T) {
	valid := []struct {
		name  string
		value any
		want  int
	}{
		{"zero_int", map[string]any{"errorCount": 0, "passed": true}, 0},
		{"positive_float", map[string]any{"errorCount": float64(3), "passed": false}, 3},
		{"struct_value", struct {
			ErrorCount int `json:"errorCount"`
		}{ErrorCount: 2}, 2},
	}
	for _, tc := range valid {
		t.Run("valid_"+tc.name, func(t *testing.T) {
			got, err := errorCountFromResult(tc.value)
			if err != nil {
				t.Fatalf("errorCountFromResult(%#v) unexpected err: %v", tc.value, err)
			}
			if got != tc.want {
				t.Fatalf("errorCountFromResult(%#v) = %d, want %d", tc.value, got, tc.want)
			}
		})
	}

	invalid := []struct {
		name  string
		value any
	}{
		{"nil_value", nil},
		{"missing_field", map[string]any{"passed": true}},
		{"null_field", map[string]any{"errorCount": nil}},
		{"string_field", map[string]any{"errorCount": "0"}},
		{"bool_field", map[string]any{"errorCount": false}},
		{"fractional_float", map[string]any{"errorCount": 1.5}},
		{"negative_count", map[string]any{"errorCount": -1}},
		{"wrong_case_field", map[string]any{"ErrorCount": 0}},
		{"non_object_string", "not-an-object"},
		{"non_object_slice", []int{1, 2}},
		{"unmarshalable", make(chan int)},
	}
	for _, tc := range invalid {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			if got, err := errorCountFromResult(tc.value); err == nil {
				t.Fatalf("errorCountFromResult(%#v) = %d, want error", tc.value, got)
			}
		})
	}
}

func TestCLITokenCommandsLoginAndTokenPriority(t *testing.T) {
	home := t.TempDir()
	addr, _ := startCLITestDaemon(t, home)

	// studio token create (with slash in name)
	out, err := executeCLI(t, home, addr, "token", "create", "ci/runner", "--role", "agent", "--json")
	if err != nil {
		t.Fatalf("token create: %v\n%s", err, out)
	}
	var created struct {
		Name  string `json:"name"`
		Role  string `json:"role"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatalf("decode token create: %v\n%s", err, out)
	}
	if created.Name != "ci/runner" || created.Role != "agent" || !strings.HasPrefix(created.Token, "ast_") {
		t.Fatalf("unexpected created token: %+v", created)
	}

	// studio token list
	out, err = executeCLI(t, home, addr, "token", "list", "--json")
	if err != nil {
		t.Fatalf("token list: %v\n%s", err, out)
	}
	if strings.Contains(out, created.Token) {
		t.Fatalf("token list leaked plaintext secret: %s", out)
	}
	if !strings.Contains(out, `"ci/runner"`) {
		t.Fatalf("token list missing ci/runner: %s", out)
	}

	// --token flag authenticates as the agent token (cannot manage tokens)
	_, err = executeCLI(t, t.TempDir(), addr, "--token", created.Token, "token", "list", "--json")
	if err == nil || !strings.Contains(err.Error(), "admin") {
		t.Fatalf("agent token on token list err = %v, want forbidden", err)
	}

	// --token-file authenticates as the agent token for artifact listing
	tokFile := filepath.Join(t.TempDir(), "agent.tok")
	if err := os.WriteFile(tokFile, []byte(created.Token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = executeCLI(t, t.TempDir(), addr, "--token-file", tokFile, "list", "--json")
	if err != nil || !strings.Contains(out, `"artifacts"`) {
		t.Fatalf("list with --token-file failed: err=%v out=%s", err, out)
	}

	// studio token revoke
	out, err = executeCLI(t, home, addr, "token", "revoke", "ci/runner", "--json")
	if err != nil || !strings.Contains(out, `"revoked": true`) {
		t.Fatalf("token revoke failed: err=%v out=%s", err, out)
	}

	// studio login --no-open --json
	out, err = executeCLI(t, home, addr, "login", "--no-open", "--json")
	if err != nil {
		t.Fatalf("login failed: %v\n%s", err, out)
	}
	var loginRes struct {
		URL       string `json:"url"`
		ExpiresAt string `json:"expiresAt"`
	}
	if err := json.Unmarshal([]byte(out), &loginRes); err != nil {
		t.Fatalf("decode login: %v\n%s", err, out)
	}
	if !strings.HasPrefix(loginRes.URL, "http://127.0.0.1:") || !strings.Contains(loginRes.URL, "/auth/login?") || loginRes.ExpiresAt == "" {
		t.Fatalf("unexpected login response: %+v", loginRes)
	}
}

func TestCLIRemoteHTTPOnlyProjectPublishHistoryRollback(t *testing.T) {
	daemonHome := t.TempDir()
	addr, _ := startCLITestDaemon(t, daemonHome)
	tokBytes, err := os.ReadFile(filepath.Join(daemonHome, "token"))
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(tokBytes))
	serverURL := "http://" + addr

	emptyHome := t.TempDir()
	runRemote := func(args ...string) (string, error) {
		cmd := newRootCommand()
		full := append([]string{"--home", emptyHome, "--server", serverURL, "--token", token}, args...)
		cmd.SetArgs(full)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.ExecuteContext(context.Background())
		return out.String(), err
	}

	// studio project create & list
	out, err := runRemote("project", "create", "Remote Proj", "--slug", "remote-proj", "--json")
	if err != nil || !strings.Contains(out, `"slug": "remote-proj"`) {
		t.Fatalf("project create: err=%v out=%s", err, out)
	}
	out, err = runRemote("project", "list", "--json")
	if err != nil || !strings.Contains(out, `"remote-proj"`) {
		t.Fatalf("project list: err=%v out=%s", err, out)
	}

	// studio create --project
	out, err = runRemote("create", "page", "--project", "remote-proj", "--title", "Remote Page", "--json")
	if err != nil || !strings.Contains(out, `"id"`) {
		t.Fatalf("create --project: err=%v out=%s", err, out)
	}

	// studio publish --dir (create v1, including both UTF-8 text and binary blob)
	siteDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(siteDir, "css"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siteDir, "index.html"), []byte("<!doctype html><h1>v1</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siteDir, "css", "app.css"), []byte("h1{color:blue}"), 0o644); err != nil {
		t.Fatal(err)
	}
	binBytes := []byte{0x00, 0x01, 0x02, 0xfe, 0xff}
	if err := os.WriteFile(filepath.Join(siteDir, "data.bin"), binBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	out, err = runRemote("publish", "--type", "page", "--project", "remote-proj", "--title", "Dir Site", "--dir", siteDir, "--json")
	if err != nil {
		t.Fatalf("publish create: err=%v out=%s", err, out)
	}
	var pub1 struct {
		Artifact struct {
			ID string `json:"id"`
		} `json:"artifact"`
		Version struct {
			Number int `json:"number"`
		} `json:"version"`
	}
	if err := json.Unmarshal([]byte(out), &pub1); err != nil || pub1.Artifact.ID == "" || pub1.Version.Number != 1 {
		t.Fatalf("unexpected publish v1 response: err=%v out=%s", err, out)
	}
	if got, err := os.ReadFile(filepath.Join(daemonHome, "artifacts", pub1.Artifact.ID, "data.bin")); err != nil || !bytes.Equal(got, binBytes) {
		t.Fatalf("binary blob from publish --dir mismatch: err=%v got=%x", err, got)
	}

	// studio publish <id> --dir (update to v2)
	if err := os.WriteFile(filepath.Join(siteDir, "index.html"), []byte("<!doctype html><h1>v2</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = runRemote("publish", pub1.Artifact.ID, "--dir", siteDir, "--message", "v2 update", "--json")
	if err != nil || !strings.Contains(out, `"number": 2`) {
		t.Fatalf("publish update: err=%v out=%s", err, out)
	}

	// studio history <id>
	out, err = runRemote("history", pub1.Artifact.ID, "--from", "1", "--to", "2", "--json")
	if err != nil || !strings.Contains(out, `"index.html"`) {
		t.Fatalf("history: err=%v out=%s", err, out)
	}

	// studio rollback <id> 1
	out, err = runRemote("rollback", pub1.Artifact.ID, "1", "--json")
	if err != nil || !strings.Contains(out, `"restoredFrom": 1`) {
		t.Fatalf("rollback: err=%v out=%s", err, out)
	}

	// Confirm emptyHome never had studio.db created
	if _, err := os.Stat(filepath.Join(emptyHome, "studio.db")); !os.IsNotExist(err) {
		t.Fatalf("remote CLI unexpectedly created studio.db in --home")
	}
}

func TestCLIResultDecodeHelpers(t *testing.T) {
	if _, err := artifactFromResult(map[string]any{"artifact": map[string]any{"id": "a1", "type": "page", "title": "Hi"}}); err != nil {
		t.Fatalf("artifactFromResult valid: %v", err)
	}
	for _, bad := range []any{nil, "bad", map[string]any{}, map[string]any{"artifact": nil}, map[string]any{"artifact": "bad"}, map[string]any{"artifact": map[string]any{}}} {
		if _, err := artifactFromResult(bad); err == nil {
			t.Fatalf("artifactFromResult(%#v) expected error", bad)
		}
	}

	if v, err := versionNumberFromResult(map[string]any{"version": map[string]any{"number": 3}}); err != nil || v != 3 {
		t.Fatalf("versionNumberFromResult valid = (%d, %v)", v, err)
	}
	for _, bad := range []any{nil, map[string]any{}, map[string]any{"version": "bad"}, map[string]any{"version": map[string]any{"number": "3"}}, map[string]any{"version": map[string]any{"number": 0}}} {
		if _, err := versionNumberFromResult(bad); err == nil {
			t.Fatalf("versionNumberFromResult(%#v) expected error", bad)
		}
	}

	if _, err := artifactsFromResult(map[string]any{"artifacts": []any{}}); err != nil {
		t.Fatalf("artifactsFromResult valid: %v", err)
	}
	if _, err := artifactsFromResult(map[string]any{"artifacts": "not-array"}); err == nil {
		t.Fatal("artifactsFromResult expected error for non-array")
	}
	if _, err := artifactsFromResult(map[string]any{}); err == nil {
		t.Fatal("artifactsFromResult expected error for missing field")
	}

	if _, err := diagnosticsFromResult(map[string]any{"diagnostics": []any{}}); err != nil {
		t.Fatalf("diagnosticsFromResult valid: %v", err)
	}
	if _, err := diagnosticsFromResult(map[string]any{"diagnostics": 42}); err == nil {
		t.Fatal("diagnosticsFromResult expected error for invalid type")
	}

	if _, err := historyVersionsFromResult(map[string]any{"versions": []any{map[string]any{"number": 1, "kind": "create"}}}); err != nil {
		t.Fatalf("historyVersionsFromResult valid: %v", err)
	}
	if _, err := historyVersionsFromResult(map[string]any{"versions": "oops"}); err == nil {
		t.Fatal("historyVersionsFromResult expected error for invalid type")
	}

	if _, err := projectsFromResult(map[string]any{"projects": []any{}}); err != nil {
		t.Fatalf("projectsFromResult valid: %v", err)
	}
	if _, err := projectsFromResult(map[string]any{}); err == nil {
		t.Fatal("projectsFromResult expected error for missing field")
	}
	if _, err := projectFromResult(map[string]any{"project": map[string]any{"id": "p1", "slug": "default"}}); err != nil {
		t.Fatalf("projectFromResult valid: %v", err)
	}
	if _, err := projectFromResult(map[string]any{"project": map[string]any{}}); err == nil {
		t.Fatal("projectFromResult expected error for empty project")
	}

	if _, err := tokensFromResult(map[string]any{"tokens": []any{}}); err != nil {
		t.Fatalf("tokensFromResult valid: %v", err)
	}
	if _, err := tokensFromResult(map[string]any{"tokens": false}); err == nil {
		t.Fatal("tokensFromResult expected error for invalid type")
	}
	if _, _, _, err := createdTokenFromResult(map[string]any{"name": "a", "role": "agent", "token": "ast_x"}); err != nil {
		t.Fatalf("createdTokenFromResult valid: %v", err)
	}
	if _, _, _, err := createdTokenFromResult(map[string]any{"name": "a"}); err == nil {
		t.Fatal("createdTokenFromResult expected error for missing fields")
	}
	if _, err := loginURLFromResult(map[string]any{"url": "http://127.0.0.1:4810/auth/login?code=x"}); err != nil {
		t.Fatalf("loginURLFromResult valid: %v", err)
	}
	if _, err := loginURLFromResult(map[string]any{"url": ""}); err == nil {
		t.Fatal("loginURLFromResult expected error for empty url")
	}
	if _, err := designSystemFilesFromResult(map[string]any{"files": []string{"a"}}); err != nil {
		t.Fatalf("designSystemFilesFromResult valid: %v", err)
	}
	if _, err := designSystemFilesFromResult(map[string]any{"files": 123}); err == nil {
		t.Fatal("designSystemFilesFromResult expected error for invalid type")
	}
	if _, err := gcSummaryFromResult(map[string]any{"purgedArtifacts": 1, "deletedBlobs": 2, "freedBytes": 300}); err != nil {
		t.Fatalf("gcSummaryFromResult valid: %v", err)
	}
	if _, err := gcSummaryFromResult(map[string]any{"purgedArtifacts": "bad"}); err == nil {
		t.Fatal("gcSummaryFromResult expected error for invalid type")
	}
}

func TestCLIGCAndStop(t *testing.T) {
	home := t.TempDir()
	server, err := daemon.New(daemon.Config{HomeDir: home, Addr: "127.0.0.1:0", Opener: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- server.Start(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	addr, err := waitForListenAddr(ctx, server, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	metaPath := filepath.Join(home, "daemon.json")
	if err := writeJSONFileAtomic(metaPath, map[string]any{
		"url":        server.URL(),
		"contentUrl": server.ContentURL(),
		"addr":       addr,
		"pid":        os.Getpid(),
		"mode":       server.Mode(),
		"version":    daemon.Version,
	}); err != nil {
		t.Fatal(err)
	}

	out, err := executeCLI(t, home, addr, "gc", "--json")
	if err != nil {
		t.Fatalf("studio gc --json: %v\n%s", err, out)
	}
	if !strings.Contains(out, `"purgedArtifacts": 0`) {
		t.Fatalf("unexpected gc output: %s", out)
	}

	out, err = executeCLI(t, home, addr, "stop", "--json")
	if err != nil {
		t.Fatalf("studio stop --json: %v\n%s", err, out)
	}
	if !strings.Contains(out, `"stopped": true`) {
		t.Fatalf("unexpected stop output: %s", out)
	}
	select {
	case srvErr := <-done:
		if srvErr != nil {
			t.Fatalf("daemon Start returned error after stop: %v", srvErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon Start did not return after studio stop")
	}
	if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
		t.Fatalf("daemon.json still exists after stop: %v", err)
	}

	// Second stop on a stopped home must report running:false with exit 0.
	out, err = executeCLI(t, home, addr, "stop", "--json")
	if err != nil {
		t.Fatalf("second studio stop failed: %v\n%s", err, out)
	}
	var stoppedRes struct {
		Running bool `json:"running"`
	}
	if err := json.Unmarshal([]byte(out), &stoppedRes); err != nil || stoppedRes.Running {
		t.Fatalf("expected running:false, got err=%v out=%s", err, out)
	}
}

func TestCLIShareCreateListRevoke(t *testing.T) {
	home := t.TempDir()
	addr, _ := startCLITestDaemon(t, home)

	createOut, err := executeCLI(t, home, addr, "create", "whiteboard", "--title", "CLI Share Board", "--json")
	if err != nil {
		t.Fatalf("studio create: %v\n%s", err, createOut)
	}
	var artRes struct {
		Artifact struct {
			ID string `json:"id"`
		} `json:"artifact"`
	}
	if err := json.Unmarshal([]byte(createOut), &artRes); err != nil || artRes.Artifact.ID == "" {
		t.Fatalf("parse create output: %v (%s)", err, createOut)
	}
	artID := artRes.Artifact.ID

	shareOut, err := executeCLI(t, home, addr, "share", "create", artID, "--expires-in-hours", "24", "--label", "CLI link", "--json")
	if err != nil {
		t.Fatalf("studio share create: %v\n%s", err, shareOut)
	}
	var shareRes struct {
		Share struct {
			ID     string `json:"id"`
			Label  string `json:"label"`
			Active bool   `json:"active"`
			Kind   string `json:"kind"`
		} `json:"share"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(shareOut), &shareRes); err != nil {
		t.Fatalf("parse share create: %v (%s)", err, shareOut)
	}
	if shareRes.Share.ID == "" || shareRes.Share.Label != "CLI link" || !shareRes.Share.Active || !strings.Contains(shareRes.URL, "/s/") {
		t.Fatalf("unexpected share create result: %+v", shareRes)
	}

	listOut, err := executeCLI(t, home, addr, "share", "list", artID, "--json")
	if err != nil {
		t.Fatalf("studio share list: %v\n%s", err, listOut)
	}
	if !strings.Contains(listOut, shareRes.Share.ID) {
		t.Fatalf("share list missing share id: %s", listOut)
	}

	agentOut, err := executeCLI(t, home, addr, "share", "create", artID, "--kind", "agent", "--json")
	if err != nil {
		t.Fatalf("studio share create --kind agent: %v\n%s", err, agentOut)
	}
	var agentShareRes struct {
		Share struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"share"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(agentOut), &agentShareRes); err != nil {
		t.Fatalf("parse agent share create: %v (%s)", err, agentOut)
	}
	if agentShareRes.Share.Kind != "agent" || !strings.Contains(agentShareRes.URL, "/pull") {
		t.Fatalf("unexpected agent share result: %+v", agentShareRes)
	}
	if shareRes.Share.Kind != "view" {
		t.Fatalf("default share kind = %q, want view", shareRes.Share.Kind)
	}

	revokeOut, err := executeCLI(t, home, addr, "share", "revoke", artID, shareRes.Share.ID, "--json")
	if err != nil {
		t.Fatalf("studio share revoke: %v\n%s", err, revokeOut)
	}
	if !strings.Contains(revokeOut, `"active": false`) {
		t.Fatalf("unexpected share revoke output: %s", revokeOut)
	}
}
