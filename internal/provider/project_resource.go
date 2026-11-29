package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

type projectResource struct {
	client *client.Client
}

type projectModel struct {
	ID          types.Int64          `tfsdk:"id"`
	Slug        types.String         `tfsdk:"slug"`
	ShortPrefix types.String         `tfsdk:"short_prefix"`
	Settings    jsontypes.Normalized `tfsdk:"settings"`
}

func newProjectResource() resource.Resource { return &projectResource{} }

func (r *projectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (r *projectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A kiroku project. Destroying it archives the project: its data stays and ingest stops. It is never purged.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Computed:      true,
				Description:   "Numeric project id.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"slug": schema.StringAttribute{
				Required:      true,
				Description:   "Project slug. Changing it creates a new project and archives the old one.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`), "")},
			},
			"short_prefix": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Description:   "Prefix of the project's short issue ids. The server derives one from the slug; write it in upper case.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Validators:    []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^[A-Z][A-Z0-9-]{1,15}$`), "")},
			},
			"settings": schema.StringAttribute{
				CustomType:  jsontypes.NormalizedType{},
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("{}"),
				Description: "Project settings as a JSON object (quotas, budgets, retentionDays, scrub). Replaced whole on update. Default `{}`.",
			},
		},
	}
}

func (r *projectResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client = req.ProviderData.(*client.Client)
	}
}

func setProjectState(ctx context.Context, state *tfsdk.State, diags *diag.Diagnostics, p *client.Project) {
	settings, err := canonicalJSON(p.Settings)
	if err != nil {
		diags.AddError("Reading kiroku project settings", fmt.Sprintf("project %d: %s", p.ID, err))
		return
	}
	diags.Append(state.Set(ctx, projectModel{
		ID:          types.Int64Value(p.ID),
		Slug:        types.StringValue(p.Slug),
		ShortPrefix: types.StringValue(p.ShortPrefix),
		Settings:    jsontypes.NewNormalizedValue(settings),
	})...)
}

// explainShortPrefixError answers kiroku's bare "is taken" with where a prefix can be held and what frees it.
func explainShortPrefixError(err error, prefix string) string {
	if !client.IsConflict(err) || client.IsArchived(err) {
		return err.Error()
	}
	return fmt.Sprintf("%s\n\nshort_prefix %s is held by another project, an archived project, or an old alias of a project that "+
		"renamed its prefix. A project replaced by a slug change is archived and keeps its prefix reserved, and renaming the holder "+
		"only turns the prefix into its alias. Choose another short_prefix, or leave it unset to keep the derived one; only "+
		"permanently deleting the project that holds %s frees it.",
		err, prefix, prefix)
}

func (r *projectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	created, err := r.client.CreateProject(ctx, plan.Slug.ValueString(), json.RawMessage(plan.Settings.ValueString()))
	if err != nil {
		resp.Diagnostics.AddError("Creating kiroku project", r.explainCreateError(ctx, plan.Slug.ValueString(), err))
		return
	}
	// Saved before the PATCH, so a failed PATCH leaves the project in state instead of orphaned.
	setProjectState(ctx, &resp.State, &resp.Diagnostics, created)
	wanted := plan.ShortPrefix.ValueString()
	if plan.ShortPrefix.IsUnknown() || wanted == created.ShortPrefix {
		return
	}
	updated, err := r.client.UpdateProject(ctx, created.ID, nil, &wanted)
	if err != nil {
		resp.Diagnostics.AddError("Setting the kiroku project's short_prefix", fmt.Sprintf(
			"%s\n\nThe project was created (id %d) and is now tainted. Fix short_prefix and run `tofu untaint`, or the next apply archives it and the re-create fails.",
			explainShortPrefixError(err, wanted), created.ID))
		return
	}
	setProjectState(ctx, &resp.State, &resp.Diagnostics, updated)
}

func (r *projectResource) explainCreateError(ctx context.Context, slug string, err error) string {
	if !client.IsConflict(err) {
		return err.Error()
	}
	projects, listErr := r.client.ListProjects(ctx, true)
	if listErr != nil {
		return err.Error()
	}
	for _, p := range projects {
		if p.Slug != slug {
			continue
		}
		if p.ArchivedAt != nil {
			return fmt.Sprintf("project %q (id %d) already exists but is archived; unarchive it (POST /v1/projects/%d/unarchive), then import it with id %d", slug, p.ID, p.ID, p.ID)
		}
		return fmt.Sprintf("project %q already exists (id %d); import it with id %d instead of creating it", slug, p.ID, p.ID)
	}
	return err.Error()
}

func (r *projectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, err := r.client.GetProject(ctx, state.ID.ValueInt64())
	if client.IsNotFound(err) || (err == nil && p.ArchivedAt != nil) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading kiroku project", err.Error())
		return
	}
	setProjectState(ctx, &resp.State, &resp.Diagnostics, p)
}

func (r *projectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var settings *json.RawMessage
	if !plan.Settings.Equal(state.Settings) {
		raw := json.RawMessage(plan.Settings.ValueString())
		settings = &raw
	}
	var shortPrefix *string
	if !plan.ShortPrefix.IsUnknown() && !plan.ShortPrefix.Equal(state.ShortPrefix) {
		shortPrefix = plan.ShortPrefix.ValueStringPointer()
	}
	if settings == nil && shortPrefix == nil {
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
		return
	}
	updated, err := r.client.UpdateProject(ctx, state.ID.ValueInt64(), settings, shortPrefix)
	if err != nil {
		message := err.Error()
		if shortPrefix != nil {
			message = explainShortPrefixError(err, *shortPrefix)
		}
		resp.Diagnostics.AddError("Updating kiroku project", message)
		return
	}
	setProjectState(ctx, &resp.State, &resp.Diagnostics, updated)
}

// Delete archives, never purges: a removed block must not cost data.
func (r *projectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	_, err := r.client.ArchiveProject(ctx, state.ID.ValueInt64())
	if err != nil && !client.IsNotFound(err) && !isAlreadyArchived(err) {
		resp.Diagnostics.AddError("Archiving kiroku project", err.Error())
	}
}

func isAlreadyArchived(err error) bool {
	var apiErr *client.APIError
	return errors.As(err, &apiErr) && apiErr.Status == 409 && apiErr.Message == "the project is already archived"
}

func (r *projectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil {
		resp.Diagnostics.AddError("Importing kiroku project", fmt.Sprintf("expected a numeric project id, got %q", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}
