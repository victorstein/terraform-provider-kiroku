package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

type projectDataSource struct {
	client *client.Client
}

type projectDataModel struct {
	Slug        types.String `tfsdk:"slug"`
	ID          types.Int64  `tfsdk:"id"`
	ShortPrefix types.String `tfsdk:"short_prefix"`
	Archived    types.Bool   `tfsdk:"archived"`
}

func newProjectDataSource() datasource.DataSource { return &projectDataSource{} }

func (d *projectDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (d *projectDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Looks up a kiroku project by slug, archived projects included. Unlike the resources, it calls the kiroku API " +
			"during every plan, `-refresh=false` included, so it needs a real url and token at plan time. In a configuration " +
			"planned with `-refresh=false` and a placeholder token, reference `kiroku_project.<name>.id` instead.",
		Attributes: map[string]schema.Attribute{
			"slug":         schema.StringAttribute{Required: true, Description: "Project slug."},
			"id":           schema.Int64Attribute{Computed: true, Description: "Numeric project id."},
			"short_prefix": schema.StringAttribute{Computed: true, Description: "Prefix of the project's short issue ids."},
			"archived":     schema.BoolAttribute{Computed: true, Description: "Whether the project is archived."},
		},
	}
}

func (d *projectDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData != nil {
		d.client = req.ProviderData.(*client.Client)
	}
}

func (d *projectDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config projectDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projects, err := d.client.ListProjects(ctx, true)
	if err != nil {
		resp.Diagnostics.AddError("Listing kiroku projects", err.Error())
		return
	}
	for _, p := range projects {
		if p.Slug == config.Slug.ValueString() {
			resp.Diagnostics.Append(resp.State.Set(ctx, projectDataModel{
				Slug:        config.Slug,
				ID:          types.Int64Value(p.ID),
				ShortPrefix: types.StringValue(p.ShortPrefix),
				Archived:    types.BoolValue(p.ArchivedAt != nil),
			})...)
			return
		}
	}
	resp.Diagnostics.AddError("Looking up kiroku project", fmt.Sprintf("no project with slug %q", config.Slug.ValueString()))
}
