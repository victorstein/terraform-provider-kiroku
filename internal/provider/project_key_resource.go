package provider

import (
	"context"
	"encoding/json"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

type projectKeyResource struct {
	client *client.Client
}

type projectKeyModel struct {
	ProjectID      types.Int64          `tfsdk:"project_id"`
	Label          types.String         `tfsdk:"label"`
	Active         types.Bool           `tfsdk:"active"`
	QuotaOverrides jsontypes.Normalized `tfsdk:"quota_overrides"`
	PublicKey      types.String         `tfsdk:"public_key"`
	DSN            types.String         `tfsdk:"dsn"`
}

func newProjectKeyResource() resource.Resource { return &projectKeyResource{} }

func (r *projectKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project_key"
}

func (r *projectKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keepState := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		Description: "A DSN key of a kiroku project. Destroying it deletes the key, and its DSN stops working. " +
			"If the project was archived outside tofu, destroying the key cannot delete it: the key stays on the server, no longer tracked.",
		Attributes: map[string]schema.Attribute{
			"project_id": schema.Int64Attribute{
				Required:      true,
				Description:   "Numeric id of the project the key belongs to.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"label": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("default"),
				Description: "Label of the key, up to 64 characters, with no leading or trailing whitespace. Default `\"default\"`.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 64),
					noEdgeWhitespace,
				},
			},
			"active": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
				Description: "Whether the key accepts events. Default true.",
			},
			"quota_overrides": schema.StringAttribute{
				CustomType:  jsontypes.NormalizedType{},
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("{}"),
				Description: "Per-key quota overrides as a JSON object, such as {\"event\":{\"hour\":100}}. Default `{}`.",
			},
			"public_key": schema.StringAttribute{
				Computed:      true,
				Description:   "The key's 32-character public key.",
				PlanModifiers: keepState,
			},
			"dsn": schema.StringAttribute{
				Computed:      true,
				Description:   "The DSN that SDKs send events to.",
				PlanModifiers: keepState,
			},
		},
	}
}

func (r *projectKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client = req.ProviderData.(*client.Client)
	}
}

func projectKeyState(projectID int64, k *client.ProjectKey) projectKeyModel {
	return projectKeyModel{
		ProjectID:      types.Int64Value(projectID),
		Label:          types.StringValue(k.Label),
		Active:         types.BoolValue(k.Active),
		QuotaOverrides: quotaOverridesState(k.QuotaOverrides),
		PublicKey:      types.StringValue(k.PublicKey),
		DSN:            types.StringValue(k.DSN),
	}
}

// The server returns jsonb key order; canonical text keeps an import from diffing against jsonencode.
func quotaOverridesState(raw json.RawMessage) jsontypes.Normalized {
	canonical, err := canonicalJSON(raw)
	if err != nil {
		return jsontypes.NewNormalizedValue(string(raw))
	}
	return jsontypes.NewNormalizedValue(canonical)
}

func (r *projectKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID := plan.ProjectID.ValueInt64()
	created, err := r.client.CreateKey(ctx, projectID, plan.Label.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Creating kiroku project key", err.Error())
		return
	}
	// Saved before the PATCH, so a failed PATCH leaves the key in state instead of orphaned.
	resp.Diagnostics.Append(resp.State.Set(ctx, projectKeyState(projectID, created))...)
	var active *bool
	if !plan.Active.ValueBool() {
		active = plan.Active.ValueBoolPointer()
	}
	var quotaOverrides *json.RawMessage
	if plan.QuotaOverrides.ValueString() != "{}" {
		raw := json.RawMessage(plan.QuotaOverrides.ValueString())
		quotaOverrides = &raw
	}
	if active == nil && quotaOverrides == nil {
		return
	}
	updated, err := r.client.UpdateKey(ctx, projectID, created.PublicKey, nil, active, quotaOverrides)
	if err != nil {
		resp.Diagnostics.AddError("Setting the kiroku project key's active or quota_overrides", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, projectKeyState(projectID, updated))...)
}

func (r *projectKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID := state.ProjectID.ValueInt64()
	keys, err := r.client.ListKeys(ctx, projectID)
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading kiroku project key", err.Error())
		return
	}
	for _, key := range keys {
		if key.PublicKey == state.PublicKey.ValueString() {
			resp.Diagnostics.Append(resp.State.Set(ctx, projectKeyState(projectID, &key))...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

func (r *projectKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state projectKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var label *string
	if !plan.Label.Equal(state.Label) {
		label = plan.Label.ValueStringPointer()
	}
	var active *bool
	if !plan.Active.Equal(state.Active) {
		active = plan.Active.ValueBoolPointer()
	}
	var quotaOverrides *json.RawMessage
	if !plan.QuotaOverrides.Equal(state.QuotaOverrides) {
		raw := json.RawMessage(plan.QuotaOverrides.ValueString())
		quotaOverrides = &raw
	}
	if label == nil && active == nil && quotaOverrides == nil {
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
		return
	}
	projectID := state.ProjectID.ValueInt64()
	updated, err := r.client.UpdateKey(ctx, projectID, state.PublicKey.ValueString(), label, active, quotaOverrides)
	if err != nil {
		resp.Diagnostics.AddError("Updating kiroku project key", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, projectKeyState(projectID, updated))...)
}

func (r *projectKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteKey(ctx, state.ProjectID.ValueInt64(), state.PublicKey.ValueString())
	if err != nil && !client.IsNotFound(err) && !client.IsArchived(err) {
		resp.Diagnostics.AddError("Deleting kiroku project key", err.Error())
	}
}

func (r *projectKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectID, publicKey, err := parseImportID(req.ID, "public_key")
	if err != nil {
		resp.Diagnostics.AddError("Importing kiroku project key", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("public_key"), publicKey)...)
}
