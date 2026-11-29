package fake

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

func TestCrontabProblem(t *testing.T) {
	valid := []string{"0 0 1 1 *", "*/15 * * * *", "0 9-17 * * MON-fri", "5 4 * jan,Jul 7", "0 0 * * 0-7", "30 2/3 * * *"}
	for _, expression := range valid {
		if problem := crontabProblem(expression); problem != "" {
			t.Errorf("%q: %s", expression, problem)
		}
	}
	invalid := []string{"", "@daily", "0 0 1 1", " 0 0 1 1 *", "0 0 1 1 * *", "61 * * * *", "0 24 * * *", "0 0 0 * *", "0 0 * 13 *",
		"0 0 * * 8", "5-1 * * * *", "*/0 * * * *", "1/2/3 * * * *", "1-2-3 * * * *", "0 0 * * MONDAY", "MON * * * *",
		"99999999999999999999 * * * *", strings.Repeat("1", 101)}
	for _, expression := range invalid {
		if crontabProblem(expression) == "" {
			t.Errorf("%q was accepted", expression)
		}
	}
}

func status(err error) int {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status
	}
	return 0
}

func TestAlertRuleChecks(t *testing.T) {
	srv := New(t)
	c := client.New(srv.URL, "t", "ua", nil)
	ctx := context.Background()
	p := srv.SeedProject("tempura")
	internal := srv.SeedProject("kiroku")
	env := func(v string) *string { return &v }
	put := func(projectID int64, rule client.AlertRule) error {
		if rule.Key == "" {
			rule.Key = "custom"
		}
		_, err := c.PutAlertRule(ctx, projectID, rule)
		return err
	}
	cases := map[string]struct {
		projectID int64
		rule      client.AlertRule
		want      int
	}{
		"unknown project before a bad body":     {999, client.AlertRule{Kind: "nope"}, http.StatusNotFound},
		"spike count over the max":              {p, client.AlertRule{Kind: "issue_spike", Params: json.RawMessage(`{"count":100001,"windowMinutes":10}`)}, http.StatusBadRequest},
		"spike window over the max":             {p, client.AlertRule{Kind: "issue_spike", Params: json.RawMessage(`{"count":1,"windowMinutes":1441}`)}, http.StatusBadRequest},
		"empty environment":                     {p, client.AlertRule{Kind: "fatal_event", Environment: env("")}, http.StatusBadRequest},
		"long environment":                      {p, client.AlertRule{Kind: "fatal_event", Environment: env(strings.Repeat("e", 65))}, http.StatusBadRequest},
		"environment with nbsp":                 {p, client.AlertRule{Kind: "fatal_event", Environment: env("prod\u00a0")}, http.StatusBadRequest},
		"internal_alert off the kiroku project": {p, client.AlertRule{Kind: "internal_alert"}, http.StatusBadRequest},
		"internal_alert on the kiroku project":  {internal, client.AlertRule{Kind: "internal_alert"}, 0},
		"spike at the max":                      {p, client.AlertRule{Kind: "issue_spike", Params: json.RawMessage(`{"count":100000,"windowMinutes":1440}`)}, 0},
	}
	for name, tc := range cases {
		if got := status(put(tc.projectID, tc.rule)); got != tc.want {
			t.Errorf("%s: status %d, want %d", name, got, tc.want)
		}
	}
}

func TestMonitorPatchStrict(t *testing.T) {
	srv := New(t)
	p := srv.SeedProject("tempura")
	srv.SeedMonitor(p, client.Monitor{Slug: "m", Schedule: client.Schedule{Type: "crontab", Crontab: "0 0 * * *"}})
	patch := func(body string) int {
		req, _ := http.NewRequest(http.MethodPatch, srv.URL+"/v1/projects/1/monitors/m", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer t")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for body, want := range map[string]int{
		`{"bogus":1}`:  http.StatusBadRequest,
		`{"slug":"x"}`: http.StatusBadRequest,
		`{}`:           http.StatusBadRequest,
		`{"schedule":{"type":"crontab","crontab":"5-1 * * * *"}}`:  http.StatusBadRequest,
		`{"schedule":{"type":"interval","value":2,"unit":"hour"}}`: http.StatusOK,
		`{"muted":true}`: http.StatusOK,
	} {
		if got := patch(body); got != want {
			t.Errorf("PATCH %s: status %d, want %d", body, got, want)
		}
	}
	m := srv.projects[p].Monitors["m"]
	if m.Schedule != (client.Schedule{Type: "interval", Value: 2, Unit: "hour"}) || !m.Muted {
		t.Fatalf("stored %+v", m)
	}
}
