// Package auth implements Platform v2 authentication, token management,
// browser sessions, one-time login links, signed content capability URLs, and
// Origin/Host enforcement primitives.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/artifact-studio/studio/internal/store"
	"github.com/google/uuid"
)

const (
	// TokenPrefix prefixes every generated Artifact Studio bearer token.
	TokenPrefix = "ast_"

	RoleAdmin = "admin"
	RoleAgent = "agent"

	ActorAgent  = "agent"
	ActorUser   = "user"
	ActorSystem = "system"

	AuthMethodBearer = "bearer"
	AuthMethodCookie = "cookie"

	LoginCodeTTL          = 120 * time.Second
	SessionTTL            = 30 * 24 * time.Hour
	SessionSlideThreshold = 5 * time.Minute
	TokenTouchThreshold   = 1 * time.Minute

	WorkbenchContentCapTTL = 12 * time.Hour
	RenderContentCapTTL    = 15 * time.Minute
	DownloadCapTTL         = 15 * time.Minute

	CookieNameHTTP  = "as_session"
	CookieNameHTTPS = "__Host-as_session"
)

var (
	ErrUnauthorized     = errors.New("auth: unauthorized")
	ErrForbidden        = errors.New("auth: forbidden")
	ErrInvalidTokenName = errors.New("auth: invalid token name")
	ErrInvalidRole      = errors.New("auth: invalid token role")
	ErrTokenConflict    = store.ErrTokenConflict
	ErrInvalidLoginCode = store.ErrInvalidLoginCode
)

var tokenNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}(/[a-z0-9][a-z0-9._-]{0,31}){0,3}$`)

// Principal is the authenticated identity attached to every app-router request.
type Principal struct {
	TokenName    string `json:"tokenName"`
	Role         string `json:"role"`
	Actor        string `json:"actor"`
	AgentLabel   string `json:"agentLabel,omitempty"`
	MCPSessionID string `json:"mcpSessionId,omitempty"`
	AuthMethod   string `json:"-"`
}

type principalContextKey struct{}

// WithPrincipal attaches principal to ctx.
func WithPrincipal(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, principal)
}

// PrincipalFromContext extracts the authenticated principal from ctx.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok
}

// TokenInfo is the public metadata view of a token (never includes secret/hash).
type TokenInfo struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Role       string     `json:"role"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	RevokedAt  *time.Time `json:"revokedAt,omitempty"`
}

// CreatedToken is returned once when creating a new token.
type CreatedToken struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Role      string    `json:"role"`
	Token     string    `json:"token"`
	CreatedAt time.Time `json:"createdAt"`
}

// LoginLink is a single-use browser login link.
type LoginLink struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// SessionResult holds a newly created browser session cookie value and identity.
type SessionResult struct {
	SessionID string
	NextPath  string
	Principal Principal
	ExpiresAt time.Time
}

// Service manages tokens, sessions, login links, and content capability keys.
type Service struct {
	store      *store.Store
	homeDir    string
	mode       string
	contentKey []byte
	now        func() time.Time
}

// Config configures an auth Service.
type Config struct {
	Store   *store.Store
	HomeDir string
	Mode    string // "local" | "remote"
	Now     func() time.Time
}

// New initializes the auth Service and bootstraps secrets (content.key and the
// first-start admin token file) with 0600 permissions.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("auth: store is required")
	}
	homeDir := strings.TrimSpace(cfg.HomeDir)
	if homeDir == "" {
		homeDir = cfg.Store.HomeDir()
	}
	mode := strings.TrimSpace(cfg.Mode)
	if mode == "" {
		mode = "local"
	}
	if mode != "local" && mode != "remote" {
		return nil, fmt.Errorf("auth: unsupported mode %q", mode)
	}
	clock := cfg.Now
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	key, err := EnsureContentKey(homeDir)
	if err != nil {
		return nil, err
	}
	svc := &Service{
		store:      cfg.Store,
		homeDir:    homeDir,
		mode:       mode,
		contentKey: key,
		now:        clock,
	}
	if err := svc.bootstrap(context.Background()); err != nil {
		return nil, err
	}
	return svc, nil
}

func (s *Service) bootstrap(ctx context.Context) error {
	count, err := s.store.CountTokens(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	bootstrapName := "local"
	if s.mode == "remote" {
		bootstrapName = "admin"
	}
	created, err := s.CreateToken(ctx, bootstrapName, RoleAdmin)
	if err != nil {
		return fmt.Errorf("auth: create bootstrap token: %w", err)
	}
	tokenPath := filepath.Join(s.homeDir, "token")
	if err := WriteSecretFileAtomic(tokenPath, []byte(created.Token+"\n")); err != nil {
		return fmt.Errorf("auth: write bootstrap token file: %w", err)
	}
	return nil
}

// ContentKey returns a copy of the 32-byte HMAC key used to sign content URLs.
func (s *Service) ContentKey() []byte {
	out := make([]byte, len(s.contentKey))
	copy(out, s.contentKey)
	return out
}

// SignContentCap signs a content capability token for artifactID valid for ttl.
func (s *Service) SignContentCap(artifactID string, ttl time.Duration) (string, time.Time) {
	expiresAt := s.now().UTC().Add(ttl).Truncate(time.Second)
	return SignContentCap(s.contentKey, artifactID, expiresAt), expiresAt
}

// VerifyContentCap validates capToken for artifactID against the current time.
func (s *Service) VerifyContentCap(capToken, artifactID string) bool {
	return VerifyContentCap(s.contentKey, capToken, artifactID, s.now().UTC())
}

// SignDownloadCap signs a download capability token for (artifactID, fileName) valid for ttl.
func (s *Service) SignDownloadCap(artifactID, fileName string, ttl time.Duration) (string, time.Time) {
	expiresAt := s.now().UTC().Add(ttl).Truncate(time.Second)
	return SignDownloadCap(s.contentKey, artifactID, fileName, expiresAt), expiresAt
}

// VerifyDownloadCap validates capToken for (artifactID, fileName) against the current time.
func (s *Service) VerifyDownloadCap(capToken, artifactID, fileName string) bool {
	return VerifyDownloadCap(s.contentKey, capToken, artifactID, fileName, s.now().UTC())
}

// CreateToken generates a new bearer token and persists only its SHA-256 hash.
func (s *Service) CreateToken(ctx context.Context, name, role string) (*CreatedToken, error) {
	if err := ValidateTokenName(name); err != nil {
		return nil, err
	}
	if role == "" {
		role = RoleAgent
	}
	if err := ValidateRole(role); err != nil {
		return nil, err
	}
	secret, err := GenerateToken()
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	id := uuid.NewString()
	row := store.TokenRow{
		ID:           id,
		Name:         name,
		Role:         role,
		SecretSHA256: HashSecret(secret),
		CreatedAt:    now,
	}
	if err := s.store.InsertToken(ctx, row); err != nil {
		return nil, err
	}
	return &CreatedToken{
		ID:        id,
		Name:      name,
		Role:      role,
		Token:     secret,
		CreatedAt: now,
	}, nil
}

// ListTokens lists tokens without exposing secrets or hashes.
func (s *Service) ListTokens(ctx context.Context, includeRevoked bool) ([]TokenInfo, error) {
	rows, err := s.store.ListTokens(ctx, includeRevoked)
	if err != nil {
		return nil, err
	}
	out := make([]TokenInfo, 0, len(rows))
	for _, row := range rows {
		out = append(out, TokenInfo{
			ID:         row.ID,
			Name:       row.Name,
			Role:       row.Role,
			CreatedAt:  row.CreatedAt,
			LastUsedAt: row.LastUsedAt,
			RevokedAt:  row.RevokedAt,
		})
	}
	return out, nil
}

// RevokeToken revokes the active token with the given name and clears its sessions.
func (s *Service) RevokeToken(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return ErrInvalidTokenName
	}
	return s.store.RevokeTokenByName(ctx, name, s.now().UTC())
}

// AuthenticateBearer validates a bearer token using constant-time comparison
// across all active token hashes and returns an agent Principal.
func (s *Service) AuthenticateBearer(ctx context.Context, rawToken, rawAgentLabel string) (Principal, error) {
	matched, err := s.lookupActiveToken(ctx, rawToken)
	if err != nil {
		return Principal{}, err
	}
	now := s.now().UTC()
	if matched.LastUsedAt == nil || now.Sub(*matched.LastUsedAt) >= TokenTouchThreshold {
		if err := s.store.TouchTokenLastUsed(ctx, matched.ID, now); err != nil {
			log.Printf("auth: record last use of token %q: %v", matched.Name, err)
		}
	}
	return Principal{
		TokenName:  matched.Name,
		Role:       matched.Role,
		Actor:      ActorAgent,
		AgentLabel: SanitizeAgentLabel(rawAgentLabel),
		AuthMethod: AuthMethodBearer,
	}, nil
}

func (s *Service) lookupActiveToken(ctx context.Context, rawToken string) (*store.TokenRow, error) {
	rawToken = strings.TrimSpace(rawToken)
	if !strings.HasPrefix(rawToken, TokenPrefix) || len(rawToken) <= len(TokenPrefix) {
		return nil, ErrUnauthorized
	}
	wantHash := []byte(HashSecret(rawToken))
	rows, err := s.store.ListTokens(ctx, false)
	if err != nil {
		return nil, err
	}
	var matched *store.TokenRow
	for i := range rows {
		if subtle.ConstantTimeCompare([]byte(rows[i].SecretSHA256), wantHash) == 1 {
			rowCopy := rows[i]
			matched = &rowCopy
		}
	}
	if matched == nil {
		return nil, ErrUnauthorized
	}
	return matched, nil
}

// CreateLoginLink generates a single-use login link valid for 120 seconds.
func (s *Service) CreateLoginLink(ctx context.Context, tokenName, nextPath, publicOrigin string) (*LoginLink, error) {
	if strings.TrimSpace(tokenName) == "" {
		return nil, ErrUnauthorized
	}
	code, err := GenerateRandomSecret()
	if err != nil {
		return nil, err
	}
	sanitizedNext := SanitizeNextPath(nextPath)
	now := s.now().UTC()
	expiresAt := now.Add(LoginCodeTTL)
	err = s.store.InsertLoginCode(ctx, store.LoginCodeRow{
		CodeSHA256: HashSecret(code),
		TokenName:  tokenName,
		NextPath:   sanitizedNext,
		ExpiresAt:  expiresAt,
	}, now)
	if err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("code", code)
	params.Set("next", sanitizedNext)
	linkURL := strings.TrimRight(publicOrigin, "/") + "/auth/login?" + params.Encode()
	return &LoginLink{
		URL:       linkURL,
		ExpiresAt: expiresAt,
	}, nil
}

// ExchangeLoginCode atomically consumes code and issues a 30-day browser session.
func (s *Service) ExchangeLoginCode(ctx context.Context, code, queryNext string) (*SessionResult, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, ErrInvalidLoginCode
	}
	now := s.now().UTC()
	row, err := s.store.ConsumeLoginCode(ctx, HashSecret(code), now)
	if err != nil {
		return nil, err
	}
	tok, err := s.store.GetActiveTokenByName(ctx, row.TokenName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrInvalidLoginCode
		}
		return nil, err
	}
	nextTarget := row.NextPath
	if queryNext != "" {
		nextTarget = queryNext
	}
	nextTarget = SanitizeNextPath(nextTarget)
	return s.createSessionForToken(ctx, tok, nextTarget)
}

// CreateSessionFromToken validates a plaintext bearer token and creates a
// browser session for it (used by POST /api/auth/session).
func (s *Service) CreateSessionFromToken(ctx context.Context, rawToken string) (*SessionResult, error) {
	tok, err := s.lookupActiveToken(ctx, rawToken)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	if tok.LastUsedAt == nil || now.Sub(*tok.LastUsedAt) >= TokenTouchThreshold {
		if err := s.store.TouchTokenLastUsed(ctx, tok.ID, now); err != nil {
			log.Printf("auth: record last use of token %q: %v", tok.Name, err)
		}
	}
	return s.createSessionForToken(ctx, tok, "/")
}

func (s *Service) createSessionForToken(ctx context.Context, tok *store.TokenRow, nextPath string) (*SessionResult, error) {
	sessionID, err := GenerateRandomSecret()
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	expiresAt := now.Add(SessionTTL)
	if err := s.store.InsertSession(ctx, store.SessionRow{
		IDSHA256:   HashSecret(sessionID),
		TokenName:  tok.Name,
		CreatedAt:  now,
		ExpiresAt:  expiresAt,
		LastSeenAt: now,
	}); err != nil {
		return nil, err
	}
	return &SessionResult{
		SessionID: sessionID,
		NextPath:  SanitizeNextPath(nextPath),
		ExpiresAt: expiresAt,
		Principal: Principal{
			TokenName:  tok.Name,
			Role:       tok.Role,
			Actor:      ActorUser,
			AgentLabel: "workbench",
			AuthMethod: AuthMethodCookie,
		},
	}, nil
}

// AuthenticateSession validates a browser session cookie and slides its expiry
// at most once every SessionSlideThreshold (5 minutes). It returns the resolved
// Principal and whether the session was slid.
func (s *Service) AuthenticateSession(ctx context.Context, rawSessionID string) (Principal, bool, error) {
	rawSessionID = strings.TrimSpace(rawSessionID)
	if rawSessionID == "" {
		return Principal{}, false, ErrUnauthorized
	}
	idHash := HashSecret(rawSessionID)
	sess, err := s.store.GetSessionByHash(ctx, idHash)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Principal{}, false, ErrUnauthorized
		}
		return Principal{}, false, err
	}
	now := s.now().UTC()
	if !now.Before(sess.ExpiresAt) {
		if err := s.store.DeleteSession(ctx, idHash); err != nil {
			log.Printf("auth: delete expired session: %v", err)
		}
		return Principal{}, false, ErrUnauthorized
	}
	tok, err := s.store.GetActiveTokenByName(ctx, sess.TokenName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Principal{}, false, ErrUnauthorized
		}
		return Principal{}, false, err
	}
	slid := false
	if now.Sub(sess.LastSeenAt) >= SessionSlideThreshold {
		if err := s.store.TouchSession(ctx, idHash, now, now.Add(SessionTTL)); err != nil {
			log.Printf("auth: slide session expiry: %v", err)
		} else {
			slid = true
		}
	}
	return Principal{
		TokenName:  tok.Name,
		Role:       tok.Role,
		Actor:      ActorUser,
		AgentLabel: "workbench",
		AuthMethod: AuthMethodCookie,
	}, slid, nil
}

// DeleteSession invalidates the session matching rawSessionID.
func (s *Service) DeleteSession(ctx context.Context, rawSessionID string) error {
	rawSessionID = strings.TrimSpace(rawSessionID)
	if rawSessionID == "" {
		return nil
	}
	return s.store.DeleteSession(ctx, HashSecret(rawSessionID))
}

// ValidateTokenName checks the §4.1 token naming rule.
func ValidateTokenName(name string) error {
	if !tokenNamePattern.MatchString(name) {
		return fmt.Errorf("%w: must match %s", ErrInvalidTokenName, tokenNamePattern.String())
	}
	return nil
}

// ValidateRole checks the §4.1 token role set (admin or agent).
func ValidateRole(role string) error {
	switch role {
	case RoleAdmin, RoleAgent:
		return nil
	default:
		return fmt.Errorf("%w: must be %q or %q", ErrInvalidRole, RoleAdmin, RoleAgent)
	}
}

// GenerateToken returns "ast_" + base64url(32 random bytes).
func GenerateToken() (string, error) {
	secret, err := GenerateRandomSecret()
	if err != nil {
		return "", err
	}
	return TokenPrefix + secret, nil
}

// GenerateRandomSecret returns base64url(32 random bytes) without padding.
func GenerateRandomSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("auth: read random bytes: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// HashSecret returns the lowercase hex SHA-256 digest of secret.
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// SanitizeAgentLabel removes control characters, trims whitespace, and truncates
// to at most 64 runes (§4.1).
func SanitizeAgentLabel(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	runes := []rune(cleaned)
	if len(runes) > 64 {
		cleaned = strings.TrimSpace(string(runes[:64]))
	}
	return cleaned
}

// SanitizeNextPath accepts only a relative path starting with a single "/"
// (preserving its query string) and falls back to "/" for anything hostile or
// malformed (§4.2, §4.5).
func SanitizeNextPath(raw string) string {
	if raw == "" || !strings.HasPrefix(raw, "/") {
		return "/"
	}
	if strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, `/\`) {
		return "/"
	}
	for _, r := range raw {
		if r == '\\' || r < 0x20 || r == 0x7f || unicode.IsControl(r) {
			return "/"
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "/"
	}
	if parsed.Scheme != "" || parsed.Host != "" || parsed.Opaque != "" || parsed.User != nil {
		return "/"
	}
	if !strings.HasPrefix(parsed.Path, "/") || strings.HasPrefix(parsed.Path, "//") {
		return "/"
	}
	return raw
}
