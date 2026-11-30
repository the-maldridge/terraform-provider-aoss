package provider

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var _ datasource.DataSourceWithConfigure = (*interfacesDataSource)(nil)

type interfacesDataSource struct {
	cfg *Config
}

type interfacesModel struct {
	ID         types.String         `tfsdk:"id"`
	Interfaces []interfaceListEntry `tfsdk:"interfaces"`
}

// interfaceListEntry is one element of the interfaces list. Plain Go
// types are enough because every field is always known.
type interfaceListEntry struct {
	Name     string `tfsdk:"name"`
	Number   int64  `tfsdk:"number"`
	Type     string `tfsdk:"type"`
	Shutdown bool   `tfsdk:"shutdown"`
	Running  bool   `tfsdk:"running"`
}

// interfaceState holds the administrative and link state of one physical
// port, read from its "show interface <port>" detail output.
type interfaceState struct {
	shutdown bool
	running  bool
}

// NewInterfacesDataSource returns the aoss_interfaces data source.
func NewInterfacesDataSource() datasource.DataSource {
	return &interfacesDataSource{}
}

func (d *interfacesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_interfaces"
}

func (d *interfacesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Provides information about the switch's interfaces: every physical port and every trunk circuit.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "A synthetic identifier derived from the number of interfaces.",
			},
			"interfaces": schema.ListNestedAttribute{
				Computed:    true,
				Description: "The switch interfaces: every physical port and every trunk circuit.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{
							Computed:    true,
							Description: "The interface name: the configured port name (empty when unconfigured) for physical ports, the trunk name (\"trk<N>\") for logical ones.",
						},
						"number": schema.Int64Attribute{
							Computed:    true,
							Description: "The interface number: the port number for physical ports, 0 for logical (trunk) interfaces.",
						},
						"type": schema.StringAttribute{
							Computed:    true,
							Description: "The interface type: \"physical\" for standalone ports, \"trunk-member\" for ports enslaved to a trunk, \"logical\" for trunk circuits.",
						},
						"shutdown": schema.BoolAttribute{
							Computed:    true,
							Description: "Whether the port is administratively shut down (the inverse of the port-enabled state); always false for logical interfaces.",
						},
						"running": schema.BoolAttribute{
							Computed:    true,
							Description: "Whether the link is up (the link status); for logical interfaces, true when at least one member port is running.",
						},
					},
				},
			},
		},
	}
}

func (d *interfacesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (d *interfacesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	var list []interfaceListEntry
	err := useSwitch(ctx, d.cfg, func(cl *client.Client) error {
		ifaceOut, err := cl.Show(ctx, "show interfaces")
		if err != nil {
			return err
		}
		ports, err := client.ParseInterfaces(ifaceOut)
		if err != nil {
			return err
		}

		cfgOut, err := cl.Show(ctx, "show running-config")
		if err != nil {
			return err
		}
		names, err := client.ParseRunningConfigInterfaces(cfgOut)
		if err != nil {
			return err
		}
		trunks, err := client.ParseRunningConfigTrunks(cfgOut)
		if err != nil {
			return err
		}

		states := make(map[int]interfaceState, len(ports))
		for _, p := range ports {
			out, err := cl.Show(ctx, "show interface "+p.Port)
			if err != nil {
				return fmt.Errorf("aoss: show interface %s: %w", p.Port, err)
			}
			detail, err := client.ParseInterfaceDetail(out)
			if err != nil {
				return err
			}
			st := interfaceState{
				running:  detail.LinkStatus == "Up",
				shutdown: strings.EqualFold(detail.PortEnabled, "No"),
			}
			if n, convErr := strconv.Atoi(p.Port); convErr == nil {
				states[n] = st
			}
		}

		list, err = buildInterfaceList(ports, names, trunks, states)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading interfaces", err.Error())
		return
	}
	m := interfacesModel{
		ID:         types.StringValue(fmt.Sprintf("interfaces-%d", len(list))),
		Interfaces: list,
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// interfaceTypeRank orders interface types: physical ports first, then
// trunk members, then logical trunk circuits.
func interfaceTypeRank(t string) int {
	switch t {
	case "physical":
		return 0
	case "trunk-member":
		return 1
	default:
		return 2
	}
}

// buildInterfaceList merges the parsed port summary, configured port
// names, trunk definitions, and per-port state into the data source's
// list, sorted by type, then number, then name.
func buildInterfaceList(
	ports []client.InterfaceCounters,
	names map[int]client.InterfaceConfig,
	trunks map[string]client.TrunkConfig,
	states map[int]interfaceState,
) ([]interfaceListEntry, error) {
	list := make([]interfaceListEntry, 0, len(ports)+len(trunks))
	for _, p := range ports {
		n, err := strconv.Atoi(p.Port)
		if err != nil {
			return nil, fmt.Errorf("aoss: invalid port %q in interface list: %w", p.Port, err)
		}
		typ := "physical"
		if p.Trunk != "" {
			typ = "trunk-member"
		}
		st := states[n]
		list = append(list, interfaceListEntry{
			Name:     names[n].Name,
			Number:   int64(n),
			Type:     typ,
			Shutdown: st.shutdown,
			Running:  st.running,
		})
	}
	for _, trunk := range trunks {
		running := false
		for _, ref := range trunk.Ports {
			n, err := strconv.Atoi(ref)
			if err != nil {
				continue
			}
			if st, ok := states[n]; ok && st.running {
				running = true
				break
			}
		}
		list = append(list, interfaceListEntry{
			Name:    trunk.Name,
			Number:  0,
			Type:    "logical",
			Running: running,
		})
	}
	sort.Slice(list, func(i, j int) bool {
		ri, rj := interfaceTypeRank(list[i].Type), interfaceTypeRank(list[j].Type)
		if ri != rj {
			return ri < rj
		}
		if list[i].Number != list[j].Number {
			return list[i].Number < list[j].Number
		}
		return list[i].Name < list[j].Name
	})
	return list, nil
}
