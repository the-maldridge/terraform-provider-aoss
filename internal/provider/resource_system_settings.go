package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*systemSettingsResource)(nil)
	_ resource.ResourceWithImportState = (*systemSettingsResource)(nil)
)

// systemSettingsID is the fixed id of the singleton resource.
const systemSettingsID = "system"

// errDisallowTransceivers is returned instead of disallowing unsupported
// transceivers, which takes third-party optics down until they are
// reseated or the chassis is power cycled.
var errDisallowTransceivers = errors.New("refusing to disallow unsupported transceivers: links on third-party optics go down and stay down until the modules are reseated, or the switch is power cycled; run `no allow-unsupported-transceiver` on the console if you mean it")

type systemSettingsResource struct {
	cfg *Config
}

type systemSettingsModel struct {
	ID                     types.String `tfsdk:"id"`
	AllowUnsupportedXcvrs  types.Bool   `tfsdk:"allow_unsupported_transceivers"`
	DHCPConfigFileUpdate   types.Bool   `tfsdk:"dhcp_config_file_update"`
	DHCPImageFileUpdate    types.Bool   `tfsdk:"dhcp_image_file_update"`
	ActivateSoftwareUpdate types.Bool   `tfsdk:"activate_software_update"`
	ActivateProvision      types.Bool   `tfsdk:"activate_provision"`
}

// NewSystemSettingsResource returns the aoss_system_settings resource.
func NewSystemSettingsResource() resource.Resource {
	return &systemSettingsResource{}
}

func (r *systemSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_system_settings"
}

func (r *systemSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages switch-wide settings: third-party transceivers, DHCP auto-update and HPE Activate. Declare it once per switch. " +
			"Only the attributes you set are managed; the others are read from the switch. " +
			"Destroying the resource leaves the settings as they are.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Always \"" + systemSettingsID + "\".",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"allow_unsupported_transceivers": serviceAttribute("Whether third-party SFP/SFP+ modules are allowed (`allow-unsupported-transceiver`). The switch default is disallowed. " +
				"Modules already inserted stay down until reseated after this is turned on. " +
				"The provider only turns this on: turning it off takes third-party optics down until they are reseated or the switch is power cycled, so setting false while it is on is refused."),
			"dhcp_config_file_update":  serviceAttribute("Whether the switch downloads a configuration file named by DHCP options 66/67 (`dhcp config-file-update`). The switch default is enabled."),
			"dhcp_image_file_update":   serviceAttribute("Whether the switch downloads a firmware image named by DHCP vendor options (`dhcp image-file-update`). The switch default is enabled."),
			"activate_software_update": serviceAttribute("Whether the switch polls HPE Activate for firmware updates (`activate software-update`). The switch default is enabled."),
			"activate_provision":       serviceAttribute("Whether the switch accepts zero-touch provisioning from HPE Activate (`activate provision`). The switch default is enabled."),
		},
	}
}

func (r *systemSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *systemSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), systemSettingsID)...)
}

func readSystemSettings(ctx context.Context, cl *session) (client.SystemSettings, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return client.SystemSettings{}, err
	}
	return client.ParseRunningConfigSystemSettings(output)
}

func systemSettingsState(s client.SystemSettings) systemSettingsModel {
	return systemSettingsModel{
		ID:                     types.StringValue(systemSettingsID),
		AllowUnsupportedXcvrs:  types.BoolValue(s.AllowUnsupportedTransceivers),
		DHCPConfigFileUpdate:   types.BoolValue(s.DHCPConfigFileUpdate),
		DHCPImageFileUpdate:    types.BoolValue(s.DHCPImageFileUpdate),
		ActivateSoftwareUpdate: types.BoolValue(s.ActivateSoftwareUpdate),
		ActivateProvision:      types.BoolValue(s.ActivateProvision),
	}
}

// write applies the managed attributes, reads the switch back to confirm
// them, and returns the resulting state.
func (r *systemSettingsResource) write(ctx context.Context, m systemSettingsModel) (systemSettingsModel, error) {
	desired := client.DesiredSystemSettings{
		AllowUnsupportedTransceivers: boolPtr(m.AllowUnsupportedXcvrs),
		DHCPConfigFileUpdate:         boolPtr(m.DHCPConfigFileUpdate),
		DHCPImageFileUpdate:          boolPtr(m.DHCPImageFileUpdate),
		ActivateSoftwareUpdate:       boolPtr(m.ActivateSoftwareUpdate),
		ActivateProvision:            boolPtr(m.ActivateProvision),
	}
	var after client.SystemSettings
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		current, err := readSystemSettings(ctx, cl)
		if err != nil {
			return err
		}
		after = current
		if d := desired.AllowUnsupportedTransceivers; d != nil && !*d && current.AllowUnsupportedTransceivers {
			return errDisallowTransceivers
		}
		block := client.BuildSystemSettingsConfig(current, desired)
		if block == "" {
			return nil
		}
		if err := cl.SendConfig(ctx, block); err != nil {
			return err
		}
		after, err = readSystemSettings(ctx, cl)
		if err != nil {
			return err
		}
		for _, c := range []struct {
			name string
			want *bool
			have bool
		}{
			{"allow_unsupported_transceivers", desired.AllowUnsupportedTransceivers, after.AllowUnsupportedTransceivers},
			{"dhcp_config_file_update", desired.DHCPConfigFileUpdate, after.DHCPConfigFileUpdate},
			{"dhcp_image_file_update", desired.DHCPImageFileUpdate, after.DHCPImageFileUpdate},
			{"activate_software_update", desired.ActivateSoftwareUpdate, after.ActivateSoftwareUpdate},
			{"activate_provision", desired.ActivateProvision, after.ActivateProvision},
		} {
			if c.want != nil && *c.want != c.have {
				return fmt.Errorf("%s is %v on the switch after sending %q, want %v", c.name, c.have, block, *c.want)
			}
		}
		return nil
	})
	return systemSettingsState(after), err
}

func (r *systemSettingsResource) apply(ctx context.Context, plan tfsdkGetter, state tfsdkSetter, diags *diag.Diagnostics) {
	var m systemSettingsModel
	diags.Append(plan.Get(ctx, &m)...)
	if diags.HasError() {
		return
	}
	s, err := r.write(ctx, m)
	if err != nil {
		diags.AddError("Error configuring system settings", err.Error())
		return
	}
	diags.Append(state.Set(ctx, &s)...)
}

func (r *systemSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *systemSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *systemSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var s client.SystemSettings
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		var err error
		s, err = readSystemSettings(ctx, cl)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading system settings", err.Error())
		return
	}
	state := systemSettingsState(s)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *systemSettingsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
	// The settings always exist; removing the resource only drops it from
	// state, so destroying it never re-enables DHCP auto-update or
	// Activate, or takes optics down.
}
