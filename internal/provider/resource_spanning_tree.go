package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*stpResource)(nil)
	_ resource.ResourceWithImportState = (*stpResource)(nil)
)

// stpID is the fixed id of the singleton resource.
const stpID = "spanning-tree"

type stpResource struct {
	cfg *Config
}

type stpModel struct {
	ID       types.String `tfsdk:"id"`
	Enabled  types.Bool   `tfsdk:"enabled"`
	Priority types.Int64  `tfsdk:"priority"`
}

// NewSpanningTreeResource returns the aoss_spanning_tree resource.
func NewSpanningTreeResource() resource.Resource {
	return &stpResource{}
}

func (r *stpResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_spanning_tree"
}

func (r *stpResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages spanning tree switch-wide: whether it runs, and the bridge priority. Declare it once per switch. " +
			"Only the default MSTP mode is supported: changing the mode prompts and resets SSH sessions, so a switch in another mode is refused. " +
			"Enabling spanning tree makes ports re-converge, which can briefly interrupt traffic. " +
			"Per-port priorities are managed with `aoss_spanning_tree_port`. " +
			"Destroying the resource turns spanning tree off and restores the default priority.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Always \"" + stpID + "\".",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"enabled": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
				Description: "Whether spanning tree runs (`spanning-tree`). Default true.",
			},
			"priority": schema.Int64Attribute{
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(client.DefaultSTPPortPriority),
				Description: fmt.Sprintf("The bridge priority, 0-%d; the switch multiplies it by 4096. Lower values are preferred as root. Default %d.", client.MaxSTPPortPriority, client.DefaultSTPPortPriority),
				Validators: []validator.Int64{
					int64validator.Between(0, client.MaxSTPPortPriority),
				},
			},
		},
	}
}

func (r *stpResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *stpResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), stpID)...)
}

func readSTPGlobal(ctx context.Context, cl *session) (client.STPGlobal, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return client.STPGlobal{}, err
	}
	return client.ParseRunningConfigSTPGlobal(output)
}

// apply moves the switch to desired and confirms it by reading it back.
func (r *stpResource) apply(ctx context.Context, desired client.STPGlobal) error {
	return useSwitch(ctx, r.cfg, func(cl *session) error {
		current, err := readSTPGlobal(ctx, cl)
		if err != nil {
			return err
		}
		if current.Mode != client.STPModeMSTP {
			return fmt.Errorf("spanning tree is in %s mode; only %s is supported, and changing the mode resets SSH sessions, so change it on the switch (spanning-tree mode %s)", current.Mode, client.STPModeMSTP, client.STPModeMSTP)
		}
		desired.Mode = current.Mode
		block := client.BuildSTPGlobalConfig(current, desired)
		if block == "" {
			return nil
		}
		if err := cl.SendConfig(ctx, block); err != nil {
			return err
		}
		after, err := readSTPGlobal(ctx, cl)
		if err != nil {
			return err
		}
		if after != desired {
			return fmt.Errorf("spanning tree on the switch is %+v after the change, want %+v", after, desired)
		}
		return nil
	})
}

func (r *stpResource) write(ctx context.Context, plan tfsdkGetter, state tfsdkSetter, diags *diag.Diagnostics) {
	var m stpModel
	diags.Append(plan.Get(ctx, &m)...)
	if diags.HasError() {
		return
	}
	desired := client.STPGlobal{Enabled: m.Enabled.ValueBool(), Priority: int(m.Priority.ValueInt64())}
	if err := r.apply(ctx, desired); err != nil {
		diags.AddError("Error configuring spanning tree", err.Error())
		return
	}
	m.ID = types.StringValue(stpID)
	diags.Append(state.Set(ctx, &m)...)
}

func (r *stpResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *stpResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *stpResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var s client.STPGlobal
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		var err error
		s, err = readSTPGlobal(ctx, cl)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading spanning tree", err.Error())
		return
	}
	m := stpModel{
		ID:       types.StringValue(stpID),
		Enabled:  types.BoolValue(s.Enabled),
		Priority: types.Int64Value(int64(s.Priority)),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *stpResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	if err := r.apply(ctx, client.STPGlobal{Priority: client.DefaultSTPPortPriority}); err != nil {
		resp.Diagnostics.AddError("Error turning off spanning tree", err.Error())
	}
}
