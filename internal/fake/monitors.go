package fake

import (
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

func scheduleProblem(schedule client.Schedule) string {
	switch {
	case schedule.Type == "crontab" && schedule.Value == 0 && schedule.Unit == "":
		return crontabProblem(schedule.Crontab)
	case schedule.Type == "interval" && schedule.Crontab == "" && schedule.Value > 0 && schedule.Unit != "":
		return ""
	}
	return "must be a crontab or an interval"
}

func writeScheduleProblem(w http.ResponseWriter, schedule client.Schedule) bool {
	problem := scheduleProblem(schedule)
	if problem != "" {
		writeFieldError(w, http.StatusBadRequest, "invalid schedule", map[string]string{"schedule": problem})
	}
	return problem != ""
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
	if writeScheduleProblem(w, m.Schedule) {
		return
	}
	if !writable(w, p) {
		return
	}
	if slugTaken(w, p, m.Slug) {
		return
	}
	p.Monitors[m.Slug] = withMonitorDefaults(m)
	writeJSON(w, http.StatusCreated, p.Monitors[m.Slug])
}

// Cron monitors and uptime checks share one slug namespace per project.
func slugTaken(w http.ResponseWriter, p *Project, slug string) bool {
	_, cron := p.Monitors[slug]
	_, uptime := p.UptimeChecks[slug]
	if cron || uptime {
		writeError(w, http.StatusConflict, "a monitor with this slug already exists in this project")
	}
	return cron || uptime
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

// monitorChange has no slug, so the strict decode refuses one as the real PATCH does.
type monitorChange struct {
	Name                 *string          `json:"name"`
	Schedule             *client.Schedule `json:"schedule"`
	Timezone             *string          `json:"timezone"`
	CheckinMarginMinutes *int64           `json:"checkinMarginMinutes"`
	MaxRuntimeMinutes    *int64           `json:"maxRuntimeMinutes"`
	FailureThreshold     *int64           `json:"failureThreshold"`
	RecoveryThreshold    *int64           `json:"recoveryThreshold"`
	Muted                *bool            `json:"muted"`
}

func assign[T any](field *T, change *T) {
	if change != nil {
		*field = *change
	}
}

func (s *Server) updateMonitor(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil {
		return
	}
	var change monitorChange
	if !decode(w, r, &change) {
		return
	}
	if change == (monitorChange{}) {
		writeFieldError(w, http.StatusBadRequest, "the request is not valid", map[string]string{"body": "give at least one setting to change"})
		return
	}
	if !writable(w, p) {
		return
	}
	m, ok := s.monitor(w, r, p)
	if !ok {
		return
	}
	assign(&m.Name, change.Name)
	assign(&m.Schedule, change.Schedule)
	assign(&m.Timezone, change.Timezone)
	assign(&m.CheckinMarginMinutes, change.CheckinMarginMinutes)
	assign(&m.MaxRuntimeMinutes, change.MaxRuntimeMinutes)
	assign(&m.FailureThreshold, change.FailureThreshold)
	assign(&m.RecoveryThreshold, change.RecoveryThreshold)
	assign(&m.Muted, change.Muted)
	if writeScheduleProblem(w, m.Schedule) {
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
