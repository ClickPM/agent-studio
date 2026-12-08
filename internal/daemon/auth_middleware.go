package daemon

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/go-chi/chi/v5"
)

func writeUnauthorized(w http.ResponseWriter, message string) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeError(w, http.StatusUnauthorized, "unauthorized", message)
}

func isSafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

func (s *Server) sessionCookieName() string {
	if s.isPublicHTTPS() {
		return auth.CookieNameHTTPS
	}
	return auth.CookieNameHTTP
}

func (s *Server) setSessionCookie(w http.ResponseWriter, sessionID string) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.sessionCookieName(),
		Value:    sessionID,
		Path:     "/",
		MaxAge:   int(auth.SessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.isPublicHTTPS(),
		SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.sessionCookieName(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.isPublicHTTPS(),
		SameSite: http.SameSiteStrictMode,
	})
}

// enforceOriginHeader implements §4.3 rule 1: if Origin is present and does not
// equal the canonical public origin (including literal "null"), reject with 403.
func (s *Server) enforceOriginHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" {
			if origin != s.PublicOrigin() {
				writeError(w, http.StatusForbidden, "origin_forbidden", "origin forbidden")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// requireSameOriginWrite enforces exact public Origin and forbids cross-site
// Sec-Fetch-Site (used by POST /api/auth/session).
func (s *Server) requireSameOriginWrite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != s.PublicOrigin() {
			writeError(w, http.StatusForbidden, "origin_forbidden", "origin header must match public origin")
			return
		}
		if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
			writeError(w, http.StatusForbidden, "origin_forbidden", "cross-site request forbidden")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireAuth enforces §4.1 and §4.3 on authenticated app-router routes.
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && origin != s.PublicOrigin() {
			writeError(w, http.StatusForbidden, "origin_forbidden", "origin forbidden")
			return
		}

		var principal auth.Principal
		if authz := r.Header.Get("Authorization"); authz != "" {
			if len(authz) <= 7 || !strings.EqualFold(authz[:7], "Bearer ") {
				writeUnauthorized(w, "invalid authorization header")
				return
			}
			rawToken := strings.TrimSpace(authz[7:])
			p, err := s.auth.AuthenticateBearer(r.Context(), rawToken, r.Header.Get("X-Studio-Agent"))
			if err != nil {
				writeUnauthorized(w, "invalid bearer token")
				return
			}
			principal = p
		} else if cookie, err := r.Cookie(s.sessionCookieName()); err == nil {
			p, slid, err := s.auth.AuthenticateSession(r.Context(), cookie.Value)
			if err != nil {
				writeUnauthorized(w, "invalid or expired session")
				return
			}
			if slid {
				s.setSessionCookie(w, cookie.Value)
			}
			principal = p
		} else {
			writeUnauthorized(w, "authentication required")
			return
		}

		if principal.AuthMethod == auth.AuthMethodCookie && !isSafeMethod(r.Method) {
			if r.Header.Get("Origin") != s.PublicOrigin() {
				writeError(w, http.StatusForbidden, "origin_forbidden", "cookie write requires matching Origin header")
				return
			}
			if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
				writeError(w, http.StatusForbidden, "origin_forbidden", "cross-site cookie write forbidden")
				return
			}
		}

		next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), principal)))
	})
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, ok := auth.PrincipalFromContext(r.Context())
		if !ok {
			writeUnauthorized(w, "authentication required")
			return
		}
		if principal.Role != auth.RoleAdmin {
			writeError(w, http.StatusForbidden, "forbidden", "admin role required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) whoami(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeUnauthorized(w, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tokenName": principal.TokenName,
		"role":      principal.Role,
		"actor":     principal.Actor,
	})
}

func (s *Server) createLoginLink(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeUnauthorized(w, "authentication required")
		return
	}
	var body struct {
		Next string `json:"next"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := s.decodeJSON(r, &body); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	link, err := s.auth.CreateLoginLink(r.Context(), principal.TokenName, body.Next, s.PublicOrigin())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, link)
}

func (s *Server) authLogin(w http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	nextQuery := r.URL.Query().Get("next")
	res, err := s.auth.ExchangeLoginCode(r.Context(), code, nextQuery)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidLoginCode) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid or expired login code")
			return
		}
		writeServiceError(w, err)
		return
	}
	s.setSessionCookie(w, res.SessionID)
	w.Header().Set("Location", res.NextPath)
	w.WriteHeader(http.StatusSeeOther)
}

func (s *Server) createSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	res, err := s.auth.CreateSessionFromToken(r.Context(), body.Token)
	if err != nil {
		if errors.Is(err, auth.ErrUnauthorized) {
			writeUnauthorized(w, "invalid token")
			return
		}
		writeServiceError(w, err)
		return
	}
	s.setSessionCookie(w, res.SessionID)
	writeJSON(w, http.StatusOK, map[string]any{
		"tokenName": res.Principal.TokenName,
		"role":      res.Principal.Role,
		"actor":     res.Principal.Actor,
	})
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(s.sessionCookieName()); err == nil {
		if err := s.auth.DeleteSession(r.Context(), cookie.Value); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	s.clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	includeRevoked := r.URL.Query().Get("includeRevoked") == "1"
	tokens, err := s.auth.ListTokens(r.Context(), includeRevoked)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
		Role string `json:"role"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	created, err := s.auth.CreateToken(r.Context(), body.Name, body.Role)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) {
	var name string
	if strings.HasPrefix(r.URL.RawPath, "/api/tokens/") {
		escaped := strings.TrimPrefix(r.URL.RawPath, "/api/tokens/")
		decoded, err := url.PathUnescape(escaped)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid token name encoding")
			return
		}
		name = decoded
	} else {
		name = strings.TrimPrefix(r.URL.Path, "/api/tokens/")
	}
	name = strings.TrimSuffix(name, "/")
	if strings.TrimSpace(name) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "token name is required")
		return
	}
	if err := s.auth.RevokeToken(r.Context(), name); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("active token %q not found", name))
			return
		}
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true, "name": name})
}

func (s *Server) getContentURL(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	version := artifact.CurrentVersion
	if rawVer := strings.TrimSpace(r.URL.Query().Get("version")); rawVer != "" {
		parsed, err := strconv.Atoi(rawVer)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "version must be a positive integer")
			return
		}
		if _, err := s.store.LoadVersionMeta(r.Context(), artifact.ID, parsed); err != nil {
			writeServiceError(w, err)
			return
		}
		version = parsed
	}
	capToken, expiresAt := s.auth.SignContentCap(artifact.ID, auth.WorkbenchContentCapTTL)
	baseURL := fmt.Sprintf("%s/c/%s/%s/v%d/", s.ContentOrigin(), capToken, url.PathEscape(artifact.ID), version)
	writeJSON(w, http.StatusOK, map[string]any{
		"baseUrl":   baseURL,
		"version":   version,
		"expiresAt": expiresAt,
	})
}
