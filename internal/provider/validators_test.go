package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// stringDiags runs a framework string validator against value as the
// attribute at attr and returns its diagnostics.
func stringDiags(v validator.String, attr, value string) diag.Diagnostics {
	req := validator.StringRequest{
		Path:        path.Root(attr),
		ConfigValue: types.StringValue(value),
	}
	resp := &validator.StringResponse{}
	v.ValidateString(context.Background(), req, resp)
	return resp.Diagnostics
}

// int64Diags runs a framework int64 validator against value as the
// attribute at attr and returns its diagnostics.
func int64Diags(v validator.Int64, attr string, value int64) diag.Diagnostics {
	req := validator.Int64Request{
		Path:        path.Root(attr),
		ConfigValue: types.Int64Value(value),
	}
	resp := &validator.Int64Response{}
	v.ValidateInt64(context.Background(), req, resp)
	return resp.Diagnostics
}

// checkDiags asserts that diags carries an error containing errMsg when
// wantErr is set, and no error otherwise.
func checkDiags(t *testing.T, diags diag.Diagnostics, wantErr bool, errMsg string) {
	t.Helper()
	if wantErr {
		if !diags.HasError() {
			t.Fatalf("expected error, got none")
		}
		detail := diags.Errors()[0].Detail()
		if !strings.Contains(detail, errMsg) {
			t.Fatalf("expected error containing %q, got %q", errMsg, detail)
		}
		return
	}
	if diags.HasError() {
		t.Fatalf("unexpected error: %s", diags.Errors()[0].Detail())
	}
}

func TestStringFuncSkipsNullAndUnknown(t *testing.T) {
	v := stringFunc{desc: "never valid", check: func(string) error { return errAlways }}
	for _, val := range []types.String{types.StringNull(), types.StringUnknown()} {
		resp := &validator.StringResponse{}
		v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("x"), ConfigValue: val}, resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("validator ran on %v", val)
		}
	}
}

var errAlways = errorString("always fails")

type errorString string

func (e errorString) Error() string { return string(e) }
