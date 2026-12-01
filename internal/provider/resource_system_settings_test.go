package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

func systemPlan(vals map[string]tftypes.Value) map[string]tftypes.Value {
	m := map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, tftypes.UnknownValue)}
	for _, k := range []string{"allow_unsupported_transceivers", "dhcp_config_file_update", "dhcp_image_file_update", "activate_software_update", "activate_provision"} {
		if v, ok := vals[k]; ok {
			m[k] = v
		} else {
			m[k] = tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue)
		}
	}
	return m
}

func switchSystem(t *testing.T, f *fakeSwitch) client.SystemSettings {
	t.Helper()
	s, err := client.ParseRunningConfigSystemSettings(f.shows["show running-config"])
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// systemDefaults is core0 with every system setting at its default.
func systemDefaults(t *testing.T) *fakeSwitch {
	t.Helper()
	return core0Without(t, "allow-unsupported-transceiver", "no dhcp config-file-update",
		"no dhcp image-file-update", "activate software-update", "activate provision")
}

func TestSystemSettingsHardenDefaults(t *testing.T) {
	f := systemDefaults(t)
	emulate(f)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_system_settings")
	resp := ts.apply("aoss_system_settings", nil, ts.object(typ, systemPlan(map[string]tftypes.Value{
		"allow_unsupported_transceivers": tfBool(true),
		"dhcp_config_file_update":        tfBool(false),
		"dhcp_image_file_update":         tfBool(false),
		"activate_software_update":       tfBool(false),
		"activate_provision":             tfBool(false),
	})))
	failOnDiags(t, "create", resp.Diagnostics)
	want := "allow-unsupported-transceiver confirm\nno dhcp config-file-update\nno dhcp image-file-update\nactivate software-update disable\nactivate provision disable"
	if len(f.config) != 1 || f.config[0] != want {
		t.Fatalf("sent %q, want %q", f.config, want)
	}
	if got := switchSystem(t, f); got != (client.SystemSettings{AllowUnsupportedTransceivers: true}) {
		t.Fatalf("switch now %+v", got)
	}

	// Re-enable one setting; the unset ones are left as they are.
	resp = ts.apply("aoss_system_settings", resp.NewState, ts.object(typ, systemPlan(map[string]tftypes.Value{
		"activate_provision": tfBool(true),
	})))
	failOnDiags(t, "update", resp.Diagnostics)
	if got := f.config[len(f.config)-1]; got != "activate provision enable" {
		t.Fatalf("update sent %q", got)
	}

	// Destroy changes nothing.
	n := len(f.config)
	resp = ts.apply("aoss_system_settings", resp.NewState, ts.null(typ))
	failOnDiags(t, "delete", resp.Diagnostics)
	if len(f.config) != n {
		t.Fatalf("delete sent %q", f.config[n:])
	}
}

func TestSystemSettingsAdoptCore0(t *testing.T) {
	f := core0Switch(t)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_system_settings")
	resp := ts.apply("aoss_system_settings", nil, ts.object(typ, systemPlan(map[string]tftypes.Value{
		"allow_unsupported_transceivers": tfBool(true),
		"dhcp_config_file_update":        tfBool(false),
		"dhcp_image_file_update":         tfBool(false),
		"activate_software_update":       tfBool(false),
		"activate_provision":             tfBool(false),
	})))
	failOnDiags(t, "create", resp.Diagnostics)
	if len(f.config) != 0 {
		t.Fatalf("core0 already matches, but sent %q", f.config)
	}
	st := ts.read("aoss_system_settings", map[string]tftypes.Value{"id": tfString(systemSettingsID)})
	if !asBool(t, st["allow_unsupported_transceivers"]) || asBool(t, st["activate_provision"]) {
		t.Fatalf("import = %v", st)
	}
}

func TestSystemSettingsRefusesDisallowTransceivers(t *testing.T) {
	f := core0Switch(t)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_system_settings")
	resp := ts.apply("aoss_system_settings", nil, ts.object(typ, systemPlan(map[string]tftypes.Value{
		"allow_unsupported_transceivers": tfBool(false),
		"activate_provision":             tfBool(true),
	})))
	if !hasError(resp.Diagnostics, "refusing to disallow unsupported transceivers") {
		t.Fatalf("diagnostics = %v, want refusal", resp.Diagnostics)
	}
	if len(f.config) != 0 {
		t.Fatalf("refused apply sent %q", f.config)
	}
}

func TestSystemSettingsReadBackCatchesIgnoredCommand(t *testing.T) {
	f := systemDefaults(t)
	emulate(f, "activate provision disable")
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_system_settings")
	resp := ts.apply("aoss_system_settings", nil, ts.object(typ, systemPlan(map[string]tftypes.Value{
		"activate_provision": tfBool(false),
	})))
	if !hasError(resp.Diagnostics, "activate_provision is true on the switch") {
		t.Fatalf("diagnostics = %v, want a read-back mismatch error", resp.Diagnostics)
	}
}
