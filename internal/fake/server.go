// Package fake is an in-memory stand-in for kiroku's /v1 API, for provider tests.
//
// Each file registers its routes by appending to registrars from an init function, so a new
// resource's routes never need an edit here. Handlers run with the server's mutex held.
package fake

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

var registrars []func(*Server)

type Project struct {
	client.Project
	Keys         []client.ProjectKey
	Monitors     map[string]client.Monitor
	UptimeChecks map[string]client.UptimeCheck
	Rules        map[string]client.AlertRule
}

type Server struct {
	URL string

	srv      *httptest.Server
	mux      *http.ServeMux
	mu       sync.Mutex
	requests []request
	failures []failure
	nextID   int64
	projects map[int64]*Project
	// prefixAliases maps an upper-case short prefix a project gave up to that project's id.
	prefixAliases map[string]int64
}

type request struct {
	line string
	body string
}

type failure struct {
	status     int
	retryAfter string
}

func New(t *testing.T) *Server {
	s := &Server{mux: http.NewServeMux(), projects: map[int64]*Project{}}
	for _, register := range registrars {
		register(s)
	}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	s.URL = s.srv.URL
	t.Cleanup(s.Close)
	return s
}

func (s *Server) Close() { s.srv.Close() }

func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	lines := make([]string, len(s.requests))
	for i, r := range s.requests {
		lines[i] = r.line
	}
	return lines
}

// LastBody returns the body of the latest request whose "METHOD /path?query" equals line.
func (s *Server) LastBody(line string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.requests) - 1; i >= 0; i-- {
		if s.requests[i].line == line {
			return s.requests[i].body
		}
	}
	return ""
}

// FailNext answers the next request with status, before any route sees it.
func (s *Server) FailNext(status int, retryAfter string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = append(s.failures, failure{status, retryAfter})
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.requests = append(s.requests, request{r.Method + " " + r.URL.RequestURI(), string(body)})
	if len(s.failures) > 0 {
		f := s.failures[0]
		s.failures = s.failures[1:]
		if f.retryAfter != "" {
			w.Header().Set("Retry-After", f.retryAfter)
		}
		writeError(w, f.status, http.StatusText(f.status))
		return
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		writeError(w, http.StatusUnauthorized, "a valid bearer token is required")
		return
	}
	s.mux.ServeHTTP(w, r)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

var codeByStatus = map[int]string{
	400: "invalid_request", 401: "unauthenticated", 403: "forbidden", 404: "not_found",
	409: "conflict", 429: "rate_limited", 503: "unavailable",
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeFieldError(w, status, message, nil)
}

func writeFieldError(w http.ResponseWriter, status int, message string, fields map[string]string) {
	envelope := map[string]any{"code": codeByStatus[status], "message": message}
	if fields != nil {
		envelope["fields"] = fields
	}
	writeJSON(w, status, map[string]any{"error": envelope})
}

// decode is strict because every real /v1 body schema is.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "the request is not valid")
		return false
	}
	return true
}

// project resolves the {id} path value, answering 404 itself when there is no such project.
func (s *Server) project(w http.ResponseWriter, r *http.Request) *Project {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	p, ok := s.projects[id]
	if !ok {
		writeError(w, http.StatusNotFound, "no such project")
	}
	return p
}

// writable answers 409 itself when the project is archived, as every write to its data does.
func writable(w http.ResponseWriter, p *Project) bool {
	if p.ArchivedAt != nil {
		writeError(w, http.StatusConflict, "the project is archived")
		return false
	}
	return true
}

// writePage pages items as {data, nextCursor}; the cursor is an opaque offset.
func writePage[T any](w http.ResponseWriter, r *http.Request, items []T) {
	limit := 25
	if v := r.URL.Query().Get("limit"); v != "" {
		var err error
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > 100 {
			writeFieldError(w, http.StatusBadRequest, "the request is not valid", map[string]string{"limit": "must be 1 to 100"})
			return
		}
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
	offset = min(max(offset, 0), len(items))
	end := min(offset+limit, len(items))
	var next *string
	if end < len(items) {
		cursor := strconv.Itoa(end)
		next = &cursor
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": append([]T{}, items[offset:end]...), "nextCursor": next})
}
