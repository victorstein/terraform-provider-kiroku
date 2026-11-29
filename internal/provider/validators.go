package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

type stringPredicate struct {
	description string
	holds       func(string) bool
}

func (v stringPredicate) Description(context.Context) string { return v.description }

func (v stringPredicate) MarkdownDescription(context.Context) string { return v.description }

func (v stringPredicate) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || v.holds(req.ConfigValue.ValueString()) {
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Invalid Attribute Value", fmt.Sprintf("Attribute %s %s", req.Path, v.description))
}

// A regex \S is ASCII-only, but the server's trim also strips Unicode spaces such as U+00A0.
var noEdgeWhitespace = stringPredicate{"must not start or end with whitespace", func(s string) bool { return strings.TrimSpace(s) == s }}

var fiveCrontabFields = stringPredicate{"must have exactly 5 fields: minute hour day-of-month month day-of-week",
	func(s string) bool { return len(strings.Fields(s)) == 5 }}
