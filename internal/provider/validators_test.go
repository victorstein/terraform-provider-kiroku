package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/victorstein/terraform-provider-kiroku/internal/fake"
)

func TestPlanRefusesWhatTheServerWould(t *testing.T) {
	srv := fake.New(t)
	monitor := func(extra string) string {
		return monitorConfig(srv, 1, "  slug = \"m\"\n"+extra)
	}
	crontab := func(expression string) string {
		return monitor(`  schedule = { crontab = "` + expression + `" }`)
	}
	withInterval := func(extra string) string {
		return monitor("  schedule = { interval = { value = 1, unit = \"hour\" } }\n" + extra)
	}
	rule := func(environment string) string {
		return ruleConfig(srv, 1, `
  key              = "custom"
  kind             = "fatal_event"
  throttle_minutes = 60
  environment      = "`+environment+`"`)
	}
	edgeWhitespace := `must\s+not\s+start\s+or\s+end\s+with\s+whitespace`
	cases := map[string]struct{ config, want string }{
		"empty monitor name":         {withInterval(`  name = ""`), `length\s+must\s+be\s+between\s+1\s+and\s+128`},
		"monitor name with nbsp":     {withInterval("  name = \"nightly\u00a0\""), edgeWhitespace},
		"empty timezone":             {withInterval(`  timezone = ""`), `length\s+must\s+be\s+between\s+1\s+and\s+64`},
		"offset timezone":            {withInterval(`  timezone = "-06:00"`), `must\s+not\s+start\s+with\s+\+\s+or\s+-`},
		"crontab macro":              {crontab("@daily"), `may\s+hold\s+only`},
		"crontab with four fields":   {crontab("0 0 1 1"), `exactly\s+5\s+fields`},
		"crontab with edge space":    {crontab("0 0 1 1 * "), edgeWhitespace},
		"empty crontab":              {crontab(""), `length\s+must\s+be\s+between\s+1\s+and\s+100`},
		"key label with nbsp":        {keyConfig(srv, 1, "label = \"bar\u00a0\""), edgeWhitespace},
		"rule environment with nbsp": {rule("production\u00a0"), edgeWhitespace},
		"empty rule environment":     {rule(""), `length\s+must\s+be\s+between\s+1\s+and\s+64`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testFactories,
				Steps: []resource.TestStep{{
					Config:      c.config,
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(c.want),
				}},
			})
		})
	}
}

func TestMonitorCrontabOutOfRangeFailsAtApply(t *testing.T) {
	srv := fake.New(t)
	p := srv.SeedProject("tempura")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config:      monitorConfig(srv, p, `  slug = "m"`+"\n"+`  schedule = { crontab = "61 * * * *" }`),
			ExpectError: regexp.MustCompile(`invalid schedule`),
		}},
	})
}
