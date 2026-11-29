package provider

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/victorstein/terraform-provider-kiroku/internal/client"
	"github.com/victorstein/terraform-provider-kiroku/internal/fake"
)

func monitorConfig(srv *fake.Server, projectID int64, body string) string {
	return providerConfig(srv) + fmt.Sprintf("resource \"kiroku_monitor\" \"m\" {\n  project_id = %d\n%s\n}\n", projectID, body)
}

const crontabMonitor = `
  slug                   = "publish-update"
  schedule               = { crontab = "0 0 1 1 *" }
  checkin_margin_minutes = 1440`

func expectMonitorRequest(srv *fake.Server, line string) error {
	if requests := srv.Requests(); !slices.Contains(requests, line) {
		return fmt.Errorf("no %s in %v", line, requests)
	}
	return nil
}

func TestMonitorCrontabLifecycle(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	monitorPath := fmt.Sprintf("/v1/projects/%d/monitors/publish-update", p)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config: monitorConfig(srv, p, crontabMonitor),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("kiroku_monitor.m", "name", "publish-update"),
					resource.TestCheckResourceAttr("kiroku_monitor.m", "timezone", "UTC"),
					resource.TestCheckResourceAttr("kiroku_monitor.m", "max_runtime_minutes", "30"),
					resource.TestCheckResourceAttr("kiroku_monitor.m", "schedule.crontab", "0 0 1 1 *"),
					resource.TestCheckNoResourceAttr("kiroku_monitor.m", "schedule.interval"),
				),
			},
			{
				Config: monitorConfig(srv, p, crontabMonitor+"\n  muted = true"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("kiroku_monitor.m", "muted", "true"),
					lastBody(srv, "PATCH "+monitorPath,
						`{"name":"publish-update","schedule":{"type":"crontab","crontab":"0 0 1 1 *"},"timezone":"UTC","checkinMarginMinutes":1440,"maxRuntimeMinutes":30,"failureThreshold":1,"recoveryThreshold":1,"muted":true}`),
				),
			},
		},
		CheckDestroy: func(*terraform.State) error { return expectMonitorRequest(srv, "DELETE "+monitorPath) },
	})
}

func TestMonitorIntervalSchedule(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	config := monitorConfig(srv, p, `
  slug     = "nightly"
  schedule = { interval = { value = 2, unit = "hour" } }`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(*terraform.State) error {
					body := srv.LastBody(fmt.Sprintf("POST /v1/projects/%d/monitors", p))
					if !strings.Contains(body, `"schedule":{"type":"interval","value":2,"unit":"hour"}`) {
						return fmt.Errorf("POST body %s", body)
					}
					return nil
				},
			},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestMonitorScheduleExactlyOne(t *testing.T) {
	srv := fake.New(t)
	for name, schedule := range map[string]string{
		"both":    `{ crontab = "* * * * *", interval = { value = 1, unit = "day" } }`,
		"neither": `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testFactories,
				Steps: []resource.TestStep{{
					Config:      monitorConfig(srv, 1, `slug = "x"`+"\nschedule = "+schedule),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(`one \(and only one\) of`),
				}},
			})
		})
	}
}

func TestMonitorUnitValidated(t *testing.T) {
	srv := fake.New(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config: monitorConfig(srv, 1, `
  slug     = "x"
  schedule = { interval = { value = 1, unit = "second" } }`),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`value must be one of`),
		}},
	})
}

func TestMonitorSlugValidated(t *testing.T) {
	srv := fake.New(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config: monitorConfig(srv, 1, `
  slug     = "Bad Slug"
  schedule = { crontab = "* * * * *" }`),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`must be 1 to 50 characters`),
		}},
	})
}

func seedPublishUpdate(srv *fake.Server, p int64) {
	srv.SeedMonitor(p, client.Monitor{
		Slug:                 "publish-update",
		Schedule:             client.Schedule{Type: "crontab", Crontab: "0 0 1 1 *"},
		CheckinMarginMinutes: 1440,
	})
}

func TestMonitorImport(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	seedPublishUpdate(srv, p)
	config := monitorConfig(srv, p, crontabMonitor)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "kiroku_monitor.m",
				ImportState:        true,
				ImportStateId:      fmt.Sprintf("%d/publish-update", p),
				ImportStatePersist: true,
			},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestMonitorCreateConflict(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	seedPublishUpdate(srv, p)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config:      monitorConfig(srv, p, crontabMonitor),
			ExpectError: regexp.MustCompile(`(?s)already\s+exists.*import`),
		}},
	})
}

func TestMonitorGoneWithProject(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	config := monitorConfig(srv, p, crontabMonitor)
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

func TestMonitorDeleteOnArchivedProject(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	config := monitorConfig(srv, p, crontabMonitor)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{PreConfig: func() { srv.ArchiveProject(p) }, Config: config, PlanOnly: true},
		},
		CheckDestroy: func(*terraform.State) error {
			return expectMonitorRequest(srv, fmt.Sprintf("DELETE /v1/projects/%d/monitors/publish-update", p))
		},
	})
}
