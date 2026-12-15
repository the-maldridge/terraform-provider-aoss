package provider

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Config holds the validated provider configuration, shared with resources
// and data sources through their Configure calls.
type Config struct {
	Host string
	// SerialDevice, when set, connects over the switch's serial console
	// instead of SSH to Host; SerialBaud is its speed (0: 9600).
	SerialDevice string
	SerialBaud   int
	Username     string
	Password     string
	// IdleTimeout is how long the session stays open with nothing to
	// do; 0 closes it after every operation.
	IdleTimeout time.Duration
	// SaveConfig runs "write memory" after changes; see useSwitch.
	SaveConfig bool

	// waiting counts operations waiting for switchMu, so the last of a
	// burst of changes knows it is last and saves. Used only through
	// sync/atomic (a plain int32, so tests may copy a Config).
	waiting int32

	// state holds the show cache and kept-open SSH session shared by every
	// resource and data source of this provider instance; see switchState.
	// Created on first use.
	state *switchState
	// dial opens a switch session; nil means dialSwitch. Tests replace it
	// with a fake switch.
	dial func(context.Context, *Config) (switchClient, error)
}

var _ provider.Provider = (*aossProvider)(nil)

type aossProvider struct {
	version string
	// dial, when set, replaces dialSwitch for every session; tests use it
	// to serve the provider against a fake switch.
	dial func(context.Context, *Config) (switchClient, error)
}

type providerModel struct {
	Host         types.String `tfsdk:"host"`
	SerialDevice types.String `tfsdk:"serial_device"`
	SerialBaud   types.Int64  `tfsdk:"serial_baud"`
	Username     types.String `tfsdk:"username"`
	Password     types.String `tfsdk:"password"`

	SessionIdleTimeout types.String `tfsdk:"session_idle_timeout"`
	SaveConfig         types.Bool   `tfsdk:"save_config"`
}

// New returns a constructor for the provider, as providerserver expects.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &aossProvider{version: version}
	}
}

func (p *aossProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "aoss"
	resp.Version = p.version
}

func (p *aossProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"host": schema.StringAttribute{
				Optional:    true,
				Description: "The hostname or IP address of the switch to configure, over SSH. Set this or `serial_device`. May also be set with the AOSS_HOST environment variable.",
			},
			"serial_device": schema.StringAttribute{
				Optional: true,
				Description: "The serial port the switch's console is attached to, such as `/dev/serial/by-id/usb-FTDI_FT232R_USB_UART_...-if00-port0` " +
					"(a `/dev/serial/by-id` name stays the same when USB adapters renumber). Set this or `host`. " +
					"The provider logs in on the console and runs `enable` with `username` and `password`, and takes the line for itself while it runs: " +
					"close any terminal program attached to it first. Linux, macOS and the BSDs only. May also be set with the AOSS_SERIAL_DEVICE environment variable.",
			},
			"serial_baud": schema.Int64Attribute{
				Optional: true,
				Description: "The console speed, with 8 data bits, no parity and 1 stop bit. Defaults to 9600, the AOS-S default. " +
					"May also be set with the AOSS_SERIAL_BAUD environment variable.",
				Validators: []validator.Int64{int64validator.AtLeast(1)},
			},
			"username": schema.StringAttribute{
				Optional:    true,
				Description: "The username used to authenticate to the switch, a manager-level user. May also be set with the AOSS_USERNAME environment variable.",
			},
			"password": schema.StringAttribute{
				Optional:    true,
				Sensitive:   true,
				Description: "The password used to authenticate to the switch. May also be set with the AOSS_PASSWORD environment variable.",
			},
			"session_idle_timeout": schema.StringAttribute{
				Optional: true,
				Description: "How long to keep the session to the switch open with nothing to do, as a duration such as \"5s\" or \"1m\". " +
					"Terraform runs resource operations back to back, so keeping the session open lets them share one login; " +
					"a longer value holds one of the switch's SSH sessions for longer. \"0s\" logs in and out for every operation. " +
					"Defaults to \"5s\". May also be set with the AOSS_SESSION_IDLE_TIMEOUT environment variable.",
				Validators: []validator.String{
					stringFunc{desc: "must be a non-negative duration such as \"5s\"", check: validateIdleTimeout},
				},
			},
			"save_config": schema.BoolAttribute{
				Optional: true,
				Description: "Save the running config to the startup config (`write memory`) once the changes Terraform makes are done, " +
					"so they survive a reboot. The save runs when a change finishes and no other operation is waiting for the switch, " +
					"so a batch of changes is saved once, at the end. Terraform starts a resource only after the resources it depends on " +
					"are done, so a configuration with dependencies may save more than once. A failed save fails the operation that ran it, " +
					"and the change is retried on the next apply. This saves the whole running config, including changes made outside Terraform. " +
					"Defaults to false: changes are made to the running config only. May also be set with the AOSS_SAVE_CONFIG environment variable.",
			},
		},
	}
}

func (p *aossProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var m providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// value returns the configured value, falling back to the environment
	// when the attribute is not set in configuration.
	value := func(attr string, v types.String, env string) string {
		if v.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(attr), "Unknown provider configuration",
				fmt.Sprintf("%s is not known until apply; the provider needs it to connect to the switch. Set it statically or via the %s environment variable.", attr, env))
			return ""
		}
		if v.IsNull() {
			return os.Getenv(env)
		}
		return v.ValueString()
	}
	cfg := &Config{
		Host:         value("host", m.Host, "AOSS_HOST"),
		SerialDevice: value("serial_device", m.SerialDevice, "AOSS_SERIAL_DEVICE"),
		Username:     value("username", m.Username, "AOSS_USERNAME"),
		Password:     value("password", m.Password, "AOSS_PASSWORD"),
		dial:         p.dial,
	}
	switch {
	case m.SerialBaud.IsUnknown():
		resp.Diagnostics.AddAttributeError(path.Root("serial_baud"), "Unknown provider configuration",
			"serial_baud is not known until apply. Set it statically or via the AOSS_SERIAL_BAUD environment variable.")
	case !m.SerialBaud.IsNull():
		cfg.SerialBaud = int(m.SerialBaud.ValueInt64())
	case os.Getenv("AOSS_SERIAL_BAUD") != "":
		v, err := strconv.Atoi(os.Getenv("AOSS_SERIAL_BAUD"))
		if err != nil || v < 1 {
			resp.Diagnostics.AddAttributeError(path.Root("serial_baud"), "Invalid provider configuration",
				fmt.Sprintf("AOSS_SERIAL_BAUD must be a positive number, got %q", os.Getenv("AOSS_SERIAL_BAUD")))
		}
		cfg.SerialBaud = v
	}
	idle := value("session_idle_timeout", m.SessionIdleTimeout, "AOSS_SESSION_IDLE_TIMEOUT")
	switch {
	case m.SaveConfig.IsUnknown():
		resp.Diagnostics.AddAttributeError(path.Root("save_config"), "Unknown provider configuration",
			"save_config is not known until apply. Set it statically or via the AOSS_SAVE_CONFIG environment variable.")
	case !m.SaveConfig.IsNull():
		cfg.SaveConfig = m.SaveConfig.ValueBool()
	case os.Getenv("AOSS_SAVE_CONFIG") != "":
		v, err := strconv.ParseBool(os.Getenv("AOSS_SAVE_CONFIG"))
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("save_config"), "Invalid provider configuration",
				fmt.Sprintf("AOSS_SAVE_CONFIG must be true or false, got %q", os.Getenv("AOSS_SAVE_CONFIG")))
		}
		cfg.SaveConfig = v
	}
	if resp.Diagnostics.HasError() {
		return
	}
	cfg.IdleTimeout = defaultIdleTimeout
	if idle != "" {
		// The validator covers configuration; this also covers the
		// environment variable.
		if err := validateIdleTimeout(idle); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("session_idle_timeout"), "Invalid provider configuration",
				fmt.Sprintf("session_idle_timeout (or AOSS_SESSION_IDLE_TIMEOUT) %s", err))
			return
		}
		cfg.IdleTimeout, _ = time.ParseDuration(idle)
	}
	if err := cfg.validate(); err != nil {
		resp.Diagnostics.AddError("Invalid provider configuration", err.Error())
		return
	}
	resp.ResourceData = cfg
	resp.DataSourceData = cfg
}

func (p *aossProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewAuthorizationGroupResource,
		NewCommandAuthorizationResource,
		NewDHCPSnoopingResource,
		NewHostnameResource,
		NewIGMPResource,
		NewInterfaceResource,
		NewManagementServicesResource,
		NewManagementVLANResource,
		NewPrimaryVLANResource,
		NewSNMPCommunityResource,
		NewSpanningTreePortResource,
		NewSpanningTreeResource,
		NewSystemSettingsResource,
		NewStaticRouteResource,
		NewTrunkResource,
		NewVLANResource,
	}
}

func (p *aossProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewInterfacesDataSource,
		NewVersionDataSource,
	}
}

// validateIdleTimeout checks a session idle timeout: a Go duration
// string that is not negative.
func validateIdleTimeout(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("%q is not a duration such as \"5s\" or \"1m\"", s)
	}
	if d < 0 {
		return fmt.Errorf("%q must not be negative", s)
	}
	return nil
}

func (c *Config) validate() error {
	switch {
	case c.Host != "" && c.SerialDevice != "":
		return fmt.Errorf("host and serial_device are both set; set one: host connects over SSH, serial_device over the console")
	case c.Host == "" && c.SerialDevice == "":
		return fmt.Errorf("host (or serial_device, for the console) must be set in the provider configuration or via the AOSS_HOST (AOSS_SERIAL_DEVICE) environment variable")
	case c.Username == "":
		return fmt.Errorf("username must be set in the provider configuration or via the AOSS_USERNAME environment variable")
	case c.Password == "":
		return fmt.Errorf("password must be set in the provider configuration or via the AOSS_PASSWORD environment variable")
	}
	return nil
}
