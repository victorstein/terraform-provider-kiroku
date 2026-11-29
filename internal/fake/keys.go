package fake

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

func init() { registrars = append(registrars, (*Server).registerKeys) }

func (s *Server) registerKeys() {
	s.mux.HandleFunc("GET /v1/projects/{id}/keys", s.listKeys)
	s.mux.HandleFunc("POST /v1/projects/{id}/keys", s.createKey)
	s.mux.HandleFunc("PATCH /v1/projects/{id}/keys/{key}", s.updateKey)
	s.mux.HandleFunc("DELETE /v1/projects/{id}/keys/{key}", s.deleteKey)
}

// SeedKeys adds n keys to the project and returns their public keys in creation order.
func (s *Server) SeedKeys(projectID int64, n int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, n)
	for i := range keys {
		keys[i] = s.addKey(s.projects[projectID], fmt.Sprintf("seed-%d", i)).PublicKey
	}
	return keys
}

func (s *Server) addKey(p *Project, label string) client.ProjectKey {
	raw := make([]byte, 16)
	rand.Read(raw)
	publicKey := hex.EncodeToString(raw)
	base, _ := url.Parse(s.URL)
	key := client.ProjectKey{
		PublicKey:      publicKey,
		Label:          label,
		Active:         true,
		QuotaOverrides: json.RawMessage(`{}`),
		DSN:            fmt.Sprintf("%s://%s@%s/%d", base.Scheme, publicKey, base.Host, p.ID),
	}
	p.Keys = append(p.Keys, key)
	return key
}

func (s *Server) listKeys(w http.ResponseWriter, r *http.Request) {
	if p := s.project(w, r); p != nil {
		writePage(w, r, p.Keys)
	}
}

func validLabel(w http.ResponseWriter, label string) (string, bool) {
	label = strings.TrimSpace(label)
	if label == "" || len(label) > 64 {
		writeFieldError(w, http.StatusBadRequest, "the request is not valid", map[string]string{"label": "must be 1 to 64 characters"})
		return "", false
	}
	return label, true
}

func (s *Server) createKey(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil {
		return
	}
	body := struct {
		Label string `json:"label"`
	}{Label: "default"}
	if !decode(w, r, &body) {
		return
	}
	label, ok := validLabel(w, body.Label)
	if !ok || !writable(w, p) {
		return
	}
	writeJSON(w, http.StatusCreated, s.addKey(p, label))
}

func keyIndex(w http.ResponseWriter, r *http.Request, p *Project) int {
	for i, key := range p.Keys {
		if key.PublicKey == r.PathValue("key") {
			return i
		}
	}
	writeError(w, http.StatusNotFound, "no such key in this project")
	return -1
}

func (s *Server) updateKey(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil {
		return
	}
	var body struct {
		Label          *string         `json:"label"`
		Active         *bool           `json:"active"`
		QuotaOverrides json.RawMessage `json:"quotaOverrides"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Label == nil && body.Active == nil && body.QuotaOverrides == nil {
		writeFieldError(w, http.StatusBadRequest, "the request is not valid", map[string]string{"body": "give label, active or quotaOverrides"})
		return
	}
	if !writable(w, p) {
		return
	}
	i := keyIndex(w, r, p)
	if i < 0 {
		return
	}
	key := p.Keys[i]
	if body.Label != nil {
		label, ok := validLabel(w, *body.Label)
		if !ok {
			return
		}
		key.Label = label
	}
	if body.Active != nil {
		key.Active = *body.Active
	}
	if body.QuotaOverrides != nil {
		overrides, ok := validQuotaOverrides(body.QuotaOverrides)
		if !ok {
			writeFieldError(w, http.StatusBadRequest, "the request is not valid", map[string]string{"quotaOverrides": "must map event, attachment, log_item, monitor or feedback to {fiveMinutes?, hour?}"})
			return
		}
		key.QuotaOverrides = overrides
	}
	p.Keys[i] = key
	writeJSON(w, http.StatusOK, key)
}

var quotaCategories = []string{"event", "attachment", "log_item", "monitor", "feedback"}

// validQuotaOverrides refuses what the real schema refuses: it is strict about categories and windows.
func validQuotaOverrides(raw json.RawMessage) (json.RawMessage, bool) {
	var overrides map[string]map[string]int64
	if err := json.Unmarshal(raw, &overrides); err != nil || overrides == nil {
		return nil, false
	}
	for category, windows := range overrides {
		if !slices.Contains(quotaCategories, category) {
			return nil, false
		}
		for window, limit := range windows {
			if (window != "fiveMinutes" && window != "hour") || limit < 1 {
				return nil, false
			}
		}
	}
	return normalized(raw)
}

func (s *Server) deleteKey(w http.ResponseWriter, r *http.Request) {
	p := s.project(w, r)
	if p == nil || !writable(w, p) {
		return
	}
	if i := keyIndex(w, r, p); i >= 0 {
		p.Keys = append(p.Keys[:i], p.Keys[i+1:]...)
		w.WriteHeader(http.StatusNoContent)
	}
}
