package provider

import (
	"context"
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

func keyConfig(srv *fake.Server, projectID int64, body string) string {
	return providerConfig(srv) + fmt.Sprintf("resource \"kiroku_project_key\" \"k\" {\n  project_id = %d\n%s\n}\n", projectID, body)
}

func captureKey(into *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources["kiroku_project_key.k"]
		if !ok {
			return fmt.Errorf("kiroku_project_key.k not in state")
		}
		*into = rs.Primary.Attributes["public_key"]
		return nil
	}
}

func TestKeyLifecycle(t *testing.T) {
	srv := fake.New(t)
	project := srv.SeedProject("app")
	var publicKey string
	patch := func() string { return fmt.Sprintf("PATCH /v1/projects/%d/keys/%s", project, publicKey) }
	patched := func(want string) resource.TestCheckFunc {
		return func(s *terraform.State) error { return lastBody(srv, patch(), want)(s) }
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config: keyConfig(srv, project, ""),
				Check: resource.ComposeTestCheckFunc(
					captureKey(&publicKey),
					resource.TestCheckResourceAttr("kiroku_project_key.k", "label", "default"),
					resource.TestCheckResourceAttr("kiroku_project_key.k", "active", "true"),
					resource.TestCheckResourceAttr("kiroku_project_key.k", "quota_overrides", "{}"),
					resource.TestMatchResourceAttr("kiroku_project_key.k", "public_key", regexp.MustCompile(`^[0-9a-f]{32}$`)),
					resource.TestMatchResourceAttr("kiroku_project_key.k", "dsn", regexp.MustCompile(fmt.Sprintf(`^http://[0-9a-f]{32}@[^/]+/%d$`, project))),
				),
			},
			{Config: keyConfig(srv, project, `active = false`), Check: patched(`{"active":false}`)},
			{Config: keyConfig(srv, project, "active = false\nlabel = \"bar\""), Check: patched(`{"label":"bar"}`)},
			{
				Config: keyConfig(srv, project, "active = false\nlabel = \"bar\"\nquota_overrides = jsonencode({ event = { hour = 100 } })"),
				Check:  patched(`{"quotaOverrides":{"event":{"hour":100}}}`),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if !slices.Contains(srv.Requests(), "DELETE "+strings.TrimPrefix(patch(), "PATCH ")) {
				return fmt.Errorf("no DELETE in %v", srv.Requests())
			}
			return nil
		},
	})
}

func TestKeyCreateInactiveWithQuotas(t *testing.T) {
	srv := fake.New(t)
	project := srv.SeedProject("app")
	var publicKey string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config: keyConfig(srv, project, "active = false\nquota_overrides = jsonencode({ event = { hour = 5 } })"),
			Check: resource.ComposeTestCheckFunc(
				captureKey(&publicKey),
				resource.TestCheckResourceAttr("kiroku_project_key.k", "active", "false"),
				func(s *terraform.State) error {
					line := fmt.Sprintf("PATCH /v1/projects/%d/keys/%s", project, publicKey)
					return lastBody(srv, line, `{"active":false,"quotaOverrides":{"event":{"hour":5}}}`)(s)
				},
			),
		}},
	})
}

func TestKeyLabelWhitespaceRefused(t *testing.T) {
	srv := fake.New(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config:      keyConfig(srv, 1, `label = " bar"`),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`must not start or end with\s+whitespace`),
		}},
	})
}

func TestKeyImportSecondPage(t *testing.T) {
	srv := fake.New(t)
	project := srv.SeedProject("app")
	keys := srv.SeedKeys(project, 150)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config:        keyConfig(srv, project, ""),
			ResourceName:  "kiroku_project_key.k",
			ImportState:   true,
			ImportStateId: fmt.Sprintf("%d/%s", project, keys[140]),
			ImportStateCheck: func(states []*terraform.InstanceState) error {
				if got := states[0].Attributes["public_key"]; got != keys[140] {
					return fmt.Errorf("imported public_key %q, want %q", got, keys[140])
				}
				requests := srv.Requests()
				for _, page := range []string{"", "cursor=100&"} {
					line := fmt.Sprintf("GET /v1/projects/%d/keys?%slimit=100", project, page)
					if !slices.Contains(requests, line) {
						return fmt.Errorf("no %q in %v", line, requests)
					}
				}
				return nil
			},
		}},
	})
}

func TestKeyImportBadID(t *testing.T) {
	srv := fake.New(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config:        keyConfig(srv, 1, ""),
			ResourceName:  "kiroku_project_key.k",
			ImportState:   true,
			ImportStateId: "abc",
			ExpectError:   regexp.MustCompile(`expected\s+<project_id>/<public_key>`),
		}},
	})
}

func TestKeyGoneWithProject(t *testing.T) {
	srv := fake.New(t)
	project := srv.SeedProject("app")
	config := keyConfig(srv, project, "")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:          func() { srv.DeleteProject(project) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestKeyDeleteOnArchivedProject(t *testing.T) {
	srv := fake.New(t)
	project := srv.SeedProject("app")
	config := keyConfig(srv, project, "")
	var publicKey string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config, Check: captureKey(&publicKey)},
			{PreConfig: func() { srv.ArchiveProject(project) }, Config: config, PlanOnly: true},
		},
		CheckDestroy: func(*terraform.State) error {
			line := fmt.Sprintf("DELETE /v1/projects/%d/keys/%s", project, publicKey)
			if !slices.Contains(srv.Requests(), line) {
				return fmt.Errorf("no %q in %v", line, srv.Requests())
			}
			return nil
		},
	})
}

func TestKeyQuotaOverridesNoDiff(t *testing.T) {
	srv := fake.New(t)
	project := srv.SeedProject("app")
	config := keyConfig(srv, project, `quota_overrides = "{ \"log_item\": {\"hour\": 1},  \"event\": {\"hour\": 2} }"`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(*terraform.State) error {
					keys, err := client.New(srv.URL, "t", "ua", nil).ListKeys(context.Background(), project)
					if err != nil || len(keys) != 1 || string(keys[0].QuotaOverrides) != `{"event":{"hour":2},"log_item":{"hour":1}}` {
						return fmt.Errorf("server keys %+v, %v", keys, err)
					}
					return nil
				},
			},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestKeyUnknownQuotaCategoryRefused(t *testing.T) {
	srv := fake.New(t)
	project := srv.SeedProject("app")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config:      keyConfig(srv, project, `quota_overrides = jsonencode({ log = { hour = 1 } })`),
			ExpectError: regexp.MustCompile(`quotaOverrides:\s+must\s+map`),
		}},
	})
}

func TestKeyImportedQuotaOverridesNoDiff(t *testing.T) {
	srv := fake.New(t)
	project := srv.SeedProject("app")
	config := keyConfig(srv, project, `quota_overrides = jsonencode({ event = { fiveMinutes = 1, hour = 2 } })`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				Config:       config,
				ResourceName: "kiroku_project_key.k",
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return fmt.Sprintf("%d/%s", project, s.RootModule().Resources["kiroku_project_key.k"].Primary.Attributes["public_key"]), nil
				},
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "public_key",
			},
		},
	})
}
