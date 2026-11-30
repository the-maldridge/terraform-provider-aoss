package provider

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var trunkNameRe = regexp.MustCompile(`^trk\d+$`)

var (
	_ resource.ResourceWithConfigure   = (*trunkResource)(nil)
	_ resource.ResourceWithImportState = (*trunkResource)(nil)
)

type trunkResource struct {
	cfg *Config
}

type trunkModel struct {
	ID    types.String `tfsdk:"id"`
	Name  types.String `tfsdk:"name"`
	Ports types.Set    `tfsdk:"ports"`
	Mode  types.String `tfsdk:"mode"`
}

// NewTrunkResource returns the aoss_trunk resource.
func NewTrunkResource() resource.Resource {
	return &trunkResource{}
}

// trunkNameValidator requires the trk<N> form.
func trunkNameValidator() validator.String {
	return stringvalidator.RegexMatches(trunkNameRe, "must be of the form trk<N>")
}

// trunkModeValidator restricts the trunk mode.
func trunkModeValidator() validator.String {
	return stringvalidator.OneOf("trunk", "lacp")
}

func (r *trunkResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_trunk"
}

func (r *trunkResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a trunk circuit: a named set of ports operating in trunk or LACP mode.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The trunk name.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"ports": schema.SetAttribute{
				ElementType: types.Int64Type,
				Required:    true,
				Description: "The switch ports that make up the trunk: a set of port numbers.",
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueInt64sAre(portValidator()),
				},
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "The trunk name; must be of the form trk<N>.",
				Validators:  []validator.String{trunkNameValidator()},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"mode": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("lacp"),
				Description: "The trunk mode: \"trunk\" or \"lacp\" (default).",
				Validators:  []validator.String{trunkModeValidator()},
			},
		},
	}
}

func (r *trunkResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *trunkResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// readTrunks fetches the effective per-trunk state from the running
// configuration.
func readTrunks(ctx context.Context, cl *client.Client) (map[string]client.TrunkConfig, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return nil, err
	}
	return client.ParseRunningConfigTrunks(output)
}

// trunkPortSet returns the ports as canonical, numerically sorted port
// references.
func trunkPortSet(nums []int64) []string {
	sorted := append([]int64(nil), nums...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	ports := make([]string, 0, len(sorted))
	for _, n := range sorted {
		ports = append(ports, strconv.FormatInt(n, 10))
	}
	return ports
}

// trunkReadPorts converts the parser's canonical port references to the
// ints the `ports` set holds.
func trunkReadPorts(ports []string) ([]int64, error) {
	nums := make([]int64, 0, len(ports))
	for _, p := range ports {
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("aoss: invalid port %q in trunk: %w", p, err)
		}
		nums = append(nums, n)
	}
	return nums, nil
}

// write moves the trunk to the planned configuration. When isNew is true
// the trunk is assumed absent, as the SDKv2 provider did on create.
func (r *trunkResource) write(ctx context.Context, m *trunkModel, isNew bool, diags *diag.Diagnostics) {
	name := m.Name.ValueString()
	var nums []int64
	diags.Append(m.Ports.ElementsAs(ctx, &nums, false)...)
	if diags.HasError() {
		return
	}
	desired := &client.TrunkConfig{
		Name:  name,
		Ports: trunkPortSet(nums),
		Mode:  m.Mode.ValueString(),
	}
	err := useSwitch(ctx, r.cfg, func(cl *client.Client) error {
		var current *client.TrunkConfig
		if !isNew {
			trunks, err := readTrunks(ctx, cl)
			if err != nil {
				return err
			}
			if t, ok := trunks[name]; ok {
				current = &t
			}
		}
		line := client.BuildTrunkConfig(current, desired)
		if line == "" {
			return nil
		}
		_, err := cl.SendConfig(ctx, line)
		return err
	})
	if err != nil {
		diags.AddError("Error configuring trunk", err.Error())
		return
	}
	m.ID = types.StringValue(name)
}

func (r *trunkResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m trunkModel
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

func (r *trunkResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m trunkModel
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

func (r *trunkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m trunkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var trunks map[string]client.TrunkConfig
	err := useSwitch(ctx, r.cfg, func(cl *client.Client) error {
		var err error
		trunks, err = readTrunks(ctx, cl)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading trunk", err.Error())
		return
	}
	trunk, ok := trunks[m.ID.ValueString()]
	if !ok {
		// The trunk line is gone from the running config; treat as
		// absent so refresh of a removed resource does not error.
		resp.State.RemoveResource(ctx)
		return
	}
	nums, err := trunkReadPorts(trunk.Ports)
	if err != nil {
		resp.Diagnostics.AddError("Error reading trunk", err.Error())
		return
	}
	ports, d := types.SetValueFrom(ctx, types.Int64Type, nums)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	m = trunkModel{
		ID:    types.StringValue(trunk.Name),
		Name:  types.StringValue(trunk.Name),
		Ports: ports,
		Mode:  types.StringValue(trunk.Mode),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *trunkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m trunkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := m.ID.ValueString()
	err := useSwitch(ctx, r.cfg, func(cl *client.Client) error {
		trunks, err := readTrunks(ctx, cl)
		if err != nil {
			return err
		}
		trunk, ok := trunks[name]
		if !ok {
			// The trunk is already gone from the running config; the
			// delete is idempotent.
			return nil
		}
		if _, err := cl.SendConfig(ctx, "no trunk "+client.FormatMemberRange(trunk.Ports)); err != nil {
			return err
		}
		// Verify the trunk is actually gone before reporting success.
		after, err := readTrunks(ctx, cl)
		if err != nil {
			return err
		}
		if _, stillThere := after[name]; stillThere {
			return fmt.Errorf("trunk %s still present after delete", name)
		}
		return nil
	})
	if err != nil {
		resp.Diagnostics.AddError("Error removing trunk", err.Error())
	}
}
