package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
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
	wantResources := []string{"aoss_hostname", "aoss_interface", "aoss_management_vlan", "aoss_primary_vlan", "aoss_trunk", "aoss_vlan"}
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
			errMsg:  "host must be set",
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
