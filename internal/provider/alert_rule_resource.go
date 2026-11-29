package provider

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

// A default rule's key is its kind, so this lists both the kinds and the default keys.
var alertRuleKinds = []string{"issue_new", "issue_regressed", "fatal_event", "issue_spike", "monitor_failing", "monitor_recovered", "internal_alert"}

type alertRuleResource struct {
	client *client.Client
}

type alertRuleModel struct {
	ProjectID       types.Int64  `tfsdk:"project_id"`
	Key             types.String `tfsdk:"key"`
	Kind            types.String `tfsdk:"kind"`
	Enabled         types.Bool   `tfsdk:"enabled"`
	Environment     types.String `tfsdk:"environment"`
	ThrottleMinutes types.Int64  `tfsdk:"throttle_minutes"`
	Spike           *spikeModel  `tfsdk:"spike"`
}

type spikeModel struct {
	Count         types.Int64 `tfsdk:"count"`
	WindowMinutes types.Int64 `tfsdk:"window_minutes"`
}

type spikeParams struct {
	Count         int64 `json:"count"`
	WindowMinutes int64 `json:"windowMinutes"`
}

func newAlertRuleResource() resource.Resource { return &alertRuleResource{} }

func (r *alertRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_alert_rule"
}

func (r *alertRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A kiroku alert rule, written whole with a PUT. Declaring a default key (such as issue_new) adopts the project's default rule, with no import needed. " +
			"Removing a default rule's block only disables it on the server: it is not put back on its defaults. " +
			"Do not set create_before_destroy on a rule: a replacement keeps the key, so the old instance's DELETE would remove, " +
			"or for a default key disable, the rule the new PUT just wrote.",
		Attributes: map[string]schema.Attribute{
			"project_id": schema.Int64Attribute{
				Required:      true,
				Description:   "Numeric id of the project the rule belongs to.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"key": schema.StringAttribute{
				Required:      true,
				Description:   "Rule key. The default keys are the kinds themselves; destroying one of those only disables the rule.",
				PlanModifiers: replace,
				Validators:    []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^[a-z0-9_-]{1,64}$`), "")},
			},
			"kind": schema.StringAttribute{
				Required:      true,
				Description:   "What the rule alerts on: one of " + strings.Join(alertRuleKinds, ", ") + ". For a default key it must equal the key. internal_alert is accepted only on the kiroku project.",
				PlanModifiers: replace,
				Validators:    []validator.String{stringvalidator.OneOf(alertRuleKinds...)},
			},
			"enabled": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
				Description: "Whether the rule sends alerts. Default true.",
			},
			"environment": schema.StringAttribute{
				Optional:    true,
				Description: "Only alert on events from this environment, 1 to 64 characters with no leading or trailing whitespace. Unset means every environment.",
				Validators:  []validator.String{stringvalidator.LengthBetween(1, 64), noEdgeWhitespace},
			},
			"throttle_minutes": schema.Int64Attribute{
				Required:    true,
				Description: "Minimum minutes between two alerts from this rule, 0 to 10080.",
				Validators:  []validator.Int64{int64validator.Between(0, 10080)},
			},
			"spike": schema.SingleNestedAttribute{
				Optional:    true,
				Description: "Spike threshold. Required for kind issue_spike, and refused for any other kind.",
				Attributes: map[string]schema.Attribute{
					"count": schema.Int64Attribute{
						Required:    true,
						Description: "Events within the window that make a spike, 1 to 100000.",
						Validators:  []validator.Int64{int64validator.Between(1, 100000)},
					},
					"window_minutes": schema.Int64Attribute{
						Required:    true,
						Description: "Window length in minutes, 1 to 1440.",
						Validators:  []validator.Int64{int64validator.Between(1, 1440)},
					},
				},
			},
		},
	}
}

func (r *alertRuleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var key, kind types.String
	var spike types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("key"), &key)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("kind"), &kind)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("spike"), &spike)...)
	if resp.Diagnostics.HasError() || kind.IsUnknown() || kind.IsNull() {
		return
	}
	if !key.IsUnknown() && slices.Contains(alertRuleKinds, key.ValueString()) && kind.ValueString() != key.ValueString() {
		resp.Diagnostics.AddAttributeError(path.Root("kind"), "Invalid alert rule kind", "kind must equal the key for the default key "+key.ValueString())
	}
	if spike.IsUnknown() {
		return
	}
	isSpike := kind.ValueString() == "issue_spike"
	if isSpike && spike.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("spike"), "Missing spike", "spike is required for kind issue_spike")
	}
	if !isSpike && !spike.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("spike"), "Unexpected spike", "spike is only for kind issue_spike")
	}
}

func (r *alertRuleResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client = req.ProviderData.(*client.Client)
	}
}

func alertRuleState(projectID int64, rule *client.AlertRule) (alertRuleModel, error) {
	state := alertRuleModel{
		ProjectID:       types.Int64Value(projectID),
		Key:             types.StringValue(rule.Key),
		Kind:            types.StringValue(rule.Kind),
		Enabled:         types.BoolValue(rule.Enabled),
		Environment:     types.StringPointerValue(rule.Environment),
		ThrottleMinutes: types.Int64Value(rule.ThrottleMinutes),
	}
	if rule.Kind == "issue_spike" {
		var params spikeParams
		if err := json.Unmarshal(rule.Params, &params); err != nil {
			return state, err
		}
		state.Spike = &spikeModel{Count: types.Int64Value(params.Count), WindowMinutes: types.Int64Value(params.WindowMinutes)}
	}
	return state, nil
}

// put serves both Create and Update: the PUT is a full replacement either way.
func (r *alertRuleResource) put(ctx context.Context, planned tfsdk.Plan, saved *tfsdk.State, diagnostics *diag.Diagnostics) {
	var plan alertRuleModel
	diagnostics.Append(planned.Get(ctx, &plan)...)
	if diagnostics.HasError() {
		return
	}
	params := json.RawMessage(`{}`)
	if plan.Spike != nil {
		params, _ = json.Marshal(spikeParams{plan.Spike.Count.ValueInt64(), plan.Spike.WindowMinutes.ValueInt64()})
	}
	rule, err := r.client.PutAlertRule(ctx, plan.ProjectID.ValueInt64(), client.AlertRule{
		Key:             plan.Key.ValueString(),
		Kind:            plan.Kind.ValueString(),
		Enabled:         plan.Enabled.ValueBool(),
		Environment:     plan.Environment.ValueStringPointer(),
		ThrottleMinutes: plan.ThrottleMinutes.ValueInt64(),
		Params:          params,
	})
	if err != nil {
		diagnostics.AddError("Writing kiroku alert rule", err.Error())
		return
	}
	state, err := alertRuleState(plan.ProjectID.ValueInt64(), rule)
	if err != nil {
		diagnostics.AddError("Reading kiroku alert rule params", err.Error())
		return
	}
	diagnostics.Append(saved.Set(ctx, state)...)
}

func (r *alertRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.put(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *alertRuleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.put(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *alertRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state alertRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rule, err := r.client.GetAlertRule(ctx, state.ProjectID.ValueInt64(), state.Key.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading kiroku alert rule", err.Error())
		return
	}
	refreshed, err := alertRuleState(state.ProjectID.ValueInt64(), rule)
	if err != nil {
		resp.Diagnostics.AddError("Reading kiroku alert rule params", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, refreshed)...)
}

// Delete on a default key only disables the rule server-side; either way it leaves state.
func (r *alertRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state alertRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteAlertRule(ctx, state.ProjectID.ValueInt64(), state.Key.ValueString())
	if err != nil && !client.IsNotFound(err) && !client.IsArchived(err) {
		resp.Diagnostics.AddError("Deleting kiroku alert rule", err.Error())
	}
}

func (r *alertRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectID, key, err := parseImportID(req.ID, "key")
	if err != nil {
		resp.Diagnostics.AddError("Importing kiroku alert rule", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("key"), key)...)
}
