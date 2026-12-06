package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/agent-studio/studio/internal/types"
	"github.com/gorilla/websocket"
)

type apiError struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, apiError{Error: message, Code: code})
}

func writeServiceError(w http.ResponseWriter, err error) {
	var pathErr *unsafePathError
	switch {
	case errors.As(err, &pathErr):
		writeError(w, http.StatusBadRequest, "unsafe_path", err.Error())
	case errors.Is(err, os.ErrNotExist):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, errInvalidRequest):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
	}
}

var errInvalidRequest = errors.New("invalid request")

type unsafePathError struct{ message string }

func (e *unsafePathError) Error() string { return e.message }

func unsafePath(format string, args ...any) error {
	return &unsafePathError{message: fmt.Sprintf(format, args...)}
}

func requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/files/") {
			log.Printf("%s %s", r.Method, r.URL.RequestURI())
		}
		next.ServeHTTP(w, r)
	})
}

func decodeJSON(r *http.Request, target any) error {
	if r.Body == nil {
		return errInvalidRequest
	}
	decoder := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<20))
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("%w: %v", errInvalidRequest, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("%w: body must contain one JSON value", errInvalidRequest)
		}
		return fmt.Errorf("%w: %v", errInvalidRequest, err)
	}
	return nil
}

func (s *Server) websocket(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 4096,
		CheckOrigin: func(r *http.Request) bool {
			origin := r.Header.Get("Origin")
			if origin == "" {
				return true
			}
			parsed, err := url.Parse(origin)
			if err != nil {
				return false
			}
			host := parsed.Hostname()
			return host == "localhost" || host == "127.0.0.1" || host == "::1" || host == r.Host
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
		_ = conn.Close()
	}()
	go client.writeLoop()
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

func marshalEvent(event types.Event) ([]byte, error) {
	return json.Marshal(event)
}
