package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*staticRouteResource)(nil)
	_ resource.ResourceWithImportState = (*staticRouteResource)(nil)
)

type staticRouteResource struct {
	cfg *Config
}

type staticRouteModel struct {
	ID          types.String `tfsdk:"id"`
	Destination types.String `tfsdk:"destination"`
	NextHop     types.String `tfsdk:"next_hop"`
}

// NewStaticRouteResource returns the aoss_static_route resource.
func NewStaticRouteResource() resource.Resource {
	return &staticRouteResource{}
}

func validateDestination(s string) error {
	_, err := client.ParseDestination(s)
	return err
}

func validateNextHop(s string) error {
	hop, err := client.ParseNextHop(s)
	if err != nil {
		return err
	}
	if hop != s {
		// Keep configuration in the canonical spelling the switch reports,
		// so state never differs from config.
		return fmt.Errorf("%q must be written as %q", s, hop)
	}
	return nil
}

func (r *staticRouteResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_static_route"
}

func (r *staticRouteResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages one IPv4 static route (`ip route <network> <mask> <next-hop>`). " +
			"A destination may have several routes with different next hops. Changing either attribute replaces the route. " +
			"Route options such as metric or distance are not managed; a route that has them is still read and can be deleted.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The destination and next hop, joined by a comma (\"0.0.0.0/0,192.0.2.1\"). This is also the import id.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"destination": schema.StringAttribute{
				Required:    true,
				Description: "The destination network in CIDR form, such as \"0.0.0.0/0\" or \"10.0.0.0/8\". Host bits must be zero.",
				Validators: []validator.String{
					stringFunc{desc: "must be an IPv4 network in CIDR form", check: validateDestination},
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"next_hop": schema.StringAttribute{
				Required:    true,
				Description: "The gateway IPv4 address, or \"blackhole\" (drop silently) or \"reject\" (drop and return ICMP unreachable).",
				Validators: []validator.String{
					stringFunc{desc: "must be an IPv4 address, \"blackhole\" or \"reject\"", check: validateNextHop},
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
		},
	}
}

func (r *staticRouteResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

// ImportState accepts "<destination>,<next-hop>".
func (r *staticRouteResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if _, err := parseRouteID(req.ID); err != nil {
		resp.Diagnostics.AddError("Invalid import id", err.Error())
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// parseRouteID parses a route id, "<destination>,<next-hop>".
func parseRouteID(id string) (client.StaticRoute, error) {
	dest, hop, ok := strings.Cut(id, ",")
	if !ok {
		return client.StaticRoute{}, fmt.Errorf("route id %q must be \"<destination>,<next-hop>\", such as \"0.0.0.0/0,192.0.2.1\"", id)
	}
	p, err := client.ParseDestination(dest)
	if err != nil {
		return client.StaticRoute{}, fmt.Errorf("route id %q: %w", id, err)
	}
	h, err := client.ParseNextHop(hop)
	if err != nil {
		return client.StaticRoute{}, fmt.Errorf("route id %q: %w", id, err)
	}
	return client.StaticRoute{Destination: p, NextHop: h}, nil
}

// findRoute reports whether the running config has a route matching
// want's destination and next hop.
func findRoute(ctx context.Context, cl *session, want client.StaticRoute) (bool, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return false, err
	}
	routes, err := client.ParseRunningConfigRoutes(output)
	if err != nil {
		return false, err
	}
	for _, rt := range routes {
		if rt.Key() == want.Key() {
			return true, nil
		}
	}
	return false, nil
}

func (r *staticRouteResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m staticRouteModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	route, err := parseRouteID(m.Destination.ValueString() + "," + m.NextHop.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid route", err.Error())
		return
	}
	err = useSwitch(ctx, r.cfg, func(cl *session) error {
		return cl.SendConfig(ctx, client.RouteCommand(route))
	})
	if err != nil {
		resp.Diagnostics.AddError("Error adding static route", err.Error())
		return
	}
	m.ID = types.StringValue(route.Key())
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Update is never called with a change, since every attribute requires
// replacement; it only stores the plan.
func (r *staticRouteResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m staticRouteModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *staticRouteResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m staticRouteModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	route, err := parseRouteID(m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid resource id", err.Error())
		return
	}
	var found bool
	err = useSwitch(ctx, r.cfg, func(cl *session) error {
		var err error
		found, err = findRoute(ctx, cl, route)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading static route", err.Error())
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	m = staticRouteModel{
		ID:          types.StringValue(route.Key()),
		Destination: types.StringValue(route.Destination.String()),
		NextHop:     types.StringValue(route.NextHop),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *staticRouteResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m staticRouteModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	route, err := parseRouteID(m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid resource id", err.Error())
		return
	}
	err = useSwitch(ctx, r.cfg, func(cl *session) error {
		found, err := findRoute(ctx, cl, route)
		if err != nil || !found {
			// Already gone: the delete is idempotent.
			return err
		}
		if err := cl.SendConfig(ctx, "no "+client.RouteCommand(route)); err != nil {
			return err
		}
		still, err := findRoute(ctx, cl, route)
		if err != nil {
			return err
		}
		if still {
			return fmt.Errorf("static route %s still present after delete", route.Key())
		}
		return nil
	})
	if err != nil {
		resp.Diagnostics.AddError("Error removing static route", err.Error())
	}
}
