package provider

import (
	"context"
	"fmt"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

type monitorResource struct {
	client *client.Client
}

type monitorModel struct {
	ProjectID            types.Int64    `tfsdk:"project_id"`
	Slug                 types.String   `tfsdk:"slug"`
	Name                 types.String   `tfsdk:"name"`
	Schedule             *scheduleModel `tfsdk:"schedule"`
	Timezone             types.String   `tfsdk:"timezone"`
	CheckinMarginMinutes types.Int64    `tfsdk:"checkin_margin_minutes"`
	MaxRuntimeMinutes    types.Int64    `tfsdk:"max_runtime_minutes"`
	FailureThreshold     types.Int64    `tfsdk:"failure_threshold"`
	RecoveryThreshold    types.Int64    `tfsdk:"recovery_threshold"`
	Muted                types.Bool     `tfsdk:"muted"`
}

type scheduleModel struct {
	Crontab  types.String   `tfsdk:"crontab"`
	Interval *intervalModel `tfsdk:"interval"`
}

type intervalModel struct {
	Value types.Int64  `tfsdk:"value"`
	Unit  types.String `tfsdk:"unit"`
}

func newMonitorResource() resource.Resource { return &monitorResource{} }

func (r *monitorResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_monitor"
}

func boundedInt64(description string, defaultValue, maxValue int64) schema.Int64Attribute {
	return rangedInt64(description, defaultValue, 1, maxValue)
}

func rangedInt64(description string, defaultValue, minValue, maxValue int64) schema.Int64Attribute {
	return schema.Int64Attribute{
		Optional:    true,
		Computed:    true,
		Default:     int64default.StaticInt64(defaultValue),
		Description: fmt.Sprintf("%s %d to %d, default %d.", description, minValue, maxValue, defaultValue),
		Validators:  []validator.Int64{int64validator.Between(minValue, maxValue)},
	}
}

func (r *monitorResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	exactlyOneSchedule := path.MatchRelative().AtParent().AtName("interval")
	resp.Schema = schema.Schema{
		Description: "A kiroku cron monitor. Destroying it deletes the monitor and resolves its open incidents.",
		Attributes: map[string]schema.Attribute{
			"project_id": schema.Int64Attribute{
				Required:      true,
				Description:   "Numeric id of the monitor's project.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"slug": schema.StringAttribute{
				Required:      true,
				Description:   "Monitor slug, as check-ins name it. Changing it creates a new monitor.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^[a-z0-9_-]{1,50}$`),
					"must be 1 to 50 characters of a-z, 0-9, _ and -")},
			},
			"name": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Description:   "Display name, 1 to 128 characters with no leading or trailing whitespace. The server defaults it to the slug.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Validators:    []validator.String{stringvalidator.LengthBetween(1, 128), noEdgeWhitespace},
			},
			"schedule": schema.SingleNestedAttribute{
				Required:    true,
				Description: "When check-ins are expected: exactly one of `crontab` or `interval`.",
				Attributes: map[string]schema.Attribute{
					"crontab": schema.StringAttribute{
						Optional:    true,
						Description: "A five-field crontab expression, up to 100 characters, stored verbatim.",
						Validators: []validator.String{
							stringvalidator.ExactlyOneOf(exactlyOneSchedule),
							stringvalidator.LengthBetween(1, 100),
							stringvalidator.RegexMatches(regexp.MustCompile(`^[\w*,/ -]+$`), "may hold only digits, names, *, comma, /, - and spaces"),
							noEdgeWhitespace,
							fiveCrontabFields,
						},
					},
					"interval": schema.SingleNestedAttribute{
						Optional:    true,
						Description: "A fixed interval.",
						Attributes: map[string]schema.Attribute{
							"value": schema.Int64Attribute{
								Required:    true,
								Description: "Number of units, 1 to 10000.",
								Validators:  []validator.Int64{int64validator.Between(1, 10000)},
							},
							"unit": schema.StringAttribute{
								Required:    true,
								Description: "One of minute, hour, day, week or month.",
								Validators:  []validator.String{stringvalidator.OneOf("minute", "hour", "day", "week", "month")},
							},
						},
					},
				},
			},
			"timezone": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("UTC"),
				Description: "IANA timezone the schedule runs in, such as America/Managua. Default UTC.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 64),
					stringvalidator.RegexMatches(regexp.MustCompile(`^[^+-]`), "must not start with + or -: an offset ignores daylight saving"),
				},
			},
			"checkin_margin_minutes": boundedInt64("Minutes a check-in may be late before it counts as missed,", 1, 40320),
			"max_runtime_minutes":    boundedInt64("Minutes a run may stay in progress,", 30, 10080),
			"failure_threshold":      boundedInt64("Consecutive failures that open an incident,", 1, 720),
			"recovery_threshold":     boundedInt64("Consecutive successes that resolve the incident,", 1, 720),
			"muted": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				Description: "Whether the monitor's alerts are muted. Default false.",
			},
		},
	}
}

func (r *monitorResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client = req.ProviderData.(*client.Client)
	}
}

func (m monitorModel) request() client.Monitor {
	schedule := client.Schedule{Type: "crontab", Crontab: m.Schedule.Crontab.ValueString()}
	if interval := m.Schedule.Interval; interval != nil {
		schedule = client.Schedule{Type: "interval", Value: interval.Value.ValueInt64(), Unit: interval.Unit.ValueString()}
	}
	return client.Monitor{
		Slug:                 m.Slug.ValueString(),
		Name:                 m.Name.ValueString(),
		Schedule:             schedule,
		Timezone:             m.Timezone.ValueString(),
		CheckinMarginMinutes: m.CheckinMarginMinutes.ValueInt64(),
		MaxRuntimeMinutes:    m.MaxRuntimeMinutes.ValueInt64(),
		FailureThreshold:     m.FailureThreshold.ValueInt64(),
		RecoveryThreshold:    m.RecoveryThreshold.ValueInt64(),
		Muted:                m.Muted.ValueBool(),
	}
}

func monitorState(projectID int64, m *client.Monitor) monitorModel {
	schedule := &scheduleModel{Crontab: types.StringValue(m.Schedule.Crontab)}
	if m.Schedule.Type == "interval" {
		schedule = &scheduleModel{
			Crontab:  types.StringNull(),
			Interval: &intervalModel{Value: types.Int64Value(m.Schedule.Value), Unit: types.StringValue(m.Schedule.Unit)},
		}
	}
	return monitorModel{
		ProjectID:            types.Int64Value(projectID),
		Slug:                 types.StringValue(m.Slug),
		Name:                 types.StringValue(m.Name),
		Schedule:             schedule,
		Timezone:             types.StringValue(m.Timezone),
		CheckinMarginMinutes: types.Int64Value(m.CheckinMarginMinutes),
		MaxRuntimeMinutes:    types.Int64Value(m.MaxRuntimeMinutes),
		FailureThreshold:     types.Int64Value(m.FailureThreshold),
		RecoveryThreshold:    types.Int64Value(m.RecoveryThreshold),
		Muted:                types.BoolValue(m.Muted),
	}
}

func (r *monitorResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan monitorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID := plan.ProjectID.ValueInt64()
	created, err := r.client.CreateMonitor(ctx, projectID, plan.request())
	if err != nil {
		message := err.Error()
		if client.IsConflict(err) && !client.IsArchived(err) {
			message = fmt.Sprintf("monitor %q already exists in project %d; import it with id %d/%s instead of creating it",
				plan.Slug.ValueString(), projectID, projectID, plan.Slug.ValueString())
		}
		resp.Diagnostics.AddError("Creating kiroku monitor", message)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, monitorState(projectID, created))...)
}

func (r *monitorResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state monitorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	m, err := r.client.GetMonitor(ctx, state.ProjectID.ValueInt64(), state.Slug.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading kiroku monitor", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, monitorState(state.ProjectID.ValueInt64(), m))...)
}

func (r *monitorResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan monitorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID := plan.ProjectID.ValueInt64()
	updated, err := r.client.UpdateMonitor(ctx, projectID, plan.Slug.ValueString(), plan.request())
	if err != nil {
		resp.Diagnostics.AddError("Updating kiroku monitor", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, monitorState(projectID, updated))...)
}

func (r *monitorResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state monitorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteMonitor(ctx, state.ProjectID.ValueInt64(), state.Slug.ValueString())
	if err != nil && !client.IsNotFound(err) && !client.IsArchived(err) {
		resp.Diagnostics.AddError("Deleting kiroku monitor", err.Error())
	}
}

func (r *monitorResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectID, slug, err := parseImportID(req.ID, "slug")
	if err != nil {
		resp.Diagnostics.AddError("Importing kiroku monitor", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("slug"), slug)...)
}
