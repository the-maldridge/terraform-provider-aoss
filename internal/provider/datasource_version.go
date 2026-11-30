package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var _ datasource.DataSourceWithConfigure = (*versionDataSource)(nil)

type versionDataSource struct {
	cfg *Config
}

type versionModel struct {
	ID         types.String `tfsdk:"id"`
	Version    types.String `tfsdk:"version"`
	BuildDate  types.String `tfsdk:"build_date"`
	RomVersion types.String `tfsdk:"rom_version"`
	BootImage  types.String `tfsdk:"boot_image"`
}

// NewVersionDataSource returns the aoss_version data source.
func NewVersionDataSource() datasource.DataSource {
	return &versionDataSource{}
}

func (d *versionDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_version"
}

func (d *versionDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Provides information about the software version reported by the switch.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The software version string; identical to version.",
			},
			"version": schema.StringAttribute{
				Computed:    true,
				Description: "The software version string reported by the switch.",
			},
			"build_date": schema.StringAttribute{
				Computed:    true,
				Description: "The build date stamp of the running software image.",
			},
			"rom_version": schema.StringAttribute{
				Computed:    true,
				Description: "The boot ROM version reported by the switch.",
			},
			"boot_image": schema.StringAttribute{
				Computed:    true,
				Description: "The name of the boot image in use (Primary or Secondary).",
			},
		},
	}
}

func (d *versionDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (d *versionDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	var ver client.Version
	err := useSwitch(ctx, d.cfg, func(cl *client.Client) error {
		output, err := cl.Show(ctx, "show version")
		if err != nil {
			return err
		}
		ver, err = client.ParseVersion(output)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading switch version", err.Error())
		return
	}
	m := versionModel{
		ID:         types.StringValue(ver.Version),
		Version:    types.StringValue(ver.Version),
		BuildDate:  types.StringValue(ver.BuildDate),
		RomVersion: types.StringValue(ver.RomVersion),
		BootImage:  types.StringValue(ver.BootImage),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
