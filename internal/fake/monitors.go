package fake

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"

	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

func init() { registrars = append(registrars, (*Server).registerMonitors) }

var monitorSlug = regexp.MustCompile(`^[a-z0-9_-]{1,50}$`)

func (s *Server) registerMonitors() {
	s.mux.HandleFunc("POST /v1/projects/{id}/monitors", s.createMonitor)
	s.mux.HandleFunc("GET /v1/projects/{id}/monitors/{slug}", s.getMonitor)
	s.mux.HandleFunc("PATCH /v1/projects/{id}/monitors/{slug}", s.updateMonitor)
	s.mux.HandleFunc("DELETE /v1/projects/{id}/monitors/{slug}", s.deleteMonitor)
}

// SeedMonitor stores m with the server's defaults filled in, as a create would.
func (s *Server) SeedMonitor(projectID int64, m client.Monitor) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.projects[projectID].Monitors[m.Slug] = withMonitorDefaults(m)
}

// Zero never passes the server's ranges, so here it stands for an omitted field.
func withMonitorDefaults(m client.Monitor) client.Monitor {
	if m.Name == "" {
		m.Name = m.Slug
	}
	if m.Timezone == "" {
		m.Timezone = "UTC"
	}
	if m.CheckinMarginMinutes == 0 {
		m.CheckinMarginMinutes = 1
	}
	if m.MaxRuntimeMinutes == 0 {
		m.MaxRuntimeMinutes = 30
	}
	if m.FailureThreshold == 0 {
		m.FailureThreshold = 1
	}
	if m.RecoveryThreshold == 0 {
		m.RecoveryThreshold = 1
	}
	return m
}

func validSchedule(schedule client.Schedule) bool {
	switch schedule.Type {
	case "crontab":
		return schedule.Crontab != "" && schedule.Value == 0 && schedule.Unit == ""
	case "interval":
		return schedule.Crontab == "" && schedule.Value > 0 && schedule.Unit != ""
	}
	return false
}

func (s *Server) createMonitor(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil {
		return
	}
	var m client.Monitor
	if !decode(w, r, &m) {
		return
	}
	if !monitorSlug.MatchString(m.Slug) {
		writeFieldError(w, http.StatusBadRequest, "the request is not valid", map[string]string{"slug": "must be 1 to 50 characters of a-z, 0-9, _ and -"})
		return
	}
	if !validSchedule(m.Schedule) {
		writeFieldError(w, http.StatusBadRequest, "invalid schedule", map[string]string{"schedule": "must be a crontab or an interval"})
		return
	}
	if !writable(w, p) {
		return
	}
	if _, exists := p.Monitors[m.Slug]; exists {
		writeError(w, http.StatusConflict, "a monitor with this slug already exists in this project")
		return
	}
	p.Monitors[m.Slug] = withMonitorDefaults(m)
	writeJSON(w, http.StatusCreated, p.Monitors[m.Slug])
}

func (s *Server) monitor(w http.ResponseWriter, r *http.Request, p *Project) (client.Monitor, bool) {
	m, ok := p.Monitors[r.PathValue("slug")]
	if !ok {
		writeError(w, http.StatusNotFound, "no such monitor in this project")
	}
	return m, ok
}

func (s *Server) getMonitor(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil {
		return
	}
	m, ok := s.monitor(w, r, p)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, struct {
		client.Monitor
		Environments   []any `json:"environments"`
		RecentCheckIns []any `json:"recentCheckIns"`
	}{m, []any{}, []any{}})
}

func (s *Server) updateMonitor(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil {
		return
	}
	body, _ := io.ReadAll(r.Body)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || len(fields) == 0 {
		writeError(w, http.StatusBadRequest, "the request is not valid")
		return
	}
	if _, ok := fields["slug"]; ok {
		writeFieldError(w, http.StatusBadRequest, "the request is not valid", map[string]string{"slug": "unrecognized key"})
		return
	}
	if !writable(w, p) {
		return
	}
	m, ok := s.monitor(w, r, p)
	if !ok {
		return
	}
	if _, ok := fields["schedule"]; ok {
		m.Schedule = client.Schedule{}
	}
	if err := json.Unmarshal(body, &m); err != nil || !validSchedule(m.Schedule) {
		writeFieldError(w, http.StatusBadRequest, "invalid schedule", map[string]string{"schedule": "must be a crontab or an interval"})
		return
	}
	p.Monitors[m.Slug] = m
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) deleteMonitor(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil || !writable(w, p) {
		return
	}
	m, ok := s.monitor(w, r, p)
	if !ok {
		return
	}
	delete(p.Monitors, m.Slug)
	w.WriteHeader(http.StatusNoContent)
}
