package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/victorstein/terraform-provider-kiroku/internal/client"
	"github.com/victorstein/terraform-provider-kiroku/internal/fake"
)

func projectConfig(srv *fake.Server, body string) string {
	return providerConfig(srv) + "resource \"kiroku_project\" \"p\" {\n" + body + "\n}\n"
}

func captureID(name, attribute string, into *int64) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("%s not in state", name)
		}
		id, err := strconv.ParseInt(rs.Primary.Attributes[attribute], 10, 64)
		*into = id
		return err
	}
}

func lastBody(srv *fake.Server, line, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := srv.LastBody(line); got != want {
			return fmt.Errorf("last %s body = %q, want %q", line, got, want)
		}
		return nil
	}
}

func TestProjectLifecycle(t *testing.T) {
	srv := fake.New(t)
	var id int64
	patch := func() string { return fmt.Sprintf("PATCH /v1/projects/%d", id) }
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config: projectConfig(srv, `slug = "app"`),
				Check: resource.ComposeTestCheckFunc(
					captureID("kiroku_project.p", "id", &id),
					resource.TestCheckResourceAttr("kiroku_project.p", "short_prefix", "APP"),
					resource.TestCheckResourceAttr("kiroku_project.p", "settings", "{}"),
				),
			},
			{
				Config: projectConfig(srv, `
  slug     = "app"
  settings = jsonencode({ scrub = true })`),
				Check: func(s *terraform.State) error {
					return lastBody(srv, patch(), `{"settings":{"scrub":true}}`)(s)
				},
			},
			{
				Config: projectConfig(srv, `
  slug         = "app"
  settings     = jsonencode({ scrub = true })
  short_prefix = "APX"`),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("kiroku_project.p", "short_prefix", "APX"),
					func(s *terraform.State) error { return lastBody(srv, patch(), `{"shortPrefix":"APX"}`)(s) },
				),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			requests := srv.Requests()
			if !slices.Contains(requests, fmt.Sprintf("POST /v1/projects/%d/archive", id)) {
				return fmt.Errorf("no archive in %v", requests)
			}
			if slices.ContainsFunc(requests, func(r string) bool { return strings.HasPrefix(r, "DELETE ") }) {
				return fmt.Errorf("destroy sent a DELETE: %v", requests)
			}
			return nil
		},
	})
}

func TestProjectSettingsKeyOrderNoDiff(t *testing.T) {
	srv := fake.New(t)
	config := projectConfig(srv, `
  slug     = "app"
  settings = "{ \"scrub\": true,  \"budgets\": { \"dayBytes\": 1000 } }"`)
	var id int64
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					captureID("kiroku_project.p", "id", &id),
					func(*terraform.State) error {
						project, err := client.New(srv.URL, "t", "ua", nil).GetProject(context.Background(), id)
						if err != nil || string(project.Settings) != `{"scrub":true,"budgets":{"dayBytes":1000}}` {
							return fmt.Errorf("server settings %s, %v", project.Settings, err)
						}
						return nil
					},
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestProjectShortPrefixLowercaseRefused(t *testing.T) {
	srv := fake.New(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config: projectConfig(srv, `
  slug         = "app"
  short_prefix = "app"`),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(regexp.QuoteMeta(`^[A-Z][A-Z0-9-]{1,15}$`)),
		}},
	})
}

func TestProjectImport(t *testing.T) {
	srv := fake.New(t)
	id := srv.SeedProject("tempura")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config:        projectConfig(srv, `slug = "tempura"`),
			ResourceName:  "kiroku_project.p",
			ImportState:   true,
			ImportStateId: strconv.FormatInt(id, 10),
			ImportStateCheck: func(states []*terraform.InstanceState) error {
				got := states[0].Attributes
				if got["slug"] != "tempura" || got["short_prefix"] != "TEMPURA" || got["settings"] != "{}" {
					return fmt.Errorf("imported %v", got)
				}
				return nil
			},
		}},
	})
}

func TestProjectCreateConflict(t *testing.T) {
	srv := fake.New(t)
	srv.SeedProject("app")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config:      projectConfig(srv, `slug = "app"`),
			ExpectError: regexp.MustCompile(`(?s)already\s+exists.*import`),
		}},
	})
}

func TestProjectArchivedCreateConflict(t *testing.T) {
	srv := fake.New(t)
	srv.ArchiveProject(srv.SeedProject("app"))
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config:      projectConfig(srv, `slug = "app"`),
			ExpectError: regexp.MustCompile(`(?s)archived.*unarchive`),
		}},
	})
}

func TestProjectArchivedOutsideIsGone(t *testing.T) {
	srv := fake.New(t)
	config := projectConfig(srv, `slug = "app"`)
	var id int64
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config, Check: captureID("kiroku_project.p", "id", &id)},
			{
				PreConfig:          func() { srv.ArchiveProject(id) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestProjectSlugChangeReplaces(t *testing.T) {
	srv := fake.New(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: projectConfig(srv, `slug = "a"`)},
			{
				Config: projectConfig(srv, `slug = "b"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("kiroku_project.p", plancheck.ResourceActionReplace),
				}},
			},
		},
	})
}

func TestProjectImportedSettingsNoDiff(t *testing.T) {
	srv := fake.New(t)
	id := srv.SeedProjectWithSettings("app", `{"scrub":true,"budgets":{"dayBytes":1000}}`)
	config := projectConfig(srv, `
  slug     = "app"
  settings = jsonencode({ budgets = { dayBytes = 1000 }, scrub = true })`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "kiroku_project.p",
				ImportState:        true,
				ImportStateId:      strconv.FormatInt(id, 10),
				ImportStatePersist: true,
			},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestProjectDerivedShortPrefixNoDiff(t *testing.T) {
	srv := fake.New(t)
	config := projectConfig(srv, `slug = "1app"`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config, Check: resource.TestCheckResourceAttr("kiroku_project.p", "short_prefix", "P1APP")},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestProjectShortPrefixHeldAfterReplace(t *testing.T) {
	srv := fake.New(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: projectConfig(srv, `
  slug         = "a"
  short_prefix = "APP"`)},
			{
				Config: projectConfig(srv, `
  slug         = "b"
  short_prefix = "APP"`),
				ExpectError: regexp.MustCompile(`(?s)APP.*held\s+by\s+another\s+project.*archived.*alias.*untaint`),
			},
		},
	})
}

func TestProjectKeptWhenTheURLAnswersAPlain404(t *testing.T) {
	srv := fake.New(t)
	config := projectConfig(srv, `slug = "app"`)
	wrongURL := strings.Replace(config, srv.URL, srv.URL+"/not-kiroku", 1)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				Config:      wrongURL,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`no\s+kiroku\s+error\s+body\);\s+check\s+the\s+provider\s+url`),
			},
			{Config: config, PlanOnly: true},
		},
	})
}
