package provider

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*vlanResource)(nil)
	_ resource.ResourceWithImportState = (*vlanResource)(nil)
)

type vlanResource struct {
	cfg *Config
}

type vlanModel struct {
	ID       types.String `tfsdk:"id"`
	VLANID   types.Int64  `tfsdk:"vlan_id"`
	Name     types.String `tfsdk:"name"`
	Tagged   types.Set    `tfsdk:"tagged"`
	Untagged types.Set    `tfsdk:"untagged"`
	DHCP     types.Bool   `tfsdk:"dhcp"`
}

// NewVLANResource returns the aoss_vlan resource.
func NewVLANResource() resource.Resource {
	return &vlanResource{}
}

// validateMember checks a VLAN member reference: a port number or a trunk
// name of the form Trk<N>.
func validateMember(s string) error {
	if _, err := client.ParseMember(s); err != nil {
		return fmt.Errorf("%q must be a port number or a trunk name of the form Trk<N>", s)
	}
	return nil
}

// memberSetAttribute is the schema shared by the tagged and untagged
// member sets. Leaving the set unset means "no members of this kind",
// which the empty-set default makes explicit in the plan. Elements are
// memberType, so "trk1" and "Trk1" are the same member (see
// member_type.go).
func memberSetAttribute(desc string) schema.SetAttribute {
	return schema.SetAttribute{
		ElementType: memberType{},
		Optional:    true,
		Computed:    true,
		Default:     setdefault.StaticValue(types.SetValueMust(memberType{}, []attr.Value{})),
		Description: desc,
		Validators: []validator.Set{
			setvalidator.ValueStringsAre(stringFunc{
				desc:  "must be a port number or a trunk name of the form Trk<N>",
				check: validateMember,
			}),
			uniqueMembers{},
		},
	}
}

func (r *vlanResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vlan"
}

func (r *vlanResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a VLAN and its member ports and trunk circuits. VLAN 1, the default VLAN, cannot be deleted: destroying it only removes it from state.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The VLAN identifier, as a string.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"vlan_id": schema.Int64Attribute{
				Required:    true,
				Description: "The VLAN identifier.",
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.RequiresReplace(),
				},
			},
			"name": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "The VLAN name, as shown in the running configuration.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"tagged":   memberSetAttribute("The tagged members of the VLAN: port numbers and/or trunk circuit names of the form Trk<N>."),
			"untagged": memberSetAttribute("The untagged members of the VLAN: port numbers and/or trunk circuit names of the form Trk<N>."),
			"dhcp": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				Description: "Whether the VLAN interface obtains its IP address via DHCP. The switch records the setting as \"ip address dhcp\".",
			},
		},
	}
}

func (r *vlanResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *vlanResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// memberRefs returns the canonical member references in s. The values
// already passed validateMember, so parsing cannot fail.
func memberRefs(ctx context.Context, s types.Set, diags *diag.Diagnostics) []string {
	raw := stringsFromSet(ctx, s, diags)
	refs := make([]string, 0, len(raw))
	for _, v := range raw {
		ref, _ := client.ParseMember(v)
		refs = append(refs, ref)
	}
	return refs
}

// readVLANs fetches the effective per-VLAN state from the running
// configuration.
func readVLANs(ctx context.Context, cl *session) (map[int]client.VLANConfig, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return nil, err
	}
	return client.ParseRunningConfigVLANs(output)
}

// defaultVLAN is the switch's default VLAN. It always exists and the
// switch refuses to delete it.
const defaultVLAN = 1

// write moves the VLAN to the planned configuration. When isNew is true
// the VLAN is assumed absent, as the SDKv2 provider did on create, except
// for the default VLAN, which always exists: its current membership is
// read so the change is computed against what is really there.
func (r *vlanResource) write(ctx context.Context, m *vlanModel, isNew bool, diags *diag.Diagnostics) {
	id := int(m.VLANID.ValueInt64())
	if id == defaultVLAN {
		isNew = false
	}
	if m.Name.IsUnknown() {
		// Unset on create: the switch assigns its default name, which the
		// next refresh records.
		m.Name = types.StringValue("")
	}
	desired := &client.VLANConfig{
		ID:       id,
		Name:     m.Name.ValueString(),
		Tagged:   memberRefs(ctx, m.Tagged, diags),
		Untagged: memberRefs(ctx, m.Untagged, diags),
		DHCP:     m.DHCP.ValueBool(),
	}
	if diags.HasError() {
		return
	}
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		var current *client.VLANConfig
		if !isNew {
			vlans, err := readVLANs(ctx, cl)
			if err != nil {
				return err
			}
			if vlan, ok := vlans[id]; ok {
				current = &vlan
			}
		}
		block := client.BuildVLANConfig(current, desired)
		if block == "" {
			return nil
		}
		err := cl.SendConfig(ctx, block)
		return err
	})
	if err != nil {
		diags.AddError("Error configuring VLAN", err.Error())
		return
	}
	m.ID = types.StringValue(strconv.Itoa(id))
}

func (r *vlanResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m vlanModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.write(ctx, &m, true, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *vlanResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m vlanModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.write(ctx, &m, false, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *vlanResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m vlanModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, err := strconv.Atoi(m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid resource id",
			fmt.Sprintf("resource id %q is not a VLAN id: %s", m.ID.ValueString(), err))
		return
	}
	var vlans map[int]client.VLANConfig
	err = useSwitch(ctx, r.cfg, func(cl *session) error {
		var err error
		vlans, err = readVLANs(ctx, cl)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading VLAN", err.Error())
		return
	}
	vlan, ok := vlans[id]
	if !ok {
		// The VLAN block is gone from the running config; treat as
		// absent so refresh of a removed resource does not error.
		resp.State.RemoveResource(ctx)
		return
	}
	m = vlanModel{
		ID:       types.StringValue(strconv.Itoa(id)),
		VLANID:   types.Int64Value(int64(id)),
		Name:     types.StringValue(vlan.Name),
		Tagged:   setOfStrings(ctx, memberType{}, vlan.Tagged, &resp.Diagnostics),
		Untagged: setOfStrings(ctx, memberType{}, vlan.Untagged, &resp.Diagnostics),
		DHCP:     types.BoolValue(vlan.DHCP),
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *vlanResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m vlanModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, err := strconv.Atoi(m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid resource id",
			fmt.Sprintf("resource id %q is not a VLAN id: %s", m.ID.ValueString(), err))
		return
	}
	if id == defaultVLAN {
		// The switch refuses "no vlan 1". Drop the resource from state and
		// leave the VLAN, and its membership, as it is on the switch.
		resp.Diagnostics.AddWarning("Default VLAN not deleted",
			"VLAN 1 is the switch's default VLAN and cannot be deleted. It has been removed from Terraform state and left unchanged on the switch.")
		return
	}
	err = useSwitch(ctx, r.cfg, func(cl *session) error {
		vlans, err := readVLANs(ctx, cl)
		if err != nil {
			return err
		}
		vlan, ok := vlans[id]
		if !ok {
			// The VLAN is already gone from the running config; the
			// delete is idempotent.
			return nil
		}
		if err := cl.RemoveVLAN(ctx, id, client.NeedsVLANDeleteConfirm(vlan)); err != nil {
			return err
		}
		// The confirmation path can trip a device failure indicator
		// without failing the delete (and a stale read can mask a real
		// failure), so verify the VLAN is actually gone before reporting
		// success.
		after, err := readVLANs(ctx, cl)
		if err != nil {
			return err
		}
		if _, still := after[id]; still {
			return fmt.Errorf("aoss_vlan %d still present after delete", id)
		}
		return nil
	})
	if err != nil {
		resp.Diagnostics.AddError("Error removing VLAN", err.Error())
	}
}
