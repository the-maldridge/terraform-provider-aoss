package provider

import (
	"errors"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

var tfUnknownBool = tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue)

func TestManagementServicesCreateManagesOnlySetAttributes(t *testing.T) {
	f := fixtureSwitch(t)
	emulate(f)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_management_services")
	// Only tftp_server is set; core0 has telnet and plaintext web
	// management off and SSL on, which must be read, not changed.
	planned := ts.object(typ, map[string]tftypes.Value{
		"id":                       tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		"telnet_server":            tfUnknownBool,
		"web_management_plaintext": tfUnknownBool,
		"web_management_ssl":       tfUnknownBool,
		"tftp_server":              tfBool(true),
	})
	resp := ts.apply("aoss_management_services", nil, planned)
	failOnDiags(t, "create", resp.Diagnostics)
	if len(f.config) != 1 || f.config[0] != "tftp server" {
		t.Fatalf("config sent %q, want only \"tftp server\"", f.config)
	}
	st := ts.attrs(typ, resp.NewState)
	for attr, want := range map[string]bool{
		"telnet_server": false, "web_management_plaintext": false, "web_management_ssl": true, "tftp_server": true,
	} {
		if got := asBool(t, st[attr]); got != want {
			t.Errorf("%s = %v, want %v", attr, got, want)
		}
	}

	// Destroy leaves the switch alone.
	resp = ts.apply("aoss_management_services", resp.NewState, ts.null(typ))
	failOnDiags(t, "delete", resp.Diagnostics)
	if len(f.config) != 1 {
		t.Fatalf("delete sent config %q", f.config[1:])
	}
}

func TestManagementServicesEnable(t *testing.T) {
	f := fixtureSwitch(t)
	emulate(f)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_management_services")
	planned := ts.object(typ, map[string]tftypes.Value{
		"id":                       tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		"telnet_server":            tfBool(true),
		"web_management_plaintext": tfBool(true),
		"web_management_ssl":       tfBool(false),
		"tftp_server":              tfUnknownBool,
	})
	resp := ts.apply("aoss_management_services", nil, planned)
	failOnDiags(t, "create", resp.Diagnostics)
	want := "telnet-server\nweb-management plaintext\nno web-management ssl"
	if len(f.config) != 1 || f.config[0] != want {
		t.Fatalf("config sent %q, want %q", f.config, want)
	}
}

func TestManagementServicesReadBackCatchesIgnoredCommand(t *testing.T) {
	f := fixtureSwitch(t)
	// The switch accepts the command without error but does not act on it.
	emulate(f, "telnet-server")
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_management_services")
	planned := ts.object(typ, map[string]tftypes.Value{
		"id":                       tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		"telnet_server":            tfBool(true),
		"web_management_plaintext": tfUnknownBool,
		"web_management_ssl":       tfUnknownBool,
		"tftp_server":              tfUnknownBool,
	})
	resp := ts.apply("aoss_management_services", nil, planned)
	if !hasError(resp.Diagnostics, "telnet_server is false on the switch") {
		t.Fatalf("diagnostics = %v, want a read-back mismatch error", resp.Diagnostics)
	}
}

func TestManagementServicesImportReadsSwitch(t *testing.T) {
	f := fixtureSwitch(t)
	ts := newTestServer(t, f)
	st := ts.read("aoss_management_services", map[string]tftypes.Value{"id": tfString(managementServicesID)})
	if asBool(t, st["telnet_server"]) || asBool(t, st["tftp_server"]) ||
		asBool(t, st["web_management_plaintext"]) || !asBool(t, st["web_management_ssl"]) {
		t.Fatalf("read = %v", st)
	}
}

func TestSNMPCommunityLifecycle(t *testing.T) {
	f := fixtureSwitch(t)
	emulate(f)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_snmp_community")

	planned := ts.object(typ, map[string]tftypes.Value{
		"id":         tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		"community":  tfString("s3cret"),
		"access":     tfString("manager"),
		"restricted": tfBool(false),
	})
	resp := ts.apply("aoss_snmp_community", nil, planned)
	failOnDiags(t, "create", resp.Diagnostics)
	if want := `snmp-server community "s3cret" manager unrestricted`; f.config[len(f.config)-1] != want {
		t.Fatalf("config sent %q, want %q", f.config, want)
	}
	st := ts.attrs(typ, resp.NewState)
	if id := asString(t, st["id"]); strings.Contains(id, "s3cret") || id != snmpCommunityID("s3cret") {
		t.Fatalf("id = %q, want a hash that hides the community", id)
	}

	// The fixture's default "public" community reads as operator,
	// restricted.
	pub := ts.read("aoss_snmp_community", map[string]tftypes.Value{"community": tfString("public")})
	if pub == nil || asString(t, pub["access"]) != "operator" || !asBool(t, pub["restricted"]) {
		t.Fatalf("read public = %v", pub)
	}

	resp = ts.apply("aoss_snmp_community", resp.NewState, ts.null(typ))
	failOnDiags(t, "delete", resp.Diagnostics)
	if want := `no snmp-server community "s3cret"`; f.config[len(f.config)-1] != want {
		t.Fatalf("config sent %q, want %q", f.config, want)
	}
	if got := ts.read("aoss_snmp_community", map[string]tftypes.Value{"community": tfString("s3cret")}); got != nil {
		t.Fatalf("community still read after delete: %v", got)
	}
}

func TestSNMPCommunityErrorsHideCommunity(t *testing.T) {
	f := fixtureSwitch(t)
	f.configErr = errors.New(`aoss: device rejected input "snmp-server community \"s3cret\" manager unrestricted": Invalid input`)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_snmp_community")
	planned := ts.object(typ, map[string]tftypes.Value{
		"id":         tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		"community":  tfString("s3cret"),
		"access":     tfString("manager"),
		"restricted": tfBool(false),
	})
	resp := ts.apply("aoss_snmp_community", nil, planned)
	if len(resp.Diagnostics) == 0 {
		t.Fatal("expected an error")
	}
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary+d.Detail, "s3cret") {
			t.Fatalf("diagnostic reveals the community: %s: %s", d.Summary, d.Detail)
		}
	}
}

func hasError(diags []*tfprotov6.Diagnostic, s string) bool {
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError && strings.Contains(d.Detail, s) {
			return true
		}
	}
	return false
}
