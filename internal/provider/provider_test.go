package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/victorstein/terraform-provider-kiroku/internal/fake"
)

var testFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"kiroku": providerserver.NewProtocol6WithError(New("test")()),
}

// terraform-plugin-testing adds required_providers to every step except an import, which then resolves hashicorp/kiroku.
func providerConfig(srv *fake.Server) string {
	return fmt.Sprintf(`
terraform {
  required_providers {
    kiroku = { source = "victorstein/kiroku" }
  }
}

provider "kiroku" {
  url   = %q
  token = "test"
}
`, srv.URL)
}

func TestConfigureMakesNoRequest(t *testing.T) {
	srv := fake.New(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config:             providerConfig(srv) + `resource "kiroku_project" "p" { slug = "x" }`,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		}},
	})
	if got := srv.Requests(); len(got) != 0 {
		t.Fatalf("Configure made requests: %v", got)
	}
}

func TestUnknownURLIsNotConfigured(t *testing.T) {
	srv := fake.New(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config: `
terraform {
  required_providers {
    kiroku = { source = "victorstein/kiroku" }
  }
}

resource "terraform_data" "url" { input = "` + srv.URL + `" }

provider "kiroku" {
  url   = terraform_data.url.output
  token = "test"
}

data "kiroku_project" "p" { slug = "app" }
`,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`kiroku\s+provider\s+is\s+not\s+configured`),
		}},
	})
}
