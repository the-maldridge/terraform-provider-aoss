package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*managementServicesResource)(nil)
	_ resource.ResourceWithImportState = (*managementServicesResource)(nil)
)

// managementServicesID is the fixed id of the singleton resource.
const managementServicesID = "management-services"

type managementServicesResource struct {
	cfg *Config
}

type managementServicesModel struct {
	ID           types.String `tfsdk:"id"`
	Telnet       types.Bool   `tfsdk:"telnet_server"`
	WebPlaintext types.Bool   `tfsdk:"web_management_plaintext"`
	WebSSL       types.Bool   `tfsdk:"web_management_ssl"`
	TFTPServer   types.Bool   `tfsdk:"tftp_server"`
}

// NewManagementServicesResource returns the aoss_management_services
// resource.
func NewManagementServicesResource() resource.Resource {
	return &managementServicesResource{}
}

func (r *managementServicesResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_management_services"
}

func serviceAttribute(desc string) schema.BoolAttribute {
	return schema.BoolAttribute{
		Optional:    true,
		Computed:    true,
		Description: desc + " Leave unset to leave the service as it is.",
		PlanModifiers: []planmodifier.Bool{
			boolplanmodifier.UseStateForUnknown(),
		},
	}
}

func (r *managementServicesResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Enables or disables the switch's management-plane services. Declare it once per switch. " +
			"Only the attributes you set are managed; the others are read from the switch. " +
			"Destroying the resource leaves the services as they are.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Always \"" + managementServicesID + "\".",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"telnet_server":            serviceAttribute("Whether the telnet server is enabled (`telnet-server`). The switch default is enabled."),
			"web_management_plaintext": serviceAttribute("Whether the web interface is served over plain HTTP (`web-management`). The switch default is enabled."),
			"web_management_ssl":       serviceAttribute("Whether the web interface is served over HTTPS (`web-management ssl`). The switch default is disabled, and HTTPS needs a certificate on the switch."),
			"tftp_server":              serviceAttribute("Whether the TFTP server is enabled (`tftp server`). The switch default is enabled."),
		},
	}
}

func (r *managementServicesResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *managementServicesResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), managementServicesID)...)
}

func readManagementServices(ctx context.Context, cl *session) (client.ManagementServices, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return client.ManagementServices{}, err
	}
	return client.ParseRunningConfigManagementServices(output), nil
}

func managementServicesState(s client.ManagementServices) managementServicesModel {
	return managementServicesModel{
		ID:           types.StringValue(managementServicesID),
		Telnet:       types.BoolValue(s.Telnet),
		WebPlaintext: types.BoolValue(s.WebPlaintext),
		WebSSL:       types.BoolValue(s.WebSSL),
		TFTPServer:   types.BoolValue(s.TFTPServer),
	}
}

// boolPtr returns nil for a null or unknown value (unmanaged).
func boolPtr(v types.Bool) *bool {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	b := v.ValueBool()
	return &b
}

// write applies the managed attributes and returns the resulting state.
// The enable commands are not printed by the running config, so the
// result is read back and compared: a switch that accepted a command but
// did not change state is reported rather than recorded as success.
func (r *managementServicesResource) write(ctx context.Context, m managementServicesModel) (managementServicesModel, error) {
	desired := client.DesiredManagementServices{
		Telnet:       boolPtr(m.Telnet),
		WebPlaintext: boolPtr(m.WebPlaintext),
		WebSSL:       boolPtr(m.WebSSL),
		TFTPServer:   boolPtr(m.TFTPServer),
	}
	var after client.ManagementServices
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		current, err := readManagementServices(ctx, cl)
		if err != nil {
			return err
		}
		after = current
		block := client.BuildManagementServicesConfig(current, desired)
		if block == "" {
			return nil
		}
		if err := cl.SendConfig(ctx, block); err != nil {
			return err
		}
		after, err = readManagementServices(ctx, cl)
		if err != nil {
			return err
		}
		for _, c := range []struct {
			name string
			want *bool
			have bool
		}{
			{"telnet_server", desired.Telnet, after.Telnet},
			{"web_management_plaintext", desired.WebPlaintext, after.WebPlaintext},
			{"web_management_ssl", desired.WebSSL, after.WebSSL},
			{"tftp_server", desired.TFTPServer, after.TFTPServer},
		} {
			if c.want != nil && *c.want != c.have {
				return fmt.Errorf("%s is %v on the switch after sending %q, want %v", c.name, c.have, block, *c.want)
			}
		}
		return nil
	})
	return managementServicesState(after), err
}

func (r *managementServicesResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m managementServicesModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state, err := r.write(ctx, m)
	if err != nil {
		resp.Diagnostics.AddError("Error configuring management services", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *managementServicesResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m managementServicesModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state, err := r.write(ctx, m)
	if err != nil {
		resp.Diagnostics.AddError("Error configuring management services", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *managementServicesResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var s client.ManagementServices
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		var err error
		s, err = readManagementServices(ctx, cl)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading management services", err.Error())
		return
	}
	state := managementServicesState(s)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *managementServicesResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
	// The services always exist; removing the resource only drops it from
	// state, so destroying it never silently re-enables telnet or TFTP.
}
