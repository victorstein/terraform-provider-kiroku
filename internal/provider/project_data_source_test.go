package provider

import (
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/victorstein/terraform-provider-kiroku/internal/fake"
)

func TestProjectDataSource(t *testing.T) {
	srv := fake.New(t)
	id := srv.SeedProject("moku")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig(srv) + `data "kiroku_project" "m" { slug = "moku" }`,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("data.kiroku_project.m", "id", strconv.FormatInt(id, 10)),
					resource.TestCheckResourceAttr("data.kiroku_project.m", "short_prefix", "MOKU"),
					resource.TestCheckResourceAttr("data.kiroku_project.m", "archived", "false"),
				),
			},
			{
				Config:      providerConfig(srv) + `data "kiroku_project" "m" { slug = "nope" }`,
				ExpectError: regexp.MustCompile(`no\s+project\s+with\s+slug`),
			},
		},
	})
}
