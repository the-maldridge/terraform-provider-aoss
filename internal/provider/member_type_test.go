package provider

import (
	"context"
	"sort"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestMemberSemanticEquals(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"trk1", "Trk1", true},
		{"TRK1", "Trk1", true},
		{"024", "24", true},
		{"24", "24", true},
		{"Trk1", "Trk2", false},
		{"1", "Trk1", false},
		{"bogus", "bogus", true},
		{"bogus", "Bogus", false},
	}
	for _, tc := range tests {
		got, diags := memberValue{types.StringValue(tc.a)}.StringSemanticEquals(context.Background(), memberValue{types.StringValue(tc.b)})
		if diags.HasError() {
			t.Fatalf("%q vs %q: %v", tc.a, tc.b, diags)
		}
		if got != tc.want {
			t.Errorf("%q vs %q = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// readOnlyProvider serves a single resource whose Read always reports the
// members in read, so tests can drive the framework's real ReadResource
// path (including semantic equality) without a switch.
type readOnlyProvider struct{ read []string }

func (p *readOnlyProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "test"
}
func (p *readOnlyProvider) Schema(context.Context, provider.SchemaRequest, *provider.SchemaResponse) {
}
func (p *readOnlyProvider) Configure(context.Context, provider.ConfigureRequest, *provider.ConfigureResponse) {
}
func (p *readOnlyProvider) DataSources(context.Context) []func() datasource.DataSource { return nil }
func (p *readOnlyProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{func() resource.Resource { return &readOnlyResource{read: p.read} }}
}

type readOnlyResource struct{ read []string }

type readOnlyModel struct {
	Members types.Set `tfsdk:"members"`
}

func (r *readOnlyResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "test_members"
}
func (r *readOnlyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{Attributes: map[string]schema.Attribute{
		"members": memberSetAttribute("test"),
	}}
}
func (r *readOnlyResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	m := readOnlyModel{Members: setOfStrings(ctx, memberType{}, r.read, &resp.Diagnostics)}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
func (r *readOnlyResource) Create(context.Context, resource.CreateRequest, *resource.CreateResponse) {
}
func (r *readOnlyResource) Update(context.Context, resource.UpdateRequest, *resource.UpdateResponse) {
}
func (r *readOnlyResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

// TestMemberSetReadKeepsPriorSpelling runs ReadResource through the
// framework server: when the switch reports canonical spellings that are
// semantically equal to the prior state, the prior spelling must survive,
// otherwise config "trk1" vs state "Trk1" diffs on every plan.
func TestMemberSetReadKeepsPriorSpelling(t *testing.T) {
	tests := map[string]struct {
		prior, read, want []string
	}{
		"case differs":        {prior: []string{"trk1", "24"}, read: []string{"Trk1", "24"}, want: []string{"24", "trk1"}},
		"leading zero":        {prior: []string{"024"}, read: []string{"24"}, want: []string{"024"}},
		"real change":         {prior: []string{"trk1"}, read: []string{"Trk2"}, want: []string{"Trk2"}},
		"member added":        {prior: []string{"trk1"}, read: []string{"Trk1", "5"}, want: []string{"5", "trk1"}},
		"canonical already":   {prior: []string{"Trk1"}, read: []string{"Trk1"}, want: []string{"Trk1"}},
		"member removed":      {prior: []string{"trk1", "5"}, read: []string{"Trk1"}, want: []string{"trk1"}},
		"empty prior and now": {prior: []string{}, read: nil, want: []string{}},
	}
	objType := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"members": tftypes.Set{ElementType: tftypes.String}}}
	toDV := func(t *testing.T, vals []string) *tfprotov6.DynamicValue {
		elems := make([]tftypes.Value, 0, len(vals))
		for _, v := range vals {
			elems = append(elems, tftypes.NewValue(tftypes.String, v))
		}
		obj := tftypes.NewValue(objType, map[string]tftypes.Value{
			"members": tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, elems),
		})
		dv, err := tfprotov6.NewDynamicValue(objType, obj)
		if err != nil {
			t.Fatalf("NewDynamicValue: %v", err)
		}
		return &dv
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			server, err := providerserver.NewProtocol6WithError(&readOnlyProvider{read: tc.read})()
			if err != nil {
				t.Fatalf("server: %v", err)
			}
			if _, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{}); err != nil {
				t.Fatalf("GetProviderSchema: %v", err)
			}
			resp, err := server.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
				TypeName:     "test_members",
				CurrentState: toDV(t, tc.prior),
			})
			if err != nil {
				t.Fatalf("ReadResource: %v", err)
			}
			for _, d := range resp.Diagnostics {
				t.Fatalf("diagnostic: %s: %s", d.Summary, d.Detail)
			}
			raw, err := resp.NewState.Unmarshal(objType)
			if err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			var attrs map[string]tftypes.Value
			if err := raw.As(&attrs); err != nil {
				t.Fatalf("As object: %v", err)
			}
			var elems []tftypes.Value
			if err := attrs["members"].As(&elems); err != nil {
				t.Fatalf("As set: %v", err)
			}
			got := make([]string, 0, len(elems))
			for _, e := range elems {
				var s string
				if err := e.As(&s); err != nil {
					t.Fatalf("As string: %v", err)
				}
				got = append(got, s)
			}
			sort.Strings(got)
			if len(got) != len(tc.want) {
				t.Fatalf("members = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("members = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestUniqueMembers(t *testing.T) {
	tests := map[string]struct {
		members []string
		wantErr string
	}{
		"distinct":           {members: []string{"24", "Trk1", "trk2"}},
		"trunk case":         {members: []string{"trk1", "Trk1"}, wantErr: "member Trk1 twice"},
		"port leading zero":  {members: []string{"24", "024"}, wantErr: "member 24 twice"},
		"invalid is skipped": {members: []string{"eth0", "24"}},
		"empty":              {members: []string{}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			var diags diag.Diagnostics
			set := setOfStrings(ctx, memberType{}, tc.members, &diags)
			if diags.HasError() {
				t.Fatalf("building set: %v", diags)
			}
			resp := &validator.SetResponse{}
			uniqueMembers{}.ValidateSet(ctx, validator.SetRequest{Path: path.Root("tagged"), ConfigValue: set}, resp)
			checkDiags(t, resp.Diagnostics, tc.wantErr != "", tc.wantErr)
		})
	}
	// Null and unknown sets are not validated.
	for _, s := range []types.Set{types.SetNull(memberType{}), types.SetUnknown(memberType{})} {
		resp := &validator.SetResponse{}
		uniqueMembers{}.ValidateSet(context.Background(), validator.SetRequest{Path: path.Root("tagged"), ConfigValue: s}, resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("validator ran on %v", s)
		}
	}
}
