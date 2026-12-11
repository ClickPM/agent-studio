package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/blobstore"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/artifact-studio/studio/internal/versioning"
	"github.com/gorilla/websocket"
)

// DefaultMaxRequestBytes is the default JSON request body ceiling (64 MiB, §5.3).
const DefaultMaxRequestBytes int64 = 64 << 20

type apiError struct {
	Error   string `json:"error"`
	Code    string `json:"code,omitempty"`
	Details any    `json:"details,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, apiError{Error: message, Code: code})
}

func writeErrorWithDetails(w http.ResponseWriter, status int, code, message string, details any) {
	writeJSON(w, status, apiError{Error: message, Code: code, Details: details})
}

func writeServiceError(w http.ResponseWriter, err error) {
	var pathErr *versioning.UnsafePathError
	var conflictErr *versioning.ConflictError
	var blobErr *versioning.BlobMissingError
	var pathNotFoundErr *versioning.PathNotFoundError
	var tooLargeErr *versioning.TooLargeError
	var invalidErr *versioning.InvalidRequestError
	var maxBytesErr *http.MaxBytesError

	switch {
	case errors.Is(err, auth.ErrUnauthorized):
		writeUnauthorized(w, err.Error())
	case errors.Is(err, auth.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", err.Error())
	case errors.Is(err, auth.ErrTokenConflict), errors.Is(err, store.ErrProjectConflict):
		writeError(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, auth.ErrInvalidTokenName), errors.Is(err, auth.ErrInvalidRole), errors.Is(err, auth.ErrInvalidLoginCode),
		errors.Is(err, store.ErrInvalidProjectSlug), errors.Is(err, blobstore.ErrHashMismatch), errors.Is(err, blobstore.ErrInvalidHash):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.As(err, &pathErr):
		writeError(w, http.StatusBadRequest, "unsafe_path", err.Error())
	case errors.As(err, &conflictErr):
		writeErrorWithDetails(w, http.StatusConflict, "version_conflict", err.Error(), map[string]any{"currentVersion": conflictErr.Current})
	case errors.As(err, &blobErr):
		writeError(w, http.StatusUnprocessableEntity, "blob_missing", err.Error())
	case errors.As(err, &pathNotFoundErr):
		writeError(w, http.StatusUnprocessableEntity, "path_not_found", err.Error())
	case errors.As(err, &tooLargeErr), errors.Is(err, blobstore.ErrTooLarge), errors.As(err, &maxBytesErr):
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", err.Error())
	case errors.As(err, &invalidErr), errors.Is(err, store.ErrInvalidDataPath), errors.Is(err, errInvalidRequest):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, os.ErrNotExist):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
	}
}

var errInvalidRequest = errors.New("invalid request")

// versioningPrincipal converts the authenticated principal in r.Context() into
// a versioning.Principal. If no authenticated principal is present, it returns
// an empty Principal (which versioning.Commit rejects) and never falls back to
// an anonymous identity.
func versioningPrincipal(r *http.Request, mcpSessionID string) versioning.Principal {
	if r == nil {
		return versioning.Principal{}
	}
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		return versioning.Principal{}
	}
	if mcpSessionID == "" {
		mcpSessionID = p.MCPSessionID
	}
	return versioning.Principal{
		TokenName:    p.TokenName,
		Actor:        p.Actor,
		AgentLabel:   p.AgentLabel,
		MCPSessionID: mcpSessionID,
	}
}

func requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			log.Printf("%s %s", r.Method, loggableRequestURI(r))
		}
		next.ServeHTTP(w, r)
	})
}

// sharePathPrefix and publicShareURLPrefix start routes whose next path
// segment is a bearer share token that must never appear in logs.
const (
	sharePathPrefix      = "/api/share/"
	publicShareURLPrefix = "/s/"
)

// loggableRequestURI is the request URI with any share token replaced, so that
// anyone who can read the daemon log cannot open the shared artifact.
func loggableRequestURI(r *http.Request) string {
	uri := r.URL.RequestURI()
	for _, prefix := range []string{sharePathPrefix, publicShareURLPrefix} {
		if !strings.HasPrefix(uri, prefix) {
			continue
		}
		rest := uri[len(prefix):]
		end := strings.IndexAny(rest, "/?")
		if end < 0 {
			end = len(rest)
		}
		return prefix + "[redacted]" + rest[end:]
	}
	return uri
}

func (s *Server) recordActivity(ctx context.Context, input store.ActivityInput) {
	if err := s.store.RecordActivity(ctx, input); err != nil {
		log.Printf("daemon: record activity %q (project=%s artifact=%s): %v", input.Action, input.ProjectID, input.ArtifactID, err)
	}
}

func (s *Server) decodeJSON(r *http.Request, target any) error {
	limit := s.maxRequestBytes
	if limit <= 0 {
		limit = DefaultMaxRequestBytes
	}
	return decodeJSONWithLimit(r, target, limit)
}

func decodeJSONWithLimit(r *http.Request, target any, limit int64) error {
	if r.Body == nil {
		return errInvalidRequest
	}
	decoder := json.NewDecoder(http.MaxBytesReader(nil, r.Body, limit))
	if err := decoder.Decode(target); err != nil {
		return formatJSONDecodeError(err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("%w: body must contain one JSON value", errInvalidRequest)
		}
		return formatJSONDecodeError(err)
	}
	return nil
}

func formatJSONDecodeError(err error) error {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return err
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		expected := expectedJSONType(typeErr.Type)
		if typeErr.Field != "" {
			return fmt.Errorf("%w: field %q must be %s", errInvalidRequest, typeErr.Field, expected)
		}
		if expected == "object" {
			return fmt.Errorf("%w: request body must be object", errInvalidRequest)
		}
		return fmt.Errorf("%w: expected %s", errInvalidRequest, expected)
	}
	var synErr *json.SyntaxError
	if errors.As(err, &synErr) {
		return fmt.Errorf("%w: invalid JSON at offset %d", errInvalidRequest, synErr.Offset)
	}
	if errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: request body must not be empty", errInvalidRequest)
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("%w: unexpected end of JSON input", errInvalidRequest)
	}
	return fmt.Errorf("%w: malformed JSON body", errInvalidRequest)
}

func expectedJSONType(t reflect.Type) string {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil {
		return "valid JSON"
	}
	if t == reflect.TypeOf(time.Time{}) {
		return "string"
	}
	switch t.Kind() {
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return "integer"
	case reflect.Float32, reflect.Float64:
		return "number"
	case reflect.String:
		return "string"
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return "string"
		}
		return "array"
	case reflect.Array:
		return "array"
	case reflect.Map, reflect.Struct:
		return "object"
	default:
		return "valid JSON"
	}
}

func (s *Server) websocket(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeUnauthorized(w, "authentication required")
		return
	}
	publicOrigin := s.PublicOrigin()
	origin := r.Header.Get("Origin")
	if origin != "" && origin != publicOrigin {
		writeError(w, http.StatusForbidden, "origin_forbidden", "origin forbidden")
		return
	}
	if principal.AuthMethod == auth.AuthMethodCookie {
		if origin != publicOrigin {
			writeError(w, http.StatusForbidden, "origin_forbidden", "cookie websocket requires matching Origin header")
			return
		}
		if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
			writeError(w, http.StatusForbidden, "origin_forbidden", "cross-site websocket forbidden")
			return
		}
	}

	upgrader := websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 4096,
		CheckOrigin: func(req *http.Request) bool {
			reqOrigin := req.Header.Get("Origin")
			if reqOrigin == "" {
				return principal.AuthMethod == auth.AuthMethodBearer
			}
			return reqOrigin == publicOrigin
		},
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	client := &eventClient{conn: conn, send: make(chan []byte, 64)}
	if !s.hub.Add(client) {
		_ = conn.Close()
		return
	}
	defer func() {
		s.hub.Remove(client)
		s.touchActivity()
		_ = conn.Close()
	}()
	go client.writeLoop()
	conn.SetReadLimit(64 << 10)
	for {
		msgType, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		s.touchActivity()
		if msgType == websocket.TextMessage {
			s.hub.HandleClientMessage(client, data)
		}
	}
}

func marshalEvent(event types.Event) ([]byte, error) {
	return json.Marshal(event)
}
