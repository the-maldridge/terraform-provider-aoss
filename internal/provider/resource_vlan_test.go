package provider

import (
	"context"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestValidateMember(t *testing.T) {
	tests := map[string]struct {
		value   string
		wantErr bool
		errMsg  string
	}{
		"port":           {value: "24"},
		"trunk":          {value: "Trk1"},
		"trunk lower":    {value: "trk2"},
		"port too large": {value: "256", wantErr: true, errMsg: "port number or a trunk name"},
		"garbage":        {value: "eth0", wantErr: true, errMsg: "port number or a trunk name"},
		"empty":          {value: "", wantErr: true, errMsg: "port number or a trunk name"},
	}
	v := stringFunc{check: validateMember}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			checkDiags(t, stringDiags(v, "tagged", tc.value), tc.wantErr, tc.errMsg)
		})
	}
}

func TestMemberRefs(t *testing.T) {
	ctx := context.Background()
	var diags diag.Diagnostics
	set := setOfStrings(ctx, memberType{}, []string{"trk1", "24"}, &diags)
	got := memberRefs(ctx, set, &diags)
	if diags.HasError() {
		t.Fatalf("diagnostics: %v", diags)
	}
	// Set iteration order is not guaranteed; compare as a set.
	want := map[string]bool{"Trk1": true, "24": true}
	if len(got) != len(want) {
		t.Fatalf("memberRefs = %v, want %v", got, want)
	}
	for _, r := range got {
		if !want[r] {
			t.Fatalf("memberRefs = %v, want %v", got, want)
		}
	}
}

func TestSetOfStringsNilIsEmpty(t *testing.T) {
	ctx := context.Background()
	var diags diag.Diagnostics
	s := setOfStrings(ctx, memberType{}, nil, &diags)
	if s.IsNull() || len(s.Elements()) != 0 {
		t.Fatalf("setOfStrings(nil) = %v, want empty set", s)
	}
	if got := stringsFromSet(ctx, types.SetNull(types.StringType), &diags); !reflect.DeepEqual(got, []string{}) {
		t.Fatalf("stringsFromSet(null) = %v, want []", got)
	}
}
