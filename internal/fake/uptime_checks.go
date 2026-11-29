package fake

import (
	"encoding/json"
	"net/http"

	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

func init() { registrars = append(registrars, (*Server).registerUptimeChecks) }

const jsonFieldNeedsGet = "needs method GET: a HEAD reply has no body"

func (s *Server) registerUptimeChecks() {
	s.mux.HandleFunc("POST /v1/projects/{id}/uptime-checks", s.createUptimeCheck)
	s.mux.HandleFunc("GET /v1/projects/{id}/uptime-checks/{slug}", s.getUptimeCheck)
	s.mux.HandleFunc("PATCH /v1/projects/{id}/uptime-checks/{slug}", s.updateUptimeCheck)
	s.mux.HandleFunc("DELETE /v1/projects/{id}/uptime-checks/{slug}", s.deleteUptimeCheck)
}

// SeedUptimeCheck stores u with the server's defaults filled in, as a create would.
func (s *Server) SeedUptimeCheck(projectID int64, u client.UptimeCheck) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.projects[projectID].UptimeChecks[u.Slug] = withUptimeCheckDefaults(u)
}

// Zero never passes the server's ranges, so here it stands for an omitted field.
func withUptimeCheckDefaults(u client.UptimeCheck) client.UptimeCheck {
	if u.Name == "" {
		u.Name = u.Slug
	}
	if u.Method == "" {
		u.Method = "GET"
	}
	if u.ExpectedStatus == 0 {
		u.ExpectedStatus = 200
	}
	if u.TimeoutMs == 0 {
		u.TimeoutMs = 10000
	}
	if u.IntervalSeconds == 0 {
		u.IntervalSeconds = 300
	}
	if u.FailureThreshold == 0 {
		u.FailureThreshold = 3
	}
	if u.RecoveryThreshold == 0 {
		u.RecoveryThreshold = 1
	}
	if u.Environment == "" {
		u.Environment = "production"
	}
	return u
}

func writeJSONFieldProblem(w http.ResponseWriter, u client.UptimeCheck) bool {
	refused := u.JSONField != nil && u.Method != "GET"
	if refused {
		writeFieldError(w, http.StatusBadRequest, "invalid jsonField", map[string]string{"jsonField": jsonFieldNeedsGet})
	}
	return refused
}

func (s *Server) createUptimeCheck(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil {
		return
	}
	var u client.UptimeCheck
	if !decode(w, r, &u) {
		return
	}
	if !monitorSlug.MatchString(u.Slug) {
		writeFieldError(w, http.StatusBadRequest, "invalid slug", map[string]string{"slug": "must be 1 to 50 characters of a-z, 0-9, _ and -"})
		return
	}
	u = withUptimeCheckDefaults(u)
	if writeJSONFieldProblem(w, u) || !writable(w, p) || slugTaken(w, p, u.Slug) {
		return
	}
	p.UptimeChecks[u.Slug] = u
	writeJSON(w, http.StatusCreated, uptimeCheckReply(u))
}

// uptimeCheckReply adds the probe state the real reply carries, which the provider must ignore.
func uptimeCheckReply(u client.UptimeCheck) any {
	return struct {
		client.UptimeCheck
		Status          string `json:"status"`
		IncidentIssueID string `json:"incidentIssueId"`
		LastResult      any    `json:"lastResult"`
		RecentResults   []any  `json:"recentResults"`
	}{u, "failing", "00000000-0000-0000-0000-000000000000", map[string]any{"ok": false}, []any{map[string]any{"ok": false}}}
}

func (s *Server) uptimeCheck(w http.ResponseWriter, r *http.Request, p *Project) (client.UptimeCheck, bool) {
	u, ok := p.UptimeChecks[r.PathValue("slug")]
	if !ok {
		writeError(w, http.StatusNotFound, "no such uptime check in this project")
	}
	return u, ok
}

func (s *Server) getUptimeCheck(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil {
		return
	}
	if u, ok := s.uptimeCheck(w, r, p); ok {
		writeJSON(w, http.StatusOK, uptimeCheckReply(u))
	}
}

// nullable tells a JSON null, which clears the field, from an absent field, which keeps it.
type nullable struct {
	set   bool
	value *string
}

func (n *nullable) UnmarshalJSON(raw []byte) error {
	n.set = true
	return json.Unmarshal(raw, &n.value)
}

// uptimeCheckChange has no slug or environment, so the strict decode refuses them as the real PATCH does.
type uptimeCheckChange struct {
	Name              *string  `json:"name"`
	URL               *string  `json:"url"`
	Method            *string  `json:"method"`
	ExpectedStatus    *int64   `json:"expectedStatus"`
	JSONField         nullable `json:"jsonField"`
	TimeoutMs         *int64   `json:"timeoutMs"`
	IntervalSeconds   *int64   `json:"intervalSeconds"`
	FailureThreshold  *int64   `json:"failureThreshold"`
	RecoveryThreshold *int64   `json:"recoveryThreshold"`
	Muted             *bool    `json:"muted"`
}

func (s *Server) updateUptimeCheck(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil {
		return
	}
	var change uptimeCheckChange
	if !decode(w, r, &change) {
		return
	}
	if change == (uptimeCheckChange{}) {
		writeFieldError(w, http.StatusBadRequest, "invalid body", map[string]string{"body": "give at least one setting to change"})
		return
	}
	if !writable(w, p) {
		return
	}
	u, ok := s.uptimeCheck(w, r, p)
	if !ok {
		return
	}
	assign(&u.Name, change.Name)
	assign(&u.URL, change.URL)
	assign(&u.Method, change.Method)
	assign(&u.ExpectedStatus, change.ExpectedStatus)
	if change.JSONField.set {
		u.JSONField = change.JSONField.value
	}
	assign(&u.TimeoutMs, change.TimeoutMs)
	assign(&u.IntervalSeconds, change.IntervalSeconds)
	assign(&u.FailureThreshold, change.FailureThreshold)
	assign(&u.RecoveryThreshold, change.RecoveryThreshold)
	assign(&u.Muted, change.Muted)
	if writeJSONFieldProblem(w, u) {
		return
	}
	p.UptimeChecks[u.Slug] = u
	writeJSON(w, http.StatusOK, uptimeCheckReply(u))
}

func (s *Server) deleteUptimeCheck(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil || !writable(w, p) {
		return
	}
	u, ok := s.uptimeCheck(w, r, p)
	if !ok {
		return
	}
	delete(p.UptimeChecks, u.Slug)
	w.WriteHeader(http.StatusNoContent)
}
