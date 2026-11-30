package provider

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*stpPortResource)(nil)
	_ resource.ResourceWithImportState = (*stpPortResource)(nil)
)

type stpPortResource struct {
	cfg *Config
}

type stpPortModel struct {
	ID       types.String `tfsdk:"id"`
	Port     memberValue  `tfsdk:"port"`
	Priority types.Int64  `tfsdk:"priority"`
}

// NewSpanningTreePortResource returns the aoss_spanning_tree_port
// resource.
func NewSpanningTreePortResource() resource.Resource {
	return &stpPortResource{}
}

func (r *stpPortResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_spanning_tree_port"
}

func (r *stpPortResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages the spanning-tree port priority of one port or trunk (`spanning-tree <port> priority <n>`). " +
			"Destroying the resource restores the default priority. " +
			"This does not enable spanning tree itself; the priority only takes effect where spanning tree is running.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The canonical port or trunk name (\"24\", \"Trk1\"). This is also the import id.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"port": schema.StringAttribute{
				CustomType:  memberType{},
				Required:    true,
				Description: "The port number or trunk name of the form Trk<N>. Changing it moves the setting to another port.",
				Validators: []validator.String{
					stringFunc{desc: "must be a port number or a trunk name of the form Trk<N>", check: validateMember},
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"priority": schema.Int64Attribute{
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(client.DefaultSTPPortPriority),
				Description: fmt.Sprintf("The port priority, 0-%d; the switch multiplies it by 16. Lower values are preferred. Default %d.", client.MaxSTPPortPriority, client.DefaultSTPPortPriority),
				Validators: []validator.Int64{
					int64validator.Between(0, client.MaxSTPPortPriority),
				},
			},
		},
	}
}

func (r *stpPortResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *stpPortResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	ref, err := client.ParseMember(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import id", "the import id must be a port number or trunk name: "+err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), ref)...)
}

// memberExists reports whether a port or trunk exists on the switch.
func memberExists(ctx context.Context, cl *session, ref string) (bool, error) {
	if n, ok := client.TrunkNumber(ref); ok {
		trunks, err := readTrunks(ctx, cl)
		if err != nil {
			return false, err
		}
		_, ok := trunks["trk"+strconv.Itoa(n)]
		return ok, nil
	}
	port, err := strconv.Atoi(ref)
	if err != nil {
		return false, fmt.Errorf("aoss: invalid member %q", ref)
	}
	return portExists(ctx, cl, port)
}

func readSTPPortPriority(ctx context.Context, cl *session, ref string) (int, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return 0, err
	}
	priorities, err := client.ParseRunningConfigSTPPortPriorities(output)
	if err != nil {
		return 0, err
	}
	return client.STPPortPriority(priorities, ref), nil
}

// setPriority sets ref's priority and confirms it by reading it back.
func (r *stpPortResource) setPriority(ctx context.Context, ref string, priority int) error {
	return useSwitch(ctx, r.cfg, func(cl *session) error {
		current, err := readSTPPortPriority(ctx, cl, ref)
		if err != nil {
			return err
		}
		if current == priority {
			return nil
		}
		if err := cl.SendConfig(ctx, client.STPPortPriorityCommand(ref, priority)); err != nil {
			return err
		}
		after, err := readSTPPortPriority(ctx, cl, ref)
		if err != nil {
			return err
		}
		if after != priority {
			return fmt.Errorf("spanning-tree priority of %s is %d on the switch after the change, want %d", ref, after, priority)
		}
		return nil
	})
}

func (r *stpPortResource) write(ctx context.Context, m *stpPortModel) error {
	ref, err := client.ParseMember(m.Port.ValueString())
	if err != nil {
		return err
	}
	if err := r.setPriority(ctx, ref, int(m.Priority.ValueInt64())); err != nil {
		return err
	}
	m.ID = types.StringValue(ref)
	return nil
}

func (r *stpPortResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m stpPortModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("Error setting spanning-tree port priority", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *stpPortResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m stpPortModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("Error setting spanning-tree port priority", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *stpPortResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m stpPortModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ref, err := client.ParseMember(m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid resource id", err.Error())
		return
	}
	var (
		exists   bool
		priority int
	)
	err = useSwitch(ctx, r.cfg, func(cl *session) error {
		var err error
		if exists, err = memberExists(ctx, cl, ref); err != nil || !exists {
			return err
		}
		priority, err = readSTPPortPriority(ctx, cl, ref)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading spanning-tree port priority", err.Error())
		return
	}
	if !exists {
		// The port or trunk is gone, and its setting with it.
		resp.State.RemoveResource(ctx)
		return
	}
	// Keep the configured spelling ("trk1") when it names the same
	// member; on import only the id is known.
	port := m.Port
	if p, err := client.ParseMember(port.ValueString()); port.IsNull() || port.IsUnknown() || err != nil || p != ref {
		port = memberValue{types.StringValue(ref)}
	}
	m = stpPortModel{
		ID:       types.StringValue(ref),
		Port:     port,
		Priority: types.Int64Value(int64(priority)),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *stpPortResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m stpPortModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ref, err := client.ParseMember(m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid resource id", err.Error())
		return
	}
	if err := r.setPriority(ctx, ref, client.DefaultSTPPortPriority); err != nil {
		resp.Diagnostics.AddError("Error restoring spanning-tree port priority", err.Error())
	}
}
