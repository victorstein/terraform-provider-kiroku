package fake

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

func init() { registrars = append(registrars, (*Server).registerProjects) }

var (
	projectSlug        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	shortPrefixPattern = regexp.MustCompile(`^[A-Z][A-Z0-9-]{1,15}$`)
	notPrefixChar      = regexp.MustCompile(`[^A-Z0-9-]`)
	settingsKeys       = []string{"quotas", "budgets", "retentionDays", "scrub"}
)

func (s *Server) registerProjects() {
	s.prefixAliases = map[string]int64{}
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

// SeedProjectWithSettings stores settings in jsonb key order, as the real server would return them.
func (s *Server) SeedProjectWithSettings(slug, settings string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored, ok := normalized(json.RawMessage(settings))
	if !ok {
		panic("fake: seeded settings are not a JSON object: " + settings)
	}
	return s.addProject(slug, stored).ID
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
			ShortPrefix: s.defaultShortPrefix(slug),
			Settings:    settings,
		},
		Monitors:     map[string]client.Monitor{},
		UptimeChecks: map[string]client.UptimeCheck{},
		Rules:        defaultRules(),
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

// defaultShortPrefix ports kiroku_default_short_prefix from migration 0004.
func (s *Server) defaultShortPrefix(slug string) string {
	base := notPrefixChar.ReplaceAllString(strings.ToUpper(slug), "-")
	if base == "" || base[0] < 'A' || base[0] > 'Z' {
		base = "P" + base
	}
	for attempt := 1; ; attempt++ {
		suffix := ""
		if attempt > 1 {
			suffix = fmt.Sprintf("-%d", attempt)
		}
		candidate := strings.TrimRight(base[:min(len(base), 16-len(suffix))], "-")
		if len(candidate) == 1 {
			candidate += "X"
		}
		candidate += suffix
		if !s.shortPrefixTaken(candidate, 0) {
			return candidate
		}
	}
}

// shortPrefixTaken ports kiroku_short_prefix_taken: archived projects and old aliases hold their prefixes too.
func (s *Server) shortPrefixTaken(prefix string, exceptProject int64) bool {
	for _, p := range s.projects {
		if p.ID != exceptProject && strings.ToUpper(p.ShortPrefix) == prefix {
			return true
		}
	}
	owner, aliased := s.prefixAliases[prefix]
	return aliased && owner != exceptProject
}

// normalized re-encodes a JSON object compactly with Postgres jsonb's key order (shorter keys first, then
// bytewise), so tests see the server's order rather than the client's.
func normalized(raw json.RawMessage) (json.RawMessage, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil || object == nil {
		return nil, false
	}
	var out bytes.Buffer
	writeJSONB(&out, object)
	return out.Bytes(), true
}

func writeJSONB(out *bytes.Buffer, v any) {
	switch v := v.(type) {
	case map[string]any:
		keys := slices.SortedFunc(maps.Keys(v), func(a, b string) int {
			return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
		})
		out.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			writeJSONB(out, key)
			out.WriteByte(':')
			writeJSONB(out, v[key])
		}
		out.WriteByte('}')
	case []any:
		out.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				out.WriteByte(',')
			}
			writeJSONB(out, item)
		}
		out.WriteByte(']')
	default:
		// JSON.stringify, which writes the api's replies, leaves <, > and & unescaped.
		encoder := json.NewEncoder(out)
		encoder.SetEscapeHTML(false)
		encoder.Encode(v)
		out.Truncate(out.Len() - 1)
	}
}

// projectSettings is normalized plus projectSettingsSchema's strict top level.
func projectSettings(w http.ResponseWriter, raw json.RawMessage) (json.RawMessage, bool) {
	settings, ok := normalized(raw)
	if !ok {
		writeFieldError(w, http.StatusBadRequest, "the request is not valid", map[string]string{"settings": "must be an object"})
		return nil, false
	}
	var object map[string]json.RawMessage
	json.Unmarshal(settings, &object)
	for key := range object {
		if !slices.Contains(settingsKeys, key) {
			writeFieldError(w, http.StatusBadRequest, "invalid settings", map[string]string{"settings": fmt.Sprintf("Unrecognized key: %q", key)})
			return nil, false
		}
	}
	return settings, true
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
	settings, ok := projectSettings(w, body.Settings)
	if !ok {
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
	var settings json.RawMessage
	if body.Settings != nil {
		var ok bool
		if settings, ok = projectSettings(w, body.Settings); !ok {
			return
		}
	}
	var shortPrefix string
	if body.ShortPrefix != nil {
		shortPrefix = strings.ToUpper(*body.ShortPrefix)
		if !shortPrefixPattern.MatchString(shortPrefix) {
			writeFieldError(w, http.StatusBadRequest, "invalid shortPrefix", map[string]string{"shortPrefix": "must be 2 to 16 letters, digits and dashes, starting with a letter"})
			return
		}
	}
	if !writable(w, p) {
		return
	}
	if shortPrefix != "" && shortPrefix != p.ShortPrefix {
		if s.shortPrefixTaken(shortPrefix, p.ID) {
			writeError(w, http.StatusConflict, fmt.Sprintf("the short prefix %s is taken", shortPrefix))
			return
		}
		if _, aliased := s.prefixAliases[p.ShortPrefix]; !aliased {
			s.prefixAliases[p.ShortPrefix] = p.ID
		}
		delete(s.prefixAliases, shortPrefix)
		p.ShortPrefix = shortPrefix
	}
	if settings != nil {
		p.Settings = settings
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
