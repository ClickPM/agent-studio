package auth_test

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/store"
	_ "modernc.org/sqlite"
)

func newTestAuthService(t *testing.T, mode string, clock func() time.Time) (*auth.Service, string) {
	t.Helper()
	home := t.TempDir()
	st, err := store.New(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc, err := auth.New(auth.Config{
		Store:   st,
		HomeDir: home,
		Mode:    mode,
		Now:     clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, home
}

func TestBootstrapLocalAndRemoteSecrets(t *testing.T) {
	for _, tc := range []struct {
		mode     string
		wantName string
	}{
		{"local", "local"},
		{"remote", "admin"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			svc, home := newTestAuthService(t, tc.mode, nil)
			tokenPath := filepath.Join(home, "token")
			keyPath := filepath.Join(home, "content.key")

			rawTokenBytes, err := os.ReadFile(tokenPath)
			if err != nil {
				t.Fatalf("read bootstrap token: %v", err)
			}
			rawToken := strings.TrimSpace(string(rawTokenBytes))
			if !strings.HasPrefix(rawToken, auth.TokenPrefix) || len(rawToken) != len(auth.TokenPrefix)+43 {
				t.Fatalf("unexpected bootstrap token format: %q (len=%d)", rawToken, len(rawToken))
			}

			keyBytes, err := os.ReadFile(keyPath)
			if err != nil || len(keyBytes) != 32 {
				t.Fatalf("content.key = len %d err=%v, want 32 bytes", len(keyBytes), err)
			}

			if runtime.GOOS != "windows" {
				for _, p := range []string{tokenPath, keyPath} {
					info, err := os.Stat(p)
					if err != nil {
						t.Fatal(err)
					}
					if perm := info.Mode().Perm(); perm != 0o600 {
						t.Fatalf("%s mode = %o, want 600", filepath.Base(p), perm)
					}
				}
			}

			// Verify plaintext token is never stored in studio.db.
			db, err := sql.Open("sqlite", filepath.Join(home, "studio.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var storedHash string
			if err := db.QueryRow(`SELECT secret_sha256 FROM tokens WHERE name = ?`, tc.wantName).Scan(&storedHash); err != nil {
				t.Fatalf("query bootstrap token row: %v", err)
			}
			if storedHash == rawToken || storedHash != auth.HashSecret(rawToken) {
				t.Fatalf("stored secret_sha256 = %q, want sha256(%q)", storedHash, rawToken)
			}

			// Authenticates as admin with agent actor.
			p, err := svc.AuthenticateBearer(context.Background(), rawToken, "  cli/1.0\x00\n  ")
			if err != nil {
				t.Fatalf("AuthenticateBearer bootstrap token: %v", err)
			}
			if p.TokenName != tc.wantName || p.Role != auth.RoleAdmin || p.Actor != auth.ActorAgent || p.AgentLabel != "cli/1.0" {
				t.Fatalf("unexpected principal: %+v", p)
			}

			// Restarting against the same home keeps the existing bootstrap token and content key.
			st2, err := store.New(home)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st2.Close() })
			svc2, err := auth.New(auth.Config{Store: st2, HomeDir: home, Mode: tc.mode})
			if err != nil {
				t.Fatal(err)
			}
			rawTokenBytes2, err := os.ReadFile(tokenPath)
			if err != nil || strings.TrimSpace(string(rawTokenBytes2)) != rawToken {
				t.Fatalf("restart modified bootstrap token")
			}
			if string(svc2.ContentKey()) != string(keyBytes) {
				t.Fatalf("restart modified content.key")
			}
		})
	}
}

func TestTokenValidationCreateLookupRevoke(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestAuthService(t, "local", nil)

	validNames := []string{"a", "local", "mac/claude-code", "team.1/sub_2/node-3/x", strings.Repeat("a", 32)}
	for _, name := range validNames {
		if err := auth.ValidateTokenName(name); err != nil {
			t.Errorf("ValidateTokenName(%q) unexpected error: %v", name, err)
		}
	}
	invalidNames := []string{
		"", "Upper", "-lead", ".dot", "_under", "a//b", "a/b/c/d/e",
		"a/b/", "/a", "has space", "bad:char", strings.Repeat("a", 33),
	}
	for _, name := range invalidNames {
		if err := auth.ValidateTokenName(name); err == nil {
			t.Errorf("ValidateTokenName(%q) = nil, want error", name)
		}
	}

	if _, err := svc.CreateToken(ctx, "mac/bad-role", "superuser"); !errors.Is(err, auth.ErrInvalidRole) {
		t.Fatalf("invalid role err = %v, want ErrInvalidRole", err)
	}

	created, err := svc.CreateToken(ctx, "mac/claude-code", auth.RoleAgent)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Token, auth.TokenPrefix) {
		t.Fatalf("token %q missing prefix", created.Token)
	}

	// Duplicate active name conflicts.
	if _, err := svc.CreateToken(ctx, "mac/claude-code", auth.RoleAgent); !errors.Is(err, auth.ErrTokenConflict) {
		t.Fatalf("duplicate active token err = %v, want ErrTokenConflict", err)
	}

	// Lookup valid, wrong, extra-byte tokens.
	p, err := svc.AuthenticateBearer(ctx, created.Token, "claude-code 9.9")
	if err != nil {
		t.Fatal(err)
	}
	if p.TokenName != "mac/claude-code" || p.Role != auth.RoleAgent || p.Actor != auth.ActorAgent || p.AgentLabel != "claude-code 9.9" {
		t.Fatalf("unexpected principal: %+v", p)
	}
	for _, bad := range []string{"", "ast_wrong", created.Token + "x", created.Token[:len(created.Token)-1], "Bearer " + created.Token} {
		if _, err := svc.AuthenticateBearer(ctx, bad, ""); !errors.Is(err, auth.ErrUnauthorized) {
			t.Errorf("AuthenticateBearer(%q) err = %v, want ErrUnauthorized", bad, err)
		}
	}

	// Revoke invalidates token and allows re-creating the same name.
	if err := svc.RevokeToken(ctx, "mac/claude-code"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateBearer(ctx, created.Token, ""); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("revoked token err = %v, want ErrUnauthorized", err)
	}
	if err := svc.RevokeToken(ctx, "mac/claude-code"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("revoking already-revoked token err = %v, want os.ErrNotExist", err)
	}
	recreated, err := svc.CreateToken(ctx, "mac/claude-code", auth.RoleAgent)
	if err != nil {
		t.Fatalf("recreate revoked token name: %v", err)
	}
	if recreated.Token == created.Token {
		t.Fatal("recreated token reused old secret")
	}
}

func TestContentCapabilitySignVerifyAndTamper(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	exp := now.Add(15 * time.Minute)
	capToken := auth.SignContentCap(key, "art-123", exp)

	parts := strings.Split(capToken, ".")
	if len(parts) != 2 || len(parts[1]) != 32 {
		t.Fatalf("unexpected cap format: %q", capToken)
	}

	if !auth.VerifyContentCap(key, capToken, "art-123", now) {
		t.Fatal("valid cap rejected")
	}
	if !auth.VerifyContentCap(key, capToken, "art-123", exp.Add(-1*time.Second)) {
		t.Fatal("valid cap 1s before expiry rejected")
	}
	if auth.VerifyContentCap(key, capToken, "art-123", exp) {
		t.Fatal("cap accepted at exact expiry timestamp")
	}
	if auth.VerifyContentCap(key, capToken, "art-123", exp.Add(time.Minute)) {
		t.Fatal("expired cap accepted")
	}
	if auth.VerifyContentCap(key, capToken, "art-other", now) {
		t.Fatal("cap accepted for foreign artifact ID")
	}
	// Tampered expiry
	tamperedExp := "9999999999." + parts[1]
	if auth.VerifyContentCap(key, tamperedExp, "art-123", now) {
		t.Fatal("tampered expiry accepted")
	}
	// Tampered signature byte
	flipped := "A"
	if parts[1][len(parts[1])-1] == 'A' {
		flipped = "B"
	}
	tamperedSig := parts[0] + "." + parts[1][:31] + flipped
	if auth.VerifyContentCap(key, tamperedSig, "art-123", now) {
		t.Fatal("tampered signature accepted")
	}
	// Wrong key
	otherKey := append([]byte(nil), key...)
	otherKey[0] ^= 0xff
	if auth.VerifyContentCap(otherKey, capToken, "art-123", now) {
		t.Fatal("cap verified with wrong key")
	}
	// Malformed tokens
	for _, bad := range []string{"", "nodot", "a.b.c", "-10." + parts[1], parts[0] + "." + parts[1][:31]} {
		if auth.VerifyContentCap(key, bad, "art-123", now) {
			t.Errorf("malformed cap %q accepted", bad)
		}
	}
}

func TestLoginCodesSingleUseExpiryAndSessions(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	svc, _ := newTestAuthService(t, "local", func() time.Time { return now })

	// Create login link with query string in next.
	link, err := svc.CreateLoginLink(ctx, "local", "/a/art-1?panel=history&v=2", "http://127.0.0.1:4810")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(link.URL)
	if err != nil {
		t.Fatal(err)
	}
	code := parsed.Query().Get("code")
	next := parsed.Query().Get("next")
	if code == "" || next != "/a/art-1?panel=history&v=2" {
		t.Fatalf("unexpected login link query: code=%q next=%q", code, next)
	}

	// Single-use exchange succeeds once.
	res, err := svc.ExchangeLoginCode(ctx, code, next)
	if err != nil {
		t.Fatalf("ExchangeLoginCode: %v", err)
	}
	if res.NextPath != "/a/art-1?panel=history&v=2" || res.Principal.Actor != auth.ActorUser || res.Principal.TokenName != "local" || res.Principal.AgentLabel != "workbench" {
		t.Fatalf("unexpected session result: %+v", res)
	}

	// Replay fails.
	if _, err := svc.ExchangeLoginCode(ctx, code, next); !errors.Is(err, auth.ErrInvalidLoginCode) {
		t.Fatalf("replay err = %v, want ErrInvalidLoginCode", err)
	}

	// Expired code fails.
	expLink, err := svc.CreateLoginLink(ctx, "local", "/", "http://127.0.0.1:4810")
	if err != nil {
		t.Fatal(err)
	}
	expParsed, _ := url.Parse(expLink.URL)
	now = now.Add(auth.LoginCodeTTL + time.Second)
	if _, err := svc.ExchangeLoginCode(ctx, expParsed.Query().Get("code"), "/"); !errors.Is(err, auth.ErrInvalidLoginCode) {
		t.Fatalf("expired login code err = %v, want ErrInvalidLoginCode", err)
	}

	// Session authentication and sliding expiry (<= 5 min throttle).
	p, slid, err := svc.AuthenticateSession(ctx, res.SessionID)
	if err != nil || slid || p.Actor != auth.ActorUser || p.TokenName != "local" {
		t.Fatalf("before slide threshold: p=%+v slid=%v err=%v", p, slid, err)
	}
	now = now.Add(auth.SessionSlideThreshold)
	p, slid, err = svc.AuthenticateSession(ctx, res.SessionID)
	if err != nil || !slid || p.TokenName != "local" {
		t.Fatalf("at slide threshold: p=%+v slid=%v err=%v", p, slid, err)
	}

	// Logout deletes session.
	if err := svc.DeleteSession(ctx, res.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.AuthenticateSession(ctx, res.SessionID); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("after logout err = %v, want ErrUnauthorized", err)
	}

	// Session expiry after 30 days.
	created, err := svc.CreateToken(ctx, "mac/agent", auth.RoleAgent)
	if err != nil {
		t.Fatal(err)
	}
	sess2, err := svc.CreateSessionFromToken(ctx, created.Token)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(auth.SessionTTL + time.Second)
	if _, _, err := svc.AuthenticateSession(ctx, sess2.SessionID); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("expired session err = %v, want ErrUnauthorized", err)
	}
}

func TestLoginCodePurgeOnInsert(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	svc, home := newTestAuthService(t, "local", func() time.Time { return now })

	db, err := sql.Open("sqlite", filepath.Join(home, "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	countLoginCodes := func() int {
		t.Helper()
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM login_codes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	extractCode := func(link *auth.LoginLink) string {
		t.Helper()
		u, err := url.Parse(link.URL)
		if err != nil {
			t.Fatal(err)
		}
		return u.Query().Get("code")
	}

	// Code A at t=0 (expires at t=120s).
	linkA, err := svc.CreateLoginLink(ctx, "local", "/a/1", "http://127.0.0.1:4810")
	if err != nil {
		t.Fatal(err)
	}
	codeA := extractCode(linkA)

	// Code B at t=10s (expires at t=130s), consumed immediately.
	now = now.Add(10 * time.Second)
	linkB, err := svc.CreateLoginLink(ctx, "local", "/a/2", "http://127.0.0.1:4810")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ExchangeLoginCode(ctx, extractCode(linkB), "/a/2"); err != nil {
		t.Fatalf("consume code B: %v", err)
	}
	if got := countLoginCodes(); got != 2 {
		t.Fatalf("login_codes count before purge = %d, want 2", got)
	}

	// Code C at t=60s (expires at t=180s): used code B is purged; unexpired unused A and C remain.
	now = now.Add(50 * time.Second) // t=60s
	linkC, err := svc.CreateLoginLink(ctx, "local", "/a/3", "http://127.0.0.1:4810")
	if err != nil {
		t.Fatal(err)
	}
	codeC := extractCode(linkC)
	if got := countLoginCodes(); got != 2 {
		t.Fatalf("login_codes count after inserting C (B used, A live) = %d, want 2", got)
	}

	// Advance to t=120s (exact expiry of A). Inserting D purges expired A, leaving live C and D.
	now = now.Add(60 * time.Second) // t=120s
	linkD, err := svc.CreateLoginLink(ctx, "local", "/a/4", "http://127.0.0.1:4810")
	if err != nil {
		t.Fatal(err)
	}
	if got := countLoginCodes(); got != 2 {
		t.Fatalf("login_codes count after inserting D (A expired, C live) = %d, want 2", got)
	}
	if _, err := svc.ExchangeLoginCode(ctx, codeA, "/a/1"); !errors.Is(err, auth.ErrInvalidLoginCode) {
		t.Fatalf("purged code A err = %v, want ErrInvalidLoginCode", err)
	}
	// Unexpired unused code C can still be consumed.
	if res, err := svc.ExchangeLoginCode(ctx, codeC, "/a/3"); err != nil || res.NextPath != "/a/3" {
		t.Fatalf("consume live code C = (%+v, %v), want /a/3", res, err)
	}

	// Advance 120.5s past D (sub-second fractional timestamp check: 240.5s > 240.0s).
	// Inserting E purges used C and expired D, leaving only E.
	now = now.Add(auth.LoginCodeTTL + 500*time.Millisecond)
	linkE, err := svc.CreateLoginLink(ctx, "local", "/a/5", "http://127.0.0.1:4810")
	if err != nil {
		t.Fatal(err)
	}
	if got := countLoginCodes(); got != 1 {
		t.Fatalf("login_codes count after inserting E (C used, D expired) = %d, want 1", got)
	}
	if _, err := svc.ExchangeLoginCode(ctx, extractCode(linkD), "/a/4"); !errors.Is(err, auth.ErrInvalidLoginCode) {
		t.Fatalf("purged code D err = %v, want ErrInvalidLoginCode", err)
	}
	if res, err := svc.ExchangeLoginCode(ctx, extractCode(linkE), "/a/5"); err != nil || res.NextPath != "/a/5" {
		t.Fatalf("consume fresh code E = (%+v, %v), want /a/5", res, err)
	}
}

func TestSanitizeNextPath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "/"},
		{"/", "/"},
		{"/a/123", "/a/123"},
		{"/a/123?panel=history&v=2", "/a/123?panel=history&v=2"},
		{"//evil.test/x", "/"},
		{"///evil.test", "/"},
		{`/\evil.test`, "/"},
		{"https://evil.test/a", "/"},
		{"http://127.0.0.1:4810/a", "/"},
		{"javascript:alert(1)", "/"},
		{"relative/path", "/"},
		{"/a/\r\nSet-Cookie: x", "/"},
		{"/a/foo\\bar", "/"},
	}
	for _, tc := range cases {
		if got := auth.SanitizeNextPath(tc.in); got != tc.want {
			t.Errorf("SanitizeNextPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestOriginAndAuthorityMatching(t *testing.T) {
	pubLocal, err := auth.ParseOriginURL("http://127.0.0.1:4810")
	if err != nil {
		t.Fatal(err)
	}
	if pubLocal.Origin != "http://127.0.0.1:4810" || pubLocal.IsHTTPS || pubLocal.IsDefaultPort {
		t.Fatalf("unexpected local spec: %+v", pubLocal)
	}
	if !pubLocal.MatchesAuthority("127.0.0.1:4810") {
		t.Fatal("exact local authority did not match")
	}
	if pubLocal.MatchesAuthority("127.0.0.1:4811") || pubLocal.MatchesAuthority("127.0.0.1") || pubLocal.MatchesAuthority("evil.test:4810") {
		t.Fatal("wrong local authority matched")
	}

	pubRemote, err := auth.ParseOriginURL("https://AS.TEST:443/")
	if err != nil {
		t.Fatal(err)
	}
	if pubRemote.Origin != "https://as.test" || !pubRemote.IsHTTPS || !pubRemote.IsDefaultPort {
		t.Fatalf("unexpected remote spec: %+v", pubRemote)
	}
	if !pubRemote.MatchesAuthority("as.test") || !pubRemote.MatchesAuthority("AS.TEST:443") {
		t.Fatal("remote authority did not match default port")
	}
	if pubRemote.MatchesAuthority("as.test:8443") || pubRemote.MatchesAuthority("as.test:80") || pubRemote.MatchesAuthority("as.test/evil") {
		t.Fatal("wrong remote authority matched")
	}

	sameHostOtherPort, err := auth.ParseOriginURL("https://as.test:8443")
	if err != nil {
		t.Fatal(err)
	}
	if auth.OriginsEqual(pubRemote, sameHostOtherPort) {
		t.Fatal("different ports considered equal origins")
	}
	if !auth.SameHostDifferentPort(pubRemote, sameHostOtherPort) {
		t.Fatal("same host different port not detected")
	}
}

func TestResolveClientTokenPriority(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "token"), []byte("ast_from_home\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	explicitFile := filepath.Join(t.TempDir(), "custom.token")
	if err := os.WriteFile(explicitFile, []byte("ast_from_file\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("STUDIO_TOKEN", "")
	got, err := auth.ResolveClientToken("", "", home)
	if err != nil || got != "ast_from_home" {
		t.Fatalf("home fallback = (%q, %v)", got, err)
	}

	got, err = auth.ResolveClientToken("", explicitFile, home)
	if err != nil || got != "ast_from_file" {
		t.Fatalf("token-file priority = (%q, %v)", got, err)
	}

	t.Setenv("STUDIO_TOKEN", "ast_from_env")
	got, err = auth.ResolveClientToken("", explicitFile, home)
	if err != nil || got != "ast_from_env" {
		t.Fatalf("env priority = (%q, %v)", got, err)
	}

	got, err = auth.ResolveClientToken("ast_from_flag", explicitFile, home)
	if err != nil || got != "ast_from_flag" {
		t.Fatalf("flag priority = (%q, %v)", got, err)
	}

	t.Setenv("STUDIO_TOKEN", "")
	if _, err := auth.ResolveClientToken("", filepath.Join(home, "missing"), home); err == nil {
		t.Fatal("missing explicit --token-file should return error")
	}
}
