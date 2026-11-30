package provider

import (
	"context"
	"fmt"
	"reflect"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*dhcpSnoopingResource)(nil)
	_ resource.ResourceWithImportState = (*dhcpSnoopingResource)(nil)
)

// dhcpSnoopingID is the fixed id of the singleton resource.
const dhcpSnoopingID = "dhcp-snooping"

type dhcpSnoopingResource struct {
	cfg *Config
}

type dhcpSnoopingModel struct {
	ID      types.String `tfsdk:"id"`
	Enabled types.Bool   `tfsdk:"enabled"`
	VLANs   types.Set    `tfsdk:"vlans"`
	Trusted types.Set    `tfsdk:"trusted_ports"`
}

// NewDHCPSnoopingResource returns the aoss_dhcp_snooping resource.
func NewDHCPSnoopingResource() resource.Resource {
	return &dhcpSnoopingResource{}
}

func (r *dhcpSnoopingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dhcp_snooping"
}

func (r *dhcpSnoopingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	trusted := memberSetAttribute("The ports and trunks trusted to carry DHCP server replies, such as the uplink toward the DHCP server: port numbers and/or trunk names of the form Trk<N>. Default none.")
	resp.Schema = schema.Schema{
		Description: "Manages DHCP snooping: whether it is enabled, the VLANs it inspects, and the trusted ports and trunks. Declare it once per switch. " +
			"When snooping is enabled, DHCP server replies arriving on untrusted ports are dropped, so list every port or trunk facing a legitimate DHCP server in trusted_ports. " +
			"Trust and VLANs are configured before snooping is enabled, and snooping is disabled before they are removed. " +
			"Destroying the resource disables snooping and removes its VLANs and trust.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Always \"" + dhcpSnoopingID + "\".",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"enabled": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
				Description: "Whether DHCP snooping is enabled globally (`dhcp-snooping`). Default true.",
			},
			"vlans": schema.SetAttribute{
				ElementType: types.Int64Type,
				Optional:    true,
				Computed:    true,
				Default:     setdefault.StaticValue(types.SetValueMust(types.Int64Type, []attr.Value{})),
				Description: "The VLANs to inspect (`dhcp-snooping vlan`). Default none.",
				Validators: []validator.Set{
					setvalidator.ValueInt64sAre(vlanIDValidator()),
				},
			},
			"trusted_ports": trusted,
		},
	}
}

func (r *dhcpSnoopingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *dhcpSnoopingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), dhcpSnoopingID)...)
}

func readDHCPSnooping(ctx context.Context, cl *session) (client.DHCPSnooping, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return client.DHCPSnooping{}, err
	}
	return client.ParseRunningConfigDHCPSnooping(output)
}

// desiredDHCPSnooping converts the plan to the client type, with trusted
// members in canonical form.
func desiredDHCPSnooping(ctx context.Context, m dhcpSnoopingModel, diags *diag.Diagnostics) client.DHCPSnooping {
	var ids []int64
	if !m.VLANs.IsNull() && !m.VLANs.IsUnknown() {
		diags.Append(m.VLANs.ElementsAs(ctx, &ids, false)...)
	}
	vlans := make([]int, 0, len(ids))
	for _, id := range ids {
		vlans = append(vlans, int(id))
	}
	sort.Ints(vlans)
	trusted := memberRefs(ctx, m.Trusted, diags)
	sort.Strings(trusted)
	return client.DHCPSnooping{Enabled: m.Enabled.ValueBool(), VLANs: vlans, Trusted: trusted}
}

// sameSnooping compares two configurations regardless of order.
func sameSnooping(a, b client.DHCPSnooping) bool {
	norm := func(s client.DHCPSnooping) client.DHCPSnooping {
		v := append([]int{}, s.VLANs...)
		sort.Ints(v)
		t := append([]string{}, s.Trusted...)
		sort.Strings(t)
		return client.DHCPSnooping{Enabled: s.Enabled, VLANs: v, Trusted: t}
	}
	return reflect.DeepEqual(norm(a), norm(b))
}

// apply moves the switch to desired and confirms the result by reading
// it back.
func (r *dhcpSnoopingResource) apply(ctx context.Context, desired client.DHCPSnooping) error {
	return useSwitch(ctx, r.cfg, func(cl *session) error {
		current, err := readDHCPSnooping(ctx, cl)
		if err != nil {
			return err
		}
		block := client.BuildDHCPSnoopingConfig(current, desired)
		if block == "" {
			return nil
		}
		if err := cl.SendConfig(ctx, block); err != nil {
			return err
		}
		after, err := readDHCPSnooping(ctx, cl)
		if err != nil {
			return err
		}
		if !sameSnooping(after, desired) {
			return fmt.Errorf("DHCP snooping on the switch is %+v after the change, want %+v", after, desired)
		}
		return nil
	})
}

func (r *dhcpSnoopingResource) write(ctx context.Context, plan tfsdkGetter, state tfsdkSetter, diags *diag.Diagnostics) {
	var m dhcpSnoopingModel
	diags.Append(plan.Get(ctx, &m)...)
	if diags.HasError() {
		return
	}
	desired := desiredDHCPSnooping(ctx, m, diags)
	if diags.HasError() {
		return
	}
	if err := r.apply(ctx, desired); err != nil {
		diags.AddError("Error configuring DHCP snooping", err.Error())
		return
	}
	m.ID = types.StringValue(dhcpSnoopingID)
	diags.Append(state.Set(ctx, &m)...)
}

func (r *dhcpSnoopingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *dhcpSnoopingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *dhcpSnoopingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var s client.DHCPSnooping
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		var err error
		s, err = readDHCPSnooping(ctx, cl)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading DHCP snooping", err.Error())
		return
	}
	ids := make([]int64, 0, len(s.VLANs))
	for _, id := range s.VLANs {
		ids = append(ids, int64(id))
	}
	vlans, d := types.SetValueFrom(ctx, types.Int64Type, ids)
	resp.Diagnostics.Append(d...)
	m := dhcpSnoopingModel{
		ID:      types.StringValue(dhcpSnoopingID),
		Enabled: types.BoolValue(s.Enabled),
		VLANs:   vlans,
		Trusted: setOfStrings(ctx, memberType{}, s.Trusted, &resp.Diagnostics),
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *dhcpSnoopingResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	if err := r.apply(ctx, client.DHCPSnooping{VLANs: []int{}, Trusted: []string{}}); err != nil {
		resp.Diagnostics.AddError("Error removing DHCP snooping", err.Error())
	}
}
