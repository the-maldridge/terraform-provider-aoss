package provider

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*interfaceResource)(nil)
	_ resource.ResourceWithImportState = (*interfaceResource)(nil)
)

type interfaceResource struct {
	cfg *Config
}

type interfaceModel struct {
	ID        types.String `tfsdk:"id"`
	Interface types.Int64  `tfsdk:"interface"`
	Name      types.String `tfsdk:"name"`
	Shutdown  types.Bool   `tfsdk:"shutdown"`
}

// NewInterfaceResource returns the aoss_interface resource.
func NewInterfaceResource() resource.Resource {
	return &interfaceResource{}
}

// portValidator bounds a physical port number.
func portValidator() validator.Int64 {
	return int64validator.Between(1, client.MaxPort)
}

func (r *interfaceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_interface"
}

func (r *interfaceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a single physical port's interface configuration block: its name and shutdown state.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The interface (port) number, as a string.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"interface": schema.Int64Attribute{
				Required:    true,
				Description: fmt.Sprintf("The interface (port) number, between 1 and %d.", client.MaxPort),
				Validators:  []validator.Int64{portValidator()},
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.RequiresReplace(),
				},
			},
			"name": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "The name to assign to the port; empty for the default (no configured name).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"shutdown": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				Description: "Whether the port is administratively shut down.",
			},
		},
	}
}

func (r *interfaceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *interfaceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// readInterfaces fetches the effective per-port configuration from the
// running configuration.
func readInterfaces(ctx context.Context, cl *client.Client) (map[int]client.InterfaceConfig, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return nil, err
	}
	return client.ParseRunningConfigInterfaces(output)
}

// portExists reports whether port is a physical port present on this
// chassis, per the "show interfaces" summary.
func portExists(ctx context.Context, cl *client.Client, port int) (bool, error) {
	output, err := cl.Show(ctx, "show interfaces")
	if err != nil {
		return false, err
	}
	ports, err := client.ParseInterfaces(output)
	if err != nil {
		return false, err
	}
	want := strconv.Itoa(port)
	for _, p := range ports {
		if p.Port == want {
			return true, nil
		}
	}
	return false, nil
}

// write moves the port to the planned configuration. When isNew is true
// the port is assumed unconfigured, as the SDKv2 provider did on create.
func (r *interfaceResource) write(ctx context.Context, m *interfaceModel, isNew bool) error {
	id := int(m.Interface.ValueInt64())
	if m.Name.IsUnknown() {
		// Unset on create: the port gets no configured name.
		m.Name = types.StringValue("")
	}
	desired := &client.InterfaceConfig{
		Port:     id,
		Name:     m.Name.ValueString(),
		Shutdown: m.Shutdown.ValueBool(),
	}
	err := useSwitch(ctx, r.cfg, func(cl *client.Client) error {
		var current *client.InterfaceConfig
		if !isNew {
			ifaces, err := readInterfaces(ctx, cl)
			if err != nil {
				return err
			}
			if iface, ok := ifaces[id]; ok {
				current = &iface
			}
		}
		block := client.BuildInterfaceConfig(current, desired)
		if block == "" {
			return nil
		}
		_, err := cl.SendConfig(ctx, block)
		return err
	})
	if err != nil {
		return err
	}
	m.ID = types.StringValue(strconv.Itoa(id))
	return nil
}

func (r *interfaceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m interfaceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m, true); err != nil {
		resp.Diagnostics.AddError("Error configuring interface", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *interfaceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m interfaceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m, false); err != nil {
		resp.Diagnostics.AddError("Error configuring interface", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *interfaceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m interfaceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, err := strconv.Atoi(m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid resource id",
			fmt.Sprintf("resource id %q is not a port number: %s", m.ID.ValueString(), err))
		return
	}

	var (
		exists bool
		iface  client.InterfaceConfig
	)
	err = useSwitch(ctx, r.cfg, func(cl *client.Client) error {
		var err error
		exists, err = portExists(ctx, cl, id)
		if err != nil || !exists {
			return err
		}
		ifaces, err := readInterfaces(ctx, cl)
		if err != nil {
			return err
		}
		iface = ifaces[id]
		return nil
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading interface", err.Error())
		return
	}
	if !exists {
		// The port is not present on this chassis; treat as absent so
		// refresh or import of a removed port does not error.
		resp.State.RemoveResource(ctx)
		return
	}
	m = interfaceModel{
		ID:        types.StringValue(strconv.Itoa(id)),
		Interface: types.Int64Value(int64(id)),
		Name:      types.StringValue(iface.Name),
		Shutdown:  types.BoolValue(iface.Shutdown),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// buildInterfaceDeleteBlock returns the configuration that clears the
// port's name and shutdown state, removing its `interface <n>` block from
// the running configuration. It returns "" when there is nothing to clear.
func buildInterfaceDeleteBlock(port int, current *client.InterfaceConfig) string {
	var lines []string
	if current.Name != "" {
		lines = append(lines, "no name")
	}
	if current.Shutdown {
		lines = append(lines, "enable")
	}
	if len(lines) == 0 {
		return ""
	}
	return fmt.Sprintf("interface %d\n%s\nexit", port, strings.Join(lines, "\n"))
}

func (r *interfaceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m interfaceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, err := strconv.Atoi(m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid resource id",
			fmt.Sprintf("resource id %q is not a port number: %s", m.ID.ValueString(), err))
		return
	}
	err = useSwitch(ctx, r.cfg, func(cl *client.Client) error {
		ifaces, err := readInterfaces(ctx, cl)
		if err != nil {
			return err
		}
		iface, ok := ifaces[id]
		if !ok {
			// No interface configuration to remove; the delete is
			// idempotent.
			return nil
		}
		block := buildInterfaceDeleteBlock(id, &iface)
		if block == "" {
			return nil
		}
		if _, err := cl.SendConfig(ctx, block); err != nil {
			return err
		}
		// Verify the configuration is actually gone before reporting
		// success.
		after, err := readInterfaces(ctx, cl)
		if err != nil {
			return err
		}
		if _, stillThere := after[id]; stillThere {
			return fmt.Errorf("interface %d still has configuration after delete", id)
		}
		return nil
	})
	if err != nil {
		resp.Diagnostics.AddError("Error removing interface configuration", err.Error())
	}
}
