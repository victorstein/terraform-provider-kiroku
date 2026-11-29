package fake

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

func init() { registrars = append(registrars, (*Server).registerProjects) }

var projectSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

func (s *Server) registerProjects() {
	s.mux.HandleFunc("GET /v1/projects", s.listProjects)
	s.mux.HandleFunc("POST /v1/projects", s.createProject)
	s.mux.HandleFunc("GET /v1/projects/{id}", s.getProject)
	s.mux.HandleFunc("PATCH /v1/projects/{id}", s.updateProject)
	s.mux.HandleFunc("POST /v1/projects/{id}/archive", s.archiveProject)
}

func (s *Server) SeedProject(slug string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addProject(slug, json.RawMessage(`{}`)).ID
}

func (s *Server) ArchiveProject(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	archivedAt := time.Now().UTC().Format(time.RFC3339)
	s.projects[id].ArchivedAt = &archivedAt
}

func (s *Server) DeleteProject(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.projects, id)
}

func (s *Server) addProject(slug string, settings json.RawMessage) *Project {
	s.nextID++
	p := &Project{
		Project: client.Project{
			ID:          s.nextID,
			Slug:        slug,
			ShortPrefix: strings.ToUpper(slug[:min(len(slug), 16)]),
			Settings:    settings,
		},
		Monitors: map[string]client.Monitor{},
		Rules:    defaultRules(),
	}
	s.projects[p.ID] = p
	return p
}

func defaultRules() map[string]client.AlertRule {
	rules := map[string]client.AlertRule{}
	for _, kind := range []string{"issue_new", "issue_regressed", "fatal_event", "issue_spike", "monitor_failing", "monitor_recovered"} {
		rules[kind] = client.AlertRule{Key: kind, Kind: kind, Enabled: true, ThrottleMinutes: 60, Params: json.RawMessage(`{}`)}
	}
	spike := rules["issue_spike"]
	spike.Params = json.RawMessage(`{"count":10,"windowMinutes":5}`)
	rules["issue_spike"] = spike
	recovered := rules["monitor_recovered"]
	recovered.ThrottleMinutes = 0
	rules["monitor_recovered"] = recovered
	return rules
}

// normalized re-marshals a JSON object so its keys come back sorted, as Postgres jsonb does not keep
// the client's order either.
func normalized(raw json.RawMessage) (json.RawMessage, bool) {
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return nil, false
	}
	out, _ := json.Marshal(object)
	return out, true
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	includeArchived := r.URL.Query().Get("archived") == "true"
	var projects []client.Project
	for _, p := range s.projects {
		if includeArchived || p.ArchivedAt == nil {
			projects = append(projects, p.Project)
		}
	}
	slices.SortFunc(projects, func(a, b client.Project) int { return int(a.ID - b.ID) })
	writePage(w, r, projects)
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Slug     string          `json:"slug"`
		Settings json.RawMessage `json:"settings"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !projectSlug.MatchString(body.Slug) {
		writeFieldError(w, http.StatusBadRequest, "the request is not valid", map[string]string{"slug": "must be lower-case letters, digits and dashes"})
		return
	}
	if body.Settings == nil {
		body.Settings = json.RawMessage(`{}`)
	}
	settings, ok := normalized(body.Settings)
	if !ok {
		writeFieldError(w, http.StatusBadRequest, "the request is not valid", map[string]string{"settings": "must be an object"})
		return
	}
	for _, p := range s.projects {
		if p.Slug == body.Slug {
			writeError(w, http.StatusConflict, "it already exists")
			return
		}
	}
	writeJSON(w, http.StatusCreated, s.addProject(body.Slug, settings).Project)
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
	if p := s.project(w, r); p != nil {
		writeJSON(w, http.StatusOK, p.Project)
	}
}

func (s *Server) updateProject(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil {
		return
	}
	var body struct {
		Settings    json.RawMessage `json:"settings"`
		ShortPrefix *string         `json:"shortPrefix"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Settings == nil && body.ShortPrefix == nil {
		writeFieldError(w, http.StatusBadRequest, "the request is not valid", map[string]string{"settings": "settings or shortPrefix is required"})
		return
	}
	if !writable(w, p) {
		return
	}
	if body.Settings != nil {
		settings, ok := normalized(body.Settings)
		if !ok {
			writeFieldError(w, http.StatusBadRequest, "the request is not valid", map[string]string{"settings": "must be an object"})
			return
		}
		p.Settings = settings
	}
	if body.ShortPrefix != nil {
		p.ShortPrefix = strings.ToUpper(*body.ShortPrefix)
	}
	writeJSON(w, http.StatusOK, p.Project)
}

func (s *Server) archiveProject(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil {
		return
	}
	if p.ArchivedAt != nil {
		writeError(w, http.StatusConflict, "the project is already archived")
		return
	}
	archivedAt := time.Now().UTC().Format(time.RFC3339)
	p.ArchivedAt = &archivedAt
	writeJSON(w, http.StatusOK, p.Project)
}
