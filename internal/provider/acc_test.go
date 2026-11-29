package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

// The provider reads KIROKU_URL and KIROKU_TOKEN itself, so no token ever lands in a config file on disk.
const accProviderConfig = `
terraform {
  required_providers {
    kiroku = { source = "victorstein/kiroku" }
  }
}

provider "kiroku" {}
`

func accClient(t *testing.T) *client.Client {
	t.Helper()
	if os.Getenv("TF_ACC") == "" || os.Getenv("KIROKU_URL") == "" || os.Getenv("KIROKU_TOKEN") == "" {
		t.Skip("set TF_ACC, KIROKU_URL and KIROKU_TOKEN to run acceptance tests")
	}
	return client.New(os.Getenv("KIROKU_URL"), os.Getenv("KIROKU_TOKEN"), "terraform-provider-kiroku/acc", nil)
}

func accSlug() string {
	return "acc-" + acctest.RandStringFromCharSet(6, "0123456789abcdef")
}

func projectArchived(c *client.Client, slug string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		projects, err := c.ListProjects(context.Background(), true)
		if err != nil {
			return err
		}
		for _, p := range projects {
			if p.Slug == slug {
				if p.ArchivedAt == nil {
					return fmt.Errorf("project %s (%d) is not archived", slug, p.ID)
				}
				return nil
			}
		}
		return fmt.Errorf("project %s not found", slug)
	}
}

func childImportID(address, attribute string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		attrs := s.RootModule().Resources[address].Primary.Attributes
		return attrs["project_id"] + "/" + attrs[attribute], nil
	}
}

func importStep(address, identifier string) resource.TestStep {
	step := resource.TestStep{ResourceName: address, ImportState: true, ImportStateVerify: true}
	if identifier != "id" {
		step.ImportStateIdFunc = childImportID(address, identifier)
		step.ImportStateVerifyIdentifierAttribute = identifier
	}
	return step
}

func fullFlowConfig(slug, settings, label, schedule string, throttle, spikeCount int) string {
	return accProviderConfig + fmt.Sprintf(`
resource "kiroku_project" "p" {
  slug     = %q
  settings = %s
}

resource "kiroku_project_key" "k" {
  project_id = kiroku_project.p.id
  label      = %q
}

resource "kiroku_monitor" "m" {
  project_id = kiroku_project.p.id
  slug       = "nightly"
  schedule   = %s
}

resource "kiroku_alert_rule" "issue_new" {
  project_id       = kiroku_project.p.id
  key              = "issue_new"
  kind             = "issue_new"
  throttle_minutes = %d
}

resource "kiroku_alert_rule" "spike" {
  project_id       = kiroku_project.p.id
  key              = "acc-spike"
  kind             = "issue_spike"
  throttle_minutes = 15
  spike = {
    count          = %d
    window_minutes = 10
  }
}
`, slug, settings, label, schedule, throttle, spikeCount)
}

func TestAccFullFlow(t *testing.T) {
	c := accClient(t)
	slug := accSlug()
	interval := `{ interval = { value = 2, unit = "hour" } }`
	updated := fullFlowConfig(slug, `jsonencode({ scrub = true })`, "acc-renamed", `{ interval = { value = 3, unit = "day" } }`, 15, 25)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		CheckDestroy:             projectArchived(c, slug),
		Steps: []resource.TestStep{
			{
				Config: fullFlowConfig(slug, `"{}"`, "acc", interval, 30, 20),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kiroku_project.p", "slug", slug),
					resource.TestMatchResourceAttr("kiroku_project_key.k", "public_key", regexp.MustCompile(`^[0-9a-f]{32}$`)),
					resource.TestCheckResourceAttr("kiroku_monitor.m", "name", "nightly"),
					resource.TestCheckResourceAttr("kiroku_alert_rule.issue_new", "throttle_minutes", "30"),
				),
			},
			{
				Config: updated,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kiroku_project_key.k", "label", "acc-renamed"),
					resource.TestCheckResourceAttr("kiroku_monitor.m", "schedule.interval.unit", "day"),
					resource.TestCheckResourceAttr("kiroku_alert_rule.spike", "spike.count", "25"),
				),
			},
			importStep("kiroku_project.p", "id"),
			importStep("kiroku_project_key.k", "public_key"),
			importStep("kiroku_monitor.m", "slug"),
			importStep("kiroku_alert_rule.issue_new", "key"),
			importStep("kiroku_alert_rule.spike", "key"),
			{
				Config: fullFlowConfig(slug, `jsonencode({ scrub = true })`, "acc-renamed", `{ crontab = "0 0 1 1 *" }`, 15, 25),
				Check:  resource.TestCheckResourceAttr("kiroku_monitor.m", "schedule.crontab", "0 0 1 1 *"),
			},
			importStep("kiroku_monitor.m", "slug"),
		},
	})
}

func TestAccPlanKey(t *testing.T) {
	c := accClient(t)
	planToken := os.Getenv("KIROKU_PLAN_TOKEN")
	if planToken == "" {
		t.Skip("set KIROKU_PLAN_TOKEN to run the plan-key check")
	}
	slug := accSlug()
	project, err := c.CreateProject(context.Background(), slug, json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := c.ArchiveProject(context.Background(), project.ID); err != nil {
			t.Errorf("archiving %s: %v", slug, err)
		}
	})
	t.Setenv("KIROKU_TOKEN", planToken)

	projectBlock := func(settings string) string {
		return fmt.Sprintf(`
import {
  to = kiroku_project.p
  id = "%d"
}

resource "kiroku_project" "p" {
  slug     = %q
  settings = %s
}
`, project.ID, slug, settings)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: accProviderConfig + projectBlock(`"{}"`)},
			{Config: accProviderConfig + projectBlock(`"{}"`), PlanOnly: true},
			{
				Config:      accProviderConfig + projectBlock(`jsonencode({ scrub = true })`),
				ExpectError: regexp.MustCompile(`PATCH /v1/projects/\d+: 403`),
			},
			// The plan key cannot archive, so the project leaves state without a destroy; Cleanup archives it.
			{Config: accProviderConfig + `removed { from = kiroku_project.p }`},
		},
	})
}

func TestAccAdoptExisting(t *testing.T) {
	c := accClient(t)
	ctx := context.Background()
	slug := accSlug()
	project, err := c.CreateProject(ctx, slug, json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	key, err := c.CreateKey(ctx, project.ID, "default")
	if err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(project.ID, 10)

	config := accProviderConfig + fmt.Sprintf(`
import {
  to = kiroku_project.p
  id = %q
}

import {
  to = kiroku_project_key.k
  id = "%s/%s"
}

resource "kiroku_project" "p" {
  slug = %q
}

resource "kiroku_project_key" "k" {
  project_id = kiroku_project.p.id
}

resource "kiroku_alert_rule" "issue_new" {
  project_id       = kiroku_project.p.id
  key              = "issue_new"
  kind             = "issue_new"
  throttle_minutes = 30
}

resource "kiroku_alert_rule" "issue_regressed" {
  project_id       = kiroku_project.p.id
  key              = "issue_regressed"
  kind             = "issue_regressed"
  throttle_minutes = 30
}

resource "kiroku_alert_rule" "fatal_event" {
  project_id       = kiroku_project.p.id
  key              = "fatal_event"
  kind             = "fatal_event"
  throttle_minutes = 5
}
`, id, id, key.PublicKey, slug)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		CheckDestroy:             projectArchived(c, slug),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kiroku_project.p", "id", id),
					resource.TestCheckResourceAttr("kiroku_project_key.k", "public_key", key.PublicKey),
					resource.TestCheckResourceAttr("kiroku_project_key.k", "dsn", key.DSN),
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
}

func uptimeCheckAccConfig(slug, settings string) string {
	return accProviderConfig + fmt.Sprintf(`
resource "kiroku_project" "p" {
  slug = %q
}

resource "kiroku_uptime_check" "u" {
  project_id = kiroku_project.p.id
  slug       = "example"
  url        = "https://example.com/"
%s
}
`, slug, settings)
}

// Probes run against the real example.com, so the checks look only at configuration, never at probe results.
func TestAccUptimeCheck(t *testing.T) {
	c := accClient(t)
	slug := accSlug()
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		CheckDestroy:             projectArchived(c, slug),
		Steps: []resource.TestStep{
			{
				Config: uptimeCheckAccConfig(slug, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "name", "example"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "url", "https://example.com/"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "method", "GET"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "expected_status", "200"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "timeout_ms", "10000"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "interval_seconds", "300"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "failure_threshold", "3"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "recovery_threshold", "1"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "environment", "production"),
					resource.TestCheckNoResourceAttr("kiroku_uptime_check.u", "json_field"),
				),
			},
			{Config: uptimeCheckAccConfig(slug, ""), PlanOnly: true},
			{
				Config: uptimeCheckAccConfig(slug, "  interval_seconds = 61\n  json_field = \"data.ok\""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "interval_seconds", "61"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "json_field", "data.ok"),
				),
			},
			importStep("kiroku_uptime_check.u", "slug"),
			{
				Config: uptimeCheckAccConfig(slug, "  interval_seconds = 61\n  method = \"HEAD\""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "method", "HEAD"),
					resource.TestCheckNoResourceAttr("kiroku_uptime_check.u", "json_field"),
				),
			},
			{Config: uptimeCheckAccConfig(slug, "  interval_seconds = 61\n  method = \"HEAD\""), PlanOnly: true},
			{
				Config: uptimeCheckAccConfig(slug, "  interval_seconds = 61\n  environment = \"staging\""),
				Check:  resource.TestCheckResourceAttr("kiroku_uptime_check.u", "environment", "staging"),
			},
		},
	})
}
