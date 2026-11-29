package fake

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"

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
	var body struct {
		Kind            string          `json:"kind"`
		Enabled         *bool           `json:"enabled"`
		Environment     *string         `json:"environment"`
		ThrottleMinutes *int64          `json:"throttleMinutes"`
		Params          json.RawMessage `json:"params"`
	}
	// The real body is strict, so a stray field must fail here too.
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the request is not valid")
		return
	}
	if fields := invalidRule(body.Kind, body.ThrottleMinutes, body.Params); fields != nil {
		writeFieldError(w, http.StatusBadRequest, "the request is not valid", fields)
		return
	}
	p := s.project(w, r)
	if p == nil || !writable(w, p) {
		return
	}
	key := r.PathValue("key")
	if slices.Contains(ruleKinds, key) && body.Kind != key {
		writeFieldError(w, http.StatusBadRequest, "invalid kind", map[string]string{"kind": "must be " + key + ": a default rule's key is its kind"})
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

func invalidRule(kind string, throttleMinutes *int64, params json.RawMessage) map[string]string {
	if !slices.Contains(ruleKinds, kind) {
		return map[string]string{"kind": "is not a rule kind"}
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
		if decoder.Decode(&spike) != nil || spike.Count < 1 || spike.WindowMinutes < 1 {
			return map[string]string{"params": "must be {count, windowMinutes}"}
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
