package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/victorstein/terraform-provider-kiroku/internal/client"
	"github.com/victorstein/terraform-provider-kiroku/internal/fake"
)

func ruleConfig(srv *fake.Server, projectID int64, body string) string {
	return providerConfig(srv) + fmt.Sprintf("resource \"kiroku_alert_rule\" \"r\" {\n  project_id = %d\n%s\n}\n", projectID, body)
}

func serverRule(srv *fake.Server, projectID int64, key string) (*client.AlertRule, error) {
	return client.New(srv.URL, "t", "ua", nil).GetAlertRule(context.Background(), projectID, key)
}

func countRequests(srv *fake.Server, line string) int {
	n := 0
	for _, r := range srv.Requests() {
		if r == line {
			n++
		}
	}
	return n
}

func TestAlertRuleAdoptsDefault(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("app")
	config := ruleConfig(srv, p, `
  key              = "issue_new"
  kind             = "issue_new"
  throttle_minutes = 30`)
	put := fmt.Sprintf("PUT /v1/projects/%d/alert-rules/issue_new", p)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					lastBody(srv, put, `{"kind":"issue_new","enabled":true,"environment":null,"throttleMinutes":30,"params":{}}`),
					func(*terraform.State) error {
						if slices.ContainsFunc(srv.Requests(), func(r string) bool { return strings.HasPrefix(r, "POST ") }) {
							return fmt.Errorf("adopting sent a POST: %v", srv.Requests())
						}
						rule, err := serverRule(srv, p, "issue_new")
						if err != nil || rule.ThrottleMinutes != 30 {
							return fmt.Errorf("server rule %+v, %v", rule, err)
						}
						return nil
					},
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestAlertRuleCustomLifecycle(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("app")
	put := fmt.Sprintf("PUT /v1/projects/%d/alert-rules/prod-fatal", p)
	body := `
  key              = "prod-fatal"
  kind             = "fatal_event"
  environment      = "production"
  throttle_minutes = 5`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config: ruleConfig(srv, p, body),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("kiroku_alert_rule.r", "enabled", "true"),
					resource.TestCheckNoResourceAttr("kiroku_alert_rule.r", "spike"),
					lastBody(srv, put, `{"kind":"fatal_event","enabled":true,"environment":"production","throttleMinutes":5,"params":{}}`),
				),
			},
			{
				Config: ruleConfig(srv, p, body+"\n  enabled = false"),
				Check:  lastBody(srv, put, `{"kind":"fatal_event","enabled":false,"environment":"production","throttleMinutes":5,"params":{}}`),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if _, err := serverRule(srv, p, "prod-fatal"); !client.IsNotFound(err) {
				return fmt.Errorf("rule still on the server: %v", err)
			}
			return nil
		},
	})
}

func TestAlertRuleDefaultDestroyDisables(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("app")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config: ruleConfig(srv, p, `
  key              = "issue_new"
  kind             = "issue_new"
  throttle_minutes = 30`),
		}},
		CheckDestroy: func(*terraform.State) error {
			if countRequests(srv, fmt.Sprintf("DELETE /v1/projects/%d/alert-rules/issue_new", p)) != 1 {
				return fmt.Errorf("no DELETE in %v", srv.Requests())
			}
			rule, err := serverRule(srv, p, "issue_new")
			if err != nil || rule.Enabled {
				return fmt.Errorf("server rule %+v, %v", rule, err)
			}
			return nil
		},
	})
}

func TestAlertRuleSpike(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("app")
	config := ruleConfig(srv, p, `
  key              = "spikes"
  kind             = "issue_spike"
  throttle_minutes = 60
  spike            = { count = 20, window_minutes = 10 }`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: lastBody(srv, fmt.Sprintf("PUT /v1/projects/%d/alert-rules/spikes", p),
					`{"kind":"issue_spike","enabled":true,"environment":null,"throttleMinutes":60,"params":{"count":20,"windowMinutes":10}}`),
			},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestAlertRuleSpikeValidation(t *testing.T) {
	srv := fake.New(t)
	cases := map[string]struct{ body, want string }{
		"spike kind without spike": {`
  key              = "spikes"
  kind             = "issue_spike"
  throttle_minutes = 60`, `spike\s+is\s+required`},
		"spike on another kind": {`
  key              = "fatal"
  kind             = "fatal_event"
  throttle_minutes = 60
  spike            = { count = 20, window_minutes = 10 }`, `spike\s+is\s+only\s+for`},
		"default key with another kind": {`
  key              = "issue_new"
  kind             = "fatal_event"
  throttle_minutes = 60`, `must\s+equal\s+the\s+key`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testFactories,
				Steps: []resource.TestStep{{
					Config:      ruleConfig(srv, 1, c.body),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(c.want),
				}},
			})
		})
	}
}

func TestAlertRuleKindChangeReplaces(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("app")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: ruleConfig(srv, p, `
  key              = "custom"
  kind             = "fatal_event"
  throttle_minutes = 5`)},
			{
				Config: ruleConfig(srv, p, `
  key              = "custom"
  kind             = "issue_new"
  throttle_minutes = 5`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("kiroku_alert_rule.r", plancheck.ResourceActionReplace),
				}},
			},
		},
	})
}

func TestAlertRuleRetryAfterMidApply(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("app")
	put := fmt.Sprintf("PUT /v1/projects/%d/alert-rules/fatal_event", p)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			PreConfig: func() { srv.FailNext(429, "1") },
			Config: ruleConfig(srv, p, `
  key              = "fatal_event"
  kind             = "fatal_event"
  throttle_minutes = 5`),
			Check: func(*terraform.State) error {
				if n := countRequests(srv, put); n != 2 {
					return fmt.Errorf("%d PUTs, want the 429 and its retry: %v", n, srv.Requests())
				}
				return nil
			},
		}},
	})
}

func TestAlertRuleImport(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("app")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config: ruleConfig(srv, p, `
  key              = "issue_spike"
  kind             = "issue_spike"
  throttle_minutes = 60
  spike            = { count = 10, window_minutes = 5 }`),
			ResourceName:  "kiroku_alert_rule.r",
			ImportState:   true,
			ImportStateId: fmt.Sprintf("%d/issue_spike", p),
			ImportStateCheck: func(states []*terraform.InstanceState) error {
				got := states[0].Attributes
				if got["kind"] != "issue_spike" || got["spike.count"] != "10" || got["spike.window_minutes"] != "5" || got["throttle_minutes"] != "60" {
					return fmt.Errorf("imported %v", got)
				}
				return nil
			},
		}},
	})
}

func TestAlertRuleImportBadID(t *testing.T) {
	srv := fake.New(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config: ruleConfig(srv, 1, `
  key              = "issue_new"
  kind             = "issue_new"
  throttle_minutes = 60`),
			ResourceName:  "kiroku_alert_rule.r",
			ImportState:   true,
			ImportStateId: "abc",
			ExpectError:   regexp.MustCompile(`expected\s+<project_id>/<key>`),
		}},
	})
}

func TestAlertRuleGoneWithProject(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("app")
	config := ruleConfig(srv, p, `
  key              = "issue_new"
  kind             = "issue_new"
  throttle_minutes = 30`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:          func() { srv.DeleteProject(p) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestAlertRuleDeleteOnArchivedProject(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("app")
	config := ruleConfig(srv, p, `
  key              = "prod-fatal"
  kind             = "fatal_event"
  throttle_minutes = 5`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config},
			// The teardown destroy then runs against the archived project, so CheckDestroy sees its 409.
			{
				PreConfig: func() { srv.ArchiveProject(p) },
				Config:    config,
				PlanOnly:  true,
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if countRequests(srv, fmt.Sprintf("DELETE /v1/projects/%d/alert-rules/prod-fatal", p)) == 0 {
				return fmt.Errorf("no DELETE in %v", srv.Requests())
			}
			if _, err := serverRule(srv, p, "prod-fatal"); err != nil {
				return fmt.Errorf("archived project lost its rule: %v", err)
			}
			return nil
		},
	})
}
