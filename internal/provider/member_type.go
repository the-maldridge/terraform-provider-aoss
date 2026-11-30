package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

// memberType is the element type of the VLAN tagged/untagged sets: a
// string holding a port number or trunk name. On the wire it is a plain
// string, so state written by earlier releases decodes unchanged.
//
// Its values compare by canonical member reference (semantic equality),
// so "trk1" in configuration and "Trk1" read back from the switch are the
// same member. When the framework sees a semantically equal value on Read
// or apply it keeps the prior spelling, which keeps the configured
// spelling in state and avoids a perpetual diff.
type memberType struct {
	basetypes.StringType
}

var _ basetypes.StringTypable = memberType{}

func (t memberType) Equal(o attr.Type) bool {
	_, ok := o.(memberType)
	return ok
}

func (t memberType) String() string { return "memberType" }

func (t memberType) ValueFromString(_ context.Context, in basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return memberValue{StringValue: in}, nil
}

func (t memberType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	v, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	sv, ok := v.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", v)
	}
	out, diags := t.ValueFromString(ctx, sv)
	if diags.HasError() {
		return nil, fmt.Errorf("converting StringValue to memberValue: %v", diags)
	}
	return out, nil
}

func (t memberType) ValueType(context.Context) attr.Value { return memberValue{} }

// memberValue is a value of memberType.
type memberValue struct {
	basetypes.StringValue
}

var _ basetypes.StringValuableWithSemanticEquals = memberValue{}

func (v memberValue) Type(context.Context) attr.Type { return memberType{} }

func (v memberValue) Equal(o attr.Value) bool {
	other, ok := o.(memberValue)
	return ok && v.StringValue.Equal(other.StringValue)
}

// StringSemanticEquals reports whether both values name the same member
// once canonicalized ("trk1" == "Trk1", "024" == "24"). Values that do not
// parse fall back to exact comparison.
func (v memberValue) StringSemanticEquals(_ context.Context, newValuable basetypes.StringValuable) (bool, diag.Diagnostics) {
	var diags diag.Diagnostics
	nv, ok := newValuable.(memberValue)
	if !ok {
		diags.AddError("Semantic equality check error",
			fmt.Sprintf("expected memberValue, got %T; this is a bug in the provider", newValuable))
		return false, diags
	}
	a, errA := client.ParseMember(v.ValueString())
	b, errB := client.ParseMember(nv.ValueString())
	if errA != nil || errB != nil {
		return v.ValueString() == nv.ValueString(), diags
	}
	return a == b, diags
}
