package provider

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

// TestProvider serves the provider and fetches its schema, which makes
// the framework validate every resource and data source schema.
func TestProvider(t *testing.T) {
	server, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatalf("NewProtocol6WithError: %v", err)
	}
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("GetProviderSchema: %v", err)
	}
	for _, d := range resp.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Errorf("schema error: %s: %s", d.Summary, d.Detail)
		}
	}
	wantResources := []string{"aoss_authorization_group", "aoss_command_authorization", "aoss_dhcp_snooping", "aoss_hostname", "aoss_igmp", "aoss_interface", "aoss_management_services", "aoss_management_vlan", "aoss_primary_vlan", "aoss_snmp_community", "aoss_spanning_tree", "aoss_spanning_tree_port", "aoss_system_settings", "aoss_static_route", "aoss_trunk", "aoss_vlan"}
	for _, name := range wantResources {
		s, ok := resp.ResourceSchemas[name]
		if !ok {
			t.Errorf("resource %s not registered", name)
			continue
		}
		if !hasAttr(s, "id") {
			t.Errorf("resource %s has no id attribute; state from SDKv2 releases would not decode", name)
		}
	}
	for _, name := range []string{"aoss_interfaces", "aoss_version"} {
		if _, ok := resp.DataSourceSchemas[name]; !ok {
			t.Errorf("data source %s not registered", name)
		}
	}
}

func hasAttr(s *tfprotov6.Schema, name string) bool {
	for _, a := range s.Block.Attributes {
		if a.Name == name {
			return true
		}
	}
	return false
}

func TestConfigValidate(t *testing.T) {
	tests := map[string]struct {
		cfg     Config
		wantErr bool
		errMsg  string
	}{
		"valid": {
			cfg:     Config{Host: "10.0.0.1", Username: "admin", Password: "secret"},
			wantErr: false,
		},
		"missing host": {
			cfg:     Config{Username: "admin", Password: "secret"},
			wantErr: true,
			errMsg:  "host (or serial_device, for the console) must be set",
		},
		"serial": {
			cfg:     Config{SerialDevice: "/dev/ttyUSB0", Username: "admin", Password: "secret"},
			wantErr: false,
		},
		"host and serial": {
			cfg:     Config{Host: "10.0.0.1", SerialDevice: "/dev/ttyUSB0", Username: "admin", Password: "secret"},
			wantErr: true,
			errMsg:  "set one",
		},
		"missing username": {
			cfg:     Config{Host: "10.0.0.1", Password: "secret"},
			wantErr: true,
			errMsg:  "username must be set",
		},
		"missing password": {
			cfg:     Config{Host: "10.0.0.1", Username: "admin"},
			wantErr: true,
			errMsg:  "password must be set",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := tc.cfg.validate()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if !strings.Contains(err.Error(), tc.errMsg) {
					t.Fatalf("expected error containing %q, got %q", tc.errMsg, err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %s", err)
			}
		})
	}
}

func TestConfigureIdleTimeout(t *testing.T) {
	tests := map[string]struct {
		config  *string
		env     string
		want    time.Duration
		wantErr string
	}{
		"default":             {want: defaultIdleTimeout},
		"configured":          {config: ptr("30s"), want: 30 * time.Second},
		"disabled":            {config: ptr("0s"), want: 0},
		"from env":            {env: "1m", want: time.Minute},
		"config beats env":    {config: ptr("2s"), env: "1m", want: 2 * time.Second},
		"invalid env":         {env: "soon", wantErr: "not a duration"},
		"negative env":        {env: "-5s", wantErr: "must not be negative"},
		"empty env = default": {env: "", want: defaultIdleTimeout},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AOSS_SESSION_IDLE_TIMEOUT", tc.env)
			ctx := context.Background()
			p := &aossProvider{}
			var sresp provider.SchemaResponse
			p.Schema(ctx, provider.SchemaRequest{}, &sresp)
			typ := sresp.Schema.Type().TerraformType(ctx)
			vals := map[string]tftypes.Value{
				"serial_device":        tftypes.NewValue(tftypes.String, nil),
				"serial_baud":          tftypes.NewValue(tftypes.Number, nil),
				"host":                 tftypes.NewValue(tftypes.String, "h"),
				"username":             tftypes.NewValue(tftypes.String, "u"),
				"password":             tftypes.NewValue(tftypes.String, "p"),
				"session_idle_timeout": tftypes.NewValue(tftypes.String, nil),
				"save_config":          tftypes.NewValue(tftypes.Bool, nil),
			}
			if tc.config != nil {
				vals["session_idle_timeout"] = tftypes.NewValue(tftypes.String, *tc.config)
			}
			req := provider.ConfigureRequest{Config: tfsdk.Config{Schema: sresp.Schema, Raw: tftypes.NewValue(typ, vals)}}
			var resp provider.ConfigureResponse
			p.Configure(ctx, req, &resp)
			if tc.wantErr != "" {
				if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), tc.wantErr) {
					t.Fatalf("diagnostics = %v, want error containing %q", resp.Diagnostics, tc.wantErr)
				}
				return
			}
			if resp.Diagnostics.HasError() {
				t.Fatalf("diagnostics: %v", resp.Diagnostics)
			}
			if got := resp.ResourceData.(*Config).IdleTimeout; got != tc.want {
				t.Fatalf("IdleTimeout = %v, want %v", got, tc.want)
			}
		})
	}
}

func ptr(s string) *string { return &s }

func TestConfigureSaveConfig(t *testing.T) {
	tests := map[string]struct {
		config  *bool
		env     string
		want    bool
		wantErr string
	}{
		"default":          {want: false},
		"configured":       {config: new(true), want: true},
		"from env":         {env: "true", want: true},
		"config beats env": {config: new(false), env: "true", want: false},
		"invalid env":      {env: "sometimes", wantErr: "AOSS_SAVE_CONFIG must be true or false"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AOSS_SAVE_CONFIG", tc.env)
			ctx := context.Background()
			p := &aossProvider{}
			var sresp provider.SchemaResponse
			p.Schema(ctx, provider.SchemaRequest{}, &sresp)
			save := tftypes.NewValue(tftypes.Bool, nil)
			if tc.config != nil {
				save = tftypes.NewValue(tftypes.Bool, *tc.config)
			}
			raw := tftypes.NewValue(sresp.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
				"serial_device":        tftypes.NewValue(tftypes.String, nil),
				"serial_baud":          tftypes.NewValue(tftypes.Number, nil),
				"host":                 tftypes.NewValue(tftypes.String, "h"),
				"username":             tftypes.NewValue(tftypes.String, "u"),
				"password":             tftypes.NewValue(tftypes.String, "p"),
				"session_idle_timeout": tftypes.NewValue(tftypes.String, nil),
				"save_config":          save,
			})
			var resp provider.ConfigureResponse
			p.Configure(ctx, provider.ConfigureRequest{Config: tfsdk.Config{Schema: sresp.Schema, Raw: raw}}, &resp)
			if tc.wantErr != "" {
				if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), tc.wantErr) {
					t.Fatalf("diagnostics = %v, want error containing %q", resp.Diagnostics, tc.wantErr)
				}
				return
			}
			if resp.Diagnostics.HasError() {
				t.Fatalf("diagnostics: %v", resp.Diagnostics)
			}
			if got := resp.ResourceData.(*Config).SaveConfig; got != tc.want {
				t.Fatalf("SaveConfig = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestConfigureSerial(t *testing.T) {
	tests := map[string]struct {
		baud    any // nil, or an int64 configured
		env     string
		want    int
		wantErr string
	}{
		"default":          {want: 0},
		"configured":       {baud: int64(115200), want: 115200},
		"from env":         {env: "19200", want: 19200},
		"config beats env": {baud: int64(38400), env: "19200", want: 38400},
		"invalid env":      {env: "fast", wantErr: "AOSS_SERIAL_BAUD must be a positive number"},
		"zero env":         {env: "0", wantErr: "AOSS_SERIAL_BAUD must be a positive number"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AOSS_SERIAL_BAUD", tc.env)
			t.Setenv("AOSS_HOST", "")
			ctx := context.Background()
			p := &aossProvider{}
			var sresp provider.SchemaResponse
			p.Schema(ctx, provider.SchemaRequest{}, &sresp)
			typ := sresp.Schema.Type().TerraformType(ctx)
			baud := tftypes.NewValue(tftypes.Number, nil)
			if tc.baud != nil {
				baud = tftypes.NewValue(tftypes.Number, tc.baud)
			}
			vals := map[string]tftypes.Value{
				"host":                 tftypes.NewValue(tftypes.String, nil),
				"serial_device":        tftypes.NewValue(tftypes.String, "/dev/ttyUSB0"),
				"serial_baud":          baud,
				"username":             tftypes.NewValue(tftypes.String, "u"),
				"password":             tftypes.NewValue(tftypes.String, "p"),
				"session_idle_timeout": tftypes.NewValue(tftypes.String, nil),
				"save_config":          tftypes.NewValue(tftypes.Bool, nil),
			}
			req := provider.ConfigureRequest{Config: tfsdk.Config{Schema: sresp.Schema, Raw: tftypes.NewValue(typ, vals)}}
			var resp provider.ConfigureResponse
			p.Configure(ctx, req, &resp)
			if tc.wantErr != "" {
				if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), tc.wantErr) {
					t.Fatalf("diagnostics = %v, want error containing %q", resp.Diagnostics, tc.wantErr)
				}
				return
			}
			if resp.Diagnostics.HasError() {
				t.Fatalf("diagnostics = %v", resp.Diagnostics)
			}
			cfg := resp.ResourceData.(*Config)
			if cfg.SerialDevice != "/dev/ttyUSB0" || cfg.SerialBaud != tc.want || transport(cfg) != client.TransportSerial {
				t.Fatalf("cfg = %+v, want serial at %d", cfg, tc.want)
			}
		})
	}
}
