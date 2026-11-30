package provider

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"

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
	_ resource.ResourceWithConfigure   = (*igmpResource)(nil)
	_ resource.ResourceWithImportState = (*igmpResource)(nil)
)

// igmpID is the fixed id of the singleton resource.
const igmpID = "igmp"

type igmpResource struct {
	cfg *Config
}

type igmpModel struct {
	ID            types.String `tfsdk:"id"`
	FilterUnknown types.Bool   `tfsdk:"filter_unknown_multicast"`
	VLANs         types.Set    `tfsdk:"vlans"`
}

// NewIGMPResource returns the aoss_igmp resource.
func NewIGMPResource() resource.Resource {
	return &igmpResource{}
}

func (r *igmpResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_igmp"
}

func (r *igmpResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages IGMP: the VLANs with IGMP enabled (`ip igmp`) and whether unknown multicast is filtered (`igmp filter-unknown-mcast`). Declare it once per switch. " +
			"Each VLAN must already exist; configuring IGMP on a VLAN would otherwise create it. " +
			"Per-VLAN sub-settings (querier, static groups, per-port forward/blocked/fastleave) are not managed. " +
			"Destroying the resource turns the filter off and disables IGMP on every VLAN.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Always \"" + igmpID + "\".",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"filter_unknown_multicast": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				Description: "Whether multicast for groups no port has joined is dropped instead of flooded (`igmp filter-unknown-mcast`). Default false, the switch default.",
			},
			"vlans": schema.SetAttribute{
				ElementType: types.Int64Type,
				Optional:    true,
				Computed:    true,
				Default:     setdefault.StaticValue(types.SetValueMust(types.Int64Type, []attr.Value{})),
				Description: "The VLANs with IGMP enabled. Each must exist on the switch. Default none.",
				Validators: []validator.Set{
					setvalidator.ValueInt64sAre(vlanIDValidator()),
				},
			},
		},
	}
}

func (r *igmpResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *igmpResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), igmpID)...)
}

func readIGMP(ctx context.Context, cl *session) (client.IGMP, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return client.IGMP{}, err
	}
	return client.ParseRunningConfigIGMP(output)
}

func desiredIGMP(ctx context.Context, m igmpModel, diags *diag.Diagnostics) client.IGMP {
	var ids []int64
	if !m.VLANs.IsNull() && !m.VLANs.IsUnknown() {
		diags.Append(m.VLANs.ElementsAs(ctx, &ids, false)...)
	}
	vlans := make([]int, 0, len(ids))
	for _, id := range ids {
		vlans = append(vlans, int(id))
	}
	sort.Ints(vlans)
	return client.IGMP{FilterUnknown: m.FilterUnknown.ValueBool(), VLANs: vlans}
}

// apply moves the switch to desired and confirms it by reading it back.
func (r *igmpResource) apply(ctx context.Context, desired client.IGMP) error {
	return useSwitch(ctx, r.cfg, func(cl *session) error {
		current, err := readIGMP(ctx, cl)
		if err != nil {
			return err
		}
		// `vlan <id>` creates a missing VLAN, so a typo here would
		// quietly add one. Only adding IGMP needs the check.
		add, _ := client.IntDiff(current.VLANs, desired.VLANs)
		if len(add) > 0 {
			vlans, err := readVLANs(ctx, cl)
			if err != nil {
				return err
			}
			var missing []string
			for _, id := range add {
				if _, ok := vlans[id]; !ok {
					missing = append(missing, strconv.Itoa(id))
				}
			}
			if len(missing) > 0 {
				return fmt.Errorf("VLAN %s does not exist on the switch; create it first (for example with aoss_vlan and depends_on)", strings.Join(missing, ", "))
			}
		}
		block := client.BuildIGMPConfig(current, desired)
		if block == "" {
			return nil
		}
		if err := cl.SendConfig(ctx, block); err != nil {
			return err
		}
		after, err := readIGMP(ctx, cl)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(after, desired) {
			return fmt.Errorf("IGMP on the switch is %+v after the change, want %+v", after, desired)
		}
		return nil
	})
}

func (r *igmpResource) write(ctx context.Context, plan tfsdkGetter, state tfsdkSetter, diags *diag.Diagnostics) {
	var m igmpModel
	diags.Append(plan.Get(ctx, &m)...)
	if diags.HasError() {
		return
	}
	desired := desiredIGMP(ctx, m, diags)
	if diags.HasError() {
		return
	}
	if err := r.apply(ctx, desired); err != nil {
		diags.AddError("Error configuring IGMP", err.Error())
		return
	}
	m.ID = types.StringValue(igmpID)
	diags.Append(state.Set(ctx, &m)...)
}

func (r *igmpResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *igmpResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *igmpResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var s client.IGMP
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		var err error
		s, err = readIGMP(ctx, cl)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading IGMP", err.Error())
		return
	}
	ids := make([]int64, 0, len(s.VLANs))
	for _, id := range s.VLANs {
		ids = append(ids, int64(id))
	}
	vlans, d := types.SetValueFrom(ctx, types.Int64Type, ids)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	m := igmpModel{
		ID:            types.StringValue(igmpID),
		FilterUnknown: types.BoolValue(s.FilterUnknown),
		VLANs:         vlans,
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *igmpResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	if err := r.apply(ctx, client.IGMP{VLANs: []int{}}); err != nil {
		resp.Diagnostics.AddError("Error turning off IGMP", err.Error())
	}
}
