package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// providerConfig extracts the provider configuration handed to a
// resource or data source Configure call. It returns nil, without error,
// while the provider itself is not yet configured (data == nil), which
// the framework does during validation.
func providerConfig(data any, diags *diag.Diagnostics) *Config {
	if data == nil {
		return nil
	}
	cfg, ok := data.(*Config)
	if !ok {
		diags.AddError("Unexpected provider data",
			fmt.Sprintf("expected *provider.Config, got %T; this is a bug in the provider", data))
		return nil
	}
	return cfg
}

// stringFunc adapts a plain func(string) error check into a framework
// string validator, so validation logic stays testable as ordinary
// functions.
type stringFunc struct {
	desc  string
	check func(string) error
}

var _ validator.String = stringFunc{}

func (v stringFunc) Description(context.Context) string         { return v.desc }
func (v stringFunc) MarkdownDescription(context.Context) string { return v.desc }

func (v stringFunc) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := v.check(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", fmt.Sprintf("%s %s", req.Path, err))
	}
}

// setOfStrings converts a slice to a types.Set whose elements are of
// elemType (types.StringType or a string-based custom type). A nil slice
// becomes an empty (not null) set.
func setOfStrings(ctx context.Context, elemType attr.Type, vals []string, diags *diag.Diagnostics) types.Set {
	if vals == nil {
		vals = []string{}
	}
	s, d := types.SetValueFrom(ctx, elemType, vals)
	diags.Append(d...)
	return s
}

// stringsFromSet converts a types.Set of strings to a slice. Null and
// unknown sets yield an empty slice.
func stringsFromSet(ctx context.Context, s types.Set, diags *diag.Diagnostics) []string {
	out := []string{}
	if s.IsNull() || s.IsUnknown() {
		return out
	}
	diags.Append(s.ElementsAs(ctx, &out, false)...)
	return out
}

// tfsdkGetter is satisfied by tfsdk.Plan, tfsdk.State and tfsdk.Config,
// so Create and Update can share one write path.
type tfsdkGetter interface {
	Get(ctx context.Context, target any) diag.Diagnostics
}

// tfsdkSetter is satisfied by *tfsdk.State.
type tfsdkSetter interface {
	Set(ctx context.Context, val any) diag.Diagnostics
}
