package provider

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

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

type uptimeCheckResource struct {
	client *client.Client
}

// The probe state (status, lastResult, recentResults, incidentIssueId) is left out: it changes on every probe.
type uptimeCheckModel struct {
	ProjectID         types.Int64  `tfsdk:"project_id"`
	Slug              types.String `tfsdk:"slug"`
	Name              types.String `tfsdk:"name"`
	URL               types.String `tfsdk:"url"`
	Method            types.String `tfsdk:"method"`
	ExpectedStatus    types.Int64  `tfsdk:"expected_status"`
	JSONField         types.String `tfsdk:"json_field"`
	TimeoutMs         types.Int64  `tfsdk:"timeout_ms"`
	IntervalSeconds   types.Int64  `tfsdk:"interval_seconds"`
	FailureThreshold  types.Int64  `tfsdk:"failure_threshold"`
	RecoveryThreshold types.Int64  `tfsdk:"recovery_threshold"`
	Muted             types.Bool   `tfsdk:"muted"`
	Environment       types.String `tfsdk:"environment"`
}

func newUptimeCheckResource() resource.Resource { return &uptimeCheckResource{} }

func (r *uptimeCheckResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_uptime_check"
}

const (
	maxUptimeURLLength = 2048
	jsonFieldNeedsGet  = "needs method GET: a HEAD reply has no body"
)

var (
	refusedNameSuffixes = []string{".local", ".internal", ".ts.net"}
	urlScheme           = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)
	// The WHATWG parser the server uses reads a host whose last label is a number (127.1, 0x7f.1) as IPv4.
	numericLabel = regexp.MustCompile(`^(0[xX][0-9a-fA-F]*|[0-9]+)$`)
)

// uptimeURLProblem mirrors parseUptimeUrl and hostAndPortProblem in kiroku's core, messages and order included.
// Where net/url and WHATWG disagree it errs looser: the server still refuses at apply.
func uptimeURLProblem(raw string) string {
	if len(utf16.Encode([]rune(raw))) > maxUptimeURLLength {
		return fmt.Sprintf("url must be at most %d characters", maxUptimeURLLength)
	}
	scheme, rest, hasScheme := strings.Cut(raw, ":")
	if !hasScheme || !urlScheme.MatchString(scheme) {
		return "url must be a valid URL"
	}
	if !strings.EqualFold(scheme, "https") {
		return "url must use https"
	}
	// No rule reads the path, query or fragment, and net/url refuses some (a bare %) that WHATWG takes.
	// WHATWG also reads https:host and https:/host as https://host.
	authority := strings.TrimLeft(rest, `/\`)
	if end := strings.IndexAny(authority, `/\?#`); end >= 0 {
		authority = authority[:end]
	}
	u, err := url.Parse("https://" + authority)
	if err != nil || u.Host == "" {
		return "url must be a valid URL"
	}
	port := 443
	if u.Port() != "" {
		port, err = strconv.Atoi(u.Port())
		if err != nil || port > 65535 {
			return "url must be a valid URL"
		}
	}
	if password, _ := u.User.Password(); u.User.Username() != "" || password != "" {
		return "url must not contain credentials"
	}
	name := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	labels := strings.Split(name, ".")
	if net.ParseIP(u.Hostname()) != nil || numericLabel.MatchString(labels[len(labels)-1]) {
		return "url host must be a name, not an IP address"
	}
	hasRefusedSuffix := slices.ContainsFunc(refusedNameSuffixes, func(suffix string) bool { return strings.HasSuffix(name, suffix) })
	if name == "localhost" || len(labels) < 2 || strings.HasPrefix(name, "tasks.") || hasRefusedSuffix {
		return "url host must be a public name"
	}
	if port != 443 && (port < 1024 || port > 65535) {
		return "url port must be 443 or 1024..65535"
	}
	return ""
}

type uptimeURLValidator struct{}

func (uptimeURLValidator) Description(context.Context) string {
	return "must be an https URL on a public host name, port 443 or 1024..65535, without credentials"
}

func (v uptimeURLValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (uptimeURLValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if problem := uptimeURLProblem(req.ConfigValue.ValueString()); problem != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid Attribute Value", problem)
	}
}

func (r *uptimeCheckResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A kiroku HTTP uptime check: kiroku probes the URL on an interval and opens an incident while it fails. " +
			"Destroying it deletes the check and resolves its open incidents.",
		Attributes: map[string]schema.Attribute{
			"project_id": schema.Int64Attribute{
				Required:      true,
				Description:   "Numeric id of the check's project.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"slug": schema.StringAttribute{
				Required:      true,
				Description:   "Check slug. It shares the project's namespace with cron monitors. Changing it creates a new check.",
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
			"url": schema.StringAttribute{
				Required: true,
				Description: "The https URL to probe, stored as written, at most 2048 characters. The host must be a public name: " +
					"not an IP address, not localhost, with a dot, and not under .local, .internal or .ts.net. The port is 443 or 1024..65535.",
				Validators: []validator.String{noEdgeWhitespace, uptimeURLValidator{}},
			},
			"method": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("GET"),
				Description: "GET or HEAD. Default GET.",
				Validators:  []validator.String{stringvalidator.OneOf("GET", "HEAD")},
			},
			"expected_status":  rangedInt64("The HTTP status a passing probe gets,", 200, 100, 599),
			"timeout_ms":       rangedInt64("Milliseconds the whole probe may take, redirects and body included,", 10000, 1000, 30000),
			"interval_seconds": rangedInt64("Seconds between probes,", 300, 60, 3600),
			"json_field": schema.StringAttribute{
				Optional: true,
				Description: "A dotted path, such as data.ok, that must exist in the JSON body for a probe to pass. " +
					"1 to 8 segments of 1 to 64 characters of A-Z, a-z, 0-9, _ and -. Needs method GET.",
				Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}(\.[A-Za-z0-9_-]{1,64}){0,7}$`),
					"must be 1 to 8 dot-separated segments of 1 to 64 characters of A-Z, a-z, 0-9, _ and -")},
			},
			"failure_threshold":  boundedInt64("Consecutive failed probes that open an incident,", 3, 720),
			"recovery_threshold": boundedInt64("Consecutive passing probes that resolve the incident,", 1, 720),
			"muted": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				Description: "Whether the check's alerts are muted. Default false.",
			},
			"environment": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Default:       stringdefault.StaticString("production"),
				Description:   "Environment the probes record to, 1 to 64 characters. Default production. Changing it creates a new check.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{stringvalidator.LengthBetween(1, 64), noEdgeWhitespace},
			},
		},
	}
}

func (r *uptimeCheckResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var method, jsonField types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("method"), &method)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("json_field"), &jsonField)...)
	if method.IsUnknown() || jsonField.IsUnknown() || jsonField.IsNull() || method.IsNull() || method.ValueString() == "GET" {
		return
	}
	resp.Diagnostics.AddAttributeError(path.Root("json_field"), "Invalid Attribute Combination", "json_field "+jsonFieldNeedsGet)
}

func (r *uptimeCheckResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client = req.ProviderData.(*client.Client)
	}
}

func (m uptimeCheckModel) request() client.UptimeCheck {
	return client.UptimeCheck{
		Slug:              m.Slug.ValueString(),
		Name:              m.Name.ValueString(),
		URL:               m.URL.ValueString(),
		Method:            m.Method.ValueString(),
		ExpectedStatus:    m.ExpectedStatus.ValueInt64(),
		JSONField:         m.JSONField.ValueStringPointer(),
		TimeoutMs:         m.TimeoutMs.ValueInt64(),
		IntervalSeconds:   m.IntervalSeconds.ValueInt64(),
		FailureThreshold:  m.FailureThreshold.ValueInt64(),
		RecoveryThreshold: m.RecoveryThreshold.ValueInt64(),
		Muted:             m.Muted.ValueBool(),
		Environment:       m.Environment.ValueString(),
	}
}

func uptimeCheckState(projectID int64, u *client.UptimeCheck) uptimeCheckModel {
	return uptimeCheckModel{
		ProjectID:         types.Int64Value(projectID),
		Slug:              types.StringValue(u.Slug),
		Name:              types.StringValue(u.Name),
		URL:               types.StringValue(u.URL),
		Method:            types.StringValue(u.Method),
		ExpectedStatus:    types.Int64Value(u.ExpectedStatus),
		JSONField:         types.StringPointerValue(u.JSONField),
		TimeoutMs:         types.Int64Value(u.TimeoutMs),
		IntervalSeconds:   types.Int64Value(u.IntervalSeconds),
		FailureThreshold:  types.Int64Value(u.FailureThreshold),
		RecoveryThreshold: types.Int64Value(u.RecoveryThreshold),
		Muted:             types.BoolValue(u.Muted),
		Environment:       types.StringValue(u.Environment),
	}
}

func (r *uptimeCheckResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan uptimeCheckModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID := plan.ProjectID.ValueInt64()
	created, err := r.client.CreateUptimeCheck(ctx, projectID, plan.request())
	if err != nil {
		message := err.Error()
		// The same 409 covers a cron monitor holding the slug, which an import cannot adopt; the cap's 409 reads differently.
		if client.IsConflict(err) && strings.Contains(message, "slug already exists") {
			message = fmt.Sprintf("a cron monitor or uptime check %q already exists in project %d; if it is an uptime check, import it with id %d/%s instead of creating it",
				plan.Slug.ValueString(), projectID, projectID, plan.Slug.ValueString())
		}
		resp.Diagnostics.AddError("Creating kiroku uptime check", message)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, uptimeCheckState(projectID, created))...)
}

func (r *uptimeCheckResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state uptimeCheckModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	u, err := r.client.GetUptimeCheck(ctx, state.ProjectID.ValueInt64(), state.Slug.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading kiroku uptime check", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, uptimeCheckState(state.ProjectID.ValueInt64(), u))...)
}

func (r *uptimeCheckResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan uptimeCheckModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID := plan.ProjectID.ValueInt64()
	updated, err := r.client.UpdateUptimeCheck(ctx, projectID, plan.Slug.ValueString(), plan.request())
	if err != nil {
		resp.Diagnostics.AddError("Updating kiroku uptime check", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, uptimeCheckState(projectID, updated))...)
}

func (r *uptimeCheckResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state uptimeCheckModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteUptimeCheck(ctx, state.ProjectID.ValueInt64(), state.Slug.ValueString())
	if err != nil && !client.IsNotFound(err) && !client.IsArchived(err) {
		resp.Diagnostics.AddError("Deleting kiroku uptime check", err.Error())
	}
}

func (r *uptimeCheckResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectID, slug, err := parseImportID(req.ID, "slug")
	if err != nil {
		resp.Diagnostics.AddError("Importing kiroku uptime check", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("slug"), slug)...)
}
