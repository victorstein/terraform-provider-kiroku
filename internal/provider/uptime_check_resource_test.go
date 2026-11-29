package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/victorstein/terraform-provider-kiroku/internal/client"
	"github.com/victorstein/terraform-provider-kiroku/internal/fake"
)

func uptimeCheckConfig(srv *fake.Server, projectID int64, body string) string {
	return providerConfig(srv) + fmt.Sprintf("resource \"kiroku_uptime_check\" \"u\" {\n  project_id = %d\n%s\n}\n", projectID, body)
}

const feedCheck = `
  slug = "feed"
  url  = "https://example.com/feed.json"`

func TestUptimeCheckLifecycle(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	checkPath := fmt.Sprintf("/v1/projects/%d/uptime-checks/feed", p)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config: uptimeCheckConfig(srv, p, feedCheck),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "name", "feed"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "method", "GET"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "expected_status", "200"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "timeout_ms", "10000"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "interval_seconds", "300"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "failure_threshold", "3"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "recovery_threshold", "1"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "muted", "false"),
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "environment", "production"),
					resource.TestCheckNoResourceAttr("kiroku_uptime_check.u", "json_field"),
					lastBody(srv, fmt.Sprintf("POST /v1/projects/%d/uptime-checks", p),
						`{"slug":"feed","url":"https://example.com/feed.json","method":"GET","expectedStatus":200,"jsonField":null,"timeoutMs":10000,"intervalSeconds":300,"failureThreshold":3,"recoveryThreshold":1,"muted":false,"environment":"production"}`),
				),
			},
			{Config: uptimeCheckConfig(srv, p, feedCheck), PlanOnly: true},
			{
				Config: uptimeCheckConfig(srv, p, feedCheck+"\n  interval_seconds = 61\n  json_field = \"data.items\""),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("kiroku_uptime_check.u", "interval_seconds", "61"),
					lastBody(srv, "PATCH "+checkPath,
						`{"name":"feed","url":"https://example.com/feed.json","method":"GET","expectedStatus":200,"jsonField":"data.items","timeoutMs":10000,"intervalSeconds":61,"failureThreshold":3,"recoveryThreshold":1,"muted":false}`),
				),
			},
			{
				Config: uptimeCheckConfig(srv, p, feedCheck+"\n  interval_seconds = 61"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckNoResourceAttr("kiroku_uptime_check.u", "json_field"),
					func(*terraform.State) error {
						if body := srv.LastBody("PATCH " + checkPath); !strings.Contains(body, `"jsonField":null`) {
							return fmt.Errorf("PATCH body %s does not clear jsonField", body)
						}
						return nil
					},
				),
			},
		},
		CheckDestroy: func(*terraform.State) error { return expectMonitorRequest(srv, "DELETE "+checkPath) },
	})
}

func TestUptimeCheckImport(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	srv.SeedUptimeCheck(p, client.UptimeCheck{Slug: "feed", URL: "https://example.com/feed.json"})
	config := uptimeCheckConfig(srv, p, feedCheck)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "kiroku_uptime_check.u",
				ImportState:        true,
				ImportStateId:      fmt.Sprintf("%d/feed", p),
				ImportStatePersist: true,
			},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestUptimeCheckPlanTimeRefusals(t *testing.T) {
	srv := fake.New(t)
	cases := map[string]struct {
		body string
		want string
	}{
		"http":                {`url = "http://example.com/"`, `url must use https`},
		"not a url":           {`url = "example.com"`, `url must be a valid URL`},
		"bad port":            {`url = "https://example.com:99999/"`, `url must be a valid URL`},
		"too long":            {`url = "https://example.com/` + strings.Repeat("a", 2030) + `"`, `url must be at most 2048 characters`},
		"credentials":         {`url = "https://user:pw@example.com/"`, `url must not contain credentials`},
		"ipv4":                {`url = "https://93.184.216.34/"`, `url host must be a name, not an IP address`},
		"short ipv4":          {`url = "https://127.1/"`, `url host must be a name, not an IP address`},
		"ipv6":                {`url = "https://[::1]/"`, `url host must be a name, not an IP address`},
		"localhost":           {`url = "https://localhost/"`, `url host must be a public name`},
		"dotless":             {`url = "https://kiroku-postgres/"`, `url host must be a public name`},
		"trailing dot only":   {`url = "https://kiroku-postgres./"`, `url host must be a public name`},
		"swarm task":          {`url = "https://tasks.kiroku-api/"`, `url host must be a public name`},
		"local":               {`url = "https://printer.local/"`, `url host must be a public name`},
		"internal":            {`url = "https://api.INTERNAL/"`, `url host must be a public name`},
		"tailnet":             {`url = "https://casa.tail1234.ts.net/"`, `url host must be a public name`},
		"low port":            {`url = "https://example.com:80/"`, `url port must be 443 or 1024..65535`},
		"edge whitespace":     {`url = " https://example.com/"`, `must not start or end with whitespace`},
		"json_field and HEAD": {`url = "https://example.com/"` + "\n  method = \"HEAD\"\n  json_field = \"ok\"", `needs method GET`},
		"json_field shape":    {`url = "https://example.com/"` + "\n  json_field = \"a..b\"", `dot-separated segments`},
		"method":              {`url = "https://example.com/"` + "\n  method = \"POST\"", `value must be one of`},
		"expected_status":     {`url = "https://example.com/"` + "\n  expected_status = 600", `between 100 and 599`},
		"timeout_ms":          {`url = "https://example.com/"` + "\n  timeout_ms = 999", `between 1000 and 30000`},
		"interval low":        {`url = "https://example.com/"` + "\n  interval_seconds = 59", `between 60 and 3600`},
		"interval high":       {`url = "https://example.com/"` + "\n  interval_seconds = 3601", `between 60 and 3600`},
		"failure_threshold":   {`url = "https://example.com/"` + "\n  failure_threshold = 721", `between 1 and 720`},
		"recovery_threshold":  {`url = "https://example.com/"` + "\n  recovery_threshold = 0", `between 1 and 720`},
		"environment":         {`url = "https://example.com/"` + "\n  environment = \"\"", `length must be between 1 and 64`},
		"slug":                {`url = "https://example.com/"` + "\n  slug = \"Bad\"", `must be 1 to 50 characters`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			body := c.body
			if !strings.Contains(body, "slug") {
				body += "\n  slug = \"feed\""
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testFactories,
				Steps: []resource.TestStep{{
					Config:      uptimeCheckConfig(srv, 1, body),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(c.want), " ", `\s+`)),
				}},
			})
		})
	}
}

func TestUptimeCheckAcceptsPublicURLs(t *testing.T) {
	for _, url := range []string{"https://example.com/", "https://Example.COM:443/x?y=1", "https://status.example.com:8443/health", "https://example.com./", "https:example.com", "https:/example.com", "HTTPS://example.com:0443/", "https://example.com/100%", `https://example.com\\a b`} {
		if problem := uptimeURLProblem(url); problem != "" {
			t.Errorf("%s: %s", url, problem)
		}
	}
}

func TestUptimeCheckEnvironmentReplaces(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: uptimeCheckConfig(srv, p, feedCheck)},
			{
				Config: uptimeCheckConfig(srv, p, feedCheck+"\n  environment = \"staging\""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("kiroku_uptime_check.u", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.TestCheckResourceAttr("kiroku_uptime_check.u", "environment", "staging"),
			},
		},
	})
}

func TestUptimeCheckCreateConflict(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	srv.SeedUptimeCheck(p, client.UptimeCheck{Slug: "feed", URL: "https://example.com/"})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config:      uptimeCheckConfig(srv, p, feedCheck),
			ExpectError: regexp.MustCompile(`(?s)already\s+exists.*import`),
		}},
	})
}

func TestUptimeCheckSlugTakenByCronMonitor(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	srv.SeedMonitor(p, client.Monitor{Slug: "feed", Schedule: client.Schedule{Type: "crontab", Crontab: "* * * * *"}})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config:      uptimeCheckConfig(srv, p, feedCheck),
			ExpectError: regexp.MustCompile(`(?s)cron\s+monitor\s+or\s+uptime\s+check.*already\s+exists`),
		}},
	})
}

func TestUptimeCheckGoneWithProject(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	config := uptimeCheckConfig(srv, p, feedCheck)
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

func TestUptimeCheckDeleteOnArchivedProject(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	config := uptimeCheckConfig(srv, p, feedCheck)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{PreConfig: func() { srv.ArchiveProject(p) }, Config: config, PlanOnly: true},
		},
		CheckDestroy: func(*terraform.State) error {
			return expectMonitorRequest(srv, fmt.Sprintf("DELETE /v1/projects/%d/uptime-checks/feed", p))
		},
	})
}
