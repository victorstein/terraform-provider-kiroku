package fake

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

func init() { registrars = append(registrars, (*Server).registerAlertRules) }

// A default rule's key is its kind, so these are both the kinds and the default keys.
var ruleKinds = []string{"issue_new", "issue_regressed", "fatal_event", "issue_spike", "monitor_failing", "monitor_recovered", "internal_alert"}

func (s *Server) registerAlertRules() {
	s.mux.HandleFunc("GET /v1/projects/{id}/alert-rules/{key}", s.getAlertRule)
	s.mux.HandleFunc("PUT /v1/projects/{id}/alert-rules/{key}", s.putAlertRule)
	s.mux.HandleFunc("DELETE /v1/projects/{id}/alert-rules/{key}", s.deleteAlertRule)
}

const noSuchRule = "no such alert rule in this project"

func (s *Server) getAlertRule(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil {
		return
	}
	rule, ok := p.Rules[r.PathValue("key")]
	if !ok {
		writeError(w, http.StatusNotFound, noSuchRule)
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

func (s *Server) putAlertRule(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil {
		return
	}
	var body struct {
		Kind            string          `json:"kind"`
		Enabled         *bool           `json:"enabled"`
		Environment     *string         `json:"environment"`
		ThrottleMinutes *int64          `json:"throttleMinutes"`
		Params          json.RawMessage `json:"params"`
	}
	if !decode(w, r, &body) {
		return
	}
	if fields := invalidRule(body.Kind, body.Environment, body.ThrottleMinutes, body.Params); fields != nil {
		writeFieldError(w, http.StatusBadRequest, "the request is not valid", fields)
		return
	}
	if !writable(w, p) {
		return
	}
	key := r.PathValue("key")
	if slices.Contains(ruleKinds, key) && body.Kind != key {
		writeFieldError(w, http.StatusBadRequest, "invalid kind", map[string]string{"kind": "must be " + key + ": a default rule's key is its kind"})
		return
	}
	if body.Kind == "internal_alert" && p.Slug != "kiroku" {
		writeFieldError(w, http.StatusBadRequest, "invalid kind", map[string]string{"kind": "internal_alert rules exist only on the kiroku project"})
		return
	}
	rule := client.AlertRule{Key: key, Kind: body.Kind, Enabled: true, Environment: body.Environment, ThrottleMinutes: *body.ThrottleMinutes, Params: json.RawMessage(`{}`)}
	if body.Enabled != nil {
		rule.Enabled = *body.Enabled
	}
	if body.Params != nil {
		rule.Params, _ = normalized(body.Params)
	}
	p.Rules[key] = rule
	writeJSON(w, http.StatusOK, rule)
}

func invalidRule(kind string, environment *string, throttleMinutes *int64, params json.RawMessage) map[string]string {
	if !slices.Contains(ruleKinds, kind) {
		return map[string]string{"kind": "is not a rule kind"}
	}
	if environment != nil && (*environment == "" || len(*environment) > 64 || strings.TrimSpace(*environment) != *environment) {
		return map[string]string{"environment": "must be 1 to 64 characters with no leading or trailing whitespace"}
	}
	if throttleMinutes == nil || *throttleMinutes < 0 || *throttleMinutes > 10080 {
		return map[string]string{"throttleMinutes": "must be 0 to 10080"}
	}
	if params == nil {
		params = json.RawMessage(`{}`)
	}
	if kind == "issue_spike" {
		var spike struct{ Count, WindowMinutes int64 }
		decoder := json.NewDecoder(bytes.NewReader(params))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&spike) != nil || spike.Count < 1 || spike.Count > 100000 || spike.WindowMinutes < 1 || spike.WindowMinutes > 1440 {
			return map[string]string{"params": "must be {count: 1 to 100000, windowMinutes: 1 to 1440}"}
		}
	} else if object, ok := normalized(params); !ok || string(object) != "{}" {
		return map[string]string{"params": "must be {}"}
	}
	return nil
}

func (s *Server) deleteAlertRule(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil || !writable(w, p) {
		return
	}
	key := r.PathValue("key")
	rule, ok := p.Rules[key]
	if !ok {
		writeError(w, http.StatusNotFound, noSuchRule)
		return
	}
	if slices.Contains(ruleKinds, key) {
		rule.Enabled = false
		p.Rules[key] = rule
	} else {
		delete(p.Rules, key)
	}
	w.WriteHeader(http.StatusNoContent)
}
