package provider

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

const defaultURL = "https://kiroku.hanabi-labs.com"

type kirokuProvider struct {
	version string
}

type providerModel struct {
	URL   types.String `tfsdk:"url"`
	Token types.String `tfsdk:"token"`
}

func New(version string) func() provider.Provider {
	return func() provider.Provider { return &kirokuProvider{version: version} }
}

func (p *kirokuProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "kiroku"
	resp.Version = p.version
}

func (p *kirokuProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages kiroku projects, DSN keys, cron monitors, uptime checks and alert rules.",
		Attributes: map[string]schema.Attribute{
			"url": schema.StringAttribute{
				Optional:    true,
				Description: "Base URL of the kiroku API. Falls back to KIROKU_URL, then " + defaultURL + ".",
			},
			"token": schema.StringAttribute{
				Optional:    true,
				Sensitive:   true,
				Description: "kiroku API token. Falls back to KIROKU_TOKEN. Checked only when a request is made: a plan with -refresh=false sends none, unless it has import blocks or data sources, which it still reads.",
			},
		},
	}
}

// Configure never calls kiroku: stein-infra plans with -refresh=false and dummy credentials.
func (p *kirokuProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Falling back to KIROKU_URL or the default would aim at a kiroku the config never named; a nil client fails any request instead.
	if config.URL.IsUnknown() || config.Token.IsUnknown() {
		return
	}
	c := client.New(
		firstSet(config.URL.ValueString(), os.Getenv("KIROKU_URL"), defaultURL),
		firstSet(config.Token.ValueString(), os.Getenv("KIROKU_TOKEN")),
		"terraform-provider-kiroku/"+p.version,
		nil,
	)
	resp.ResourceData = c
	resp.DataSourceData = c
}

func firstSet(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func (p *kirokuProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newProjectResource,
		newProjectKeyResource,
		newMonitorResource,
		newUptimeCheckResource,
		newAlertRuleResource,
	}
}

func (p *kirokuProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		newProjectDataSource,
	}
}
