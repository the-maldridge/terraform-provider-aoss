package provider

import (
	"reflect"
	"sort"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

func snoopingPlan(ts *testServer, enabled bool, vlans []int64, trusted []string) map[string]tftypes.Value {
	return map[string]tftypes.Value{
		"id":            tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		"enabled":       tfBool(enabled),
		"vlans":         tfIntSet(vlans...),
		"trusted_ports": tfStringSet(trusted...),
	}
}

func switchSnooping(t *testing.T, f *fakeSwitch) client.DHCPSnooping {
	t.Helper()
	s, err := client.ParseRunningConfigDHCPSnooping(f.shows["show running-config"])
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// snoopingOff is core0 with DHCP snooping off and nothing trusted.
func snoopingOff(t *testing.T) *fakeSwitch {
	t.Helper()
	return core0Without(t, "dhcp-snooping", "   dhcp-snooping trust")
}

func TestDHCPSnoopingLifecycle(t *testing.T) {
	f := snoopingOff(t)
	emulate(f)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_dhcp_snooping")

	resp := ts.apply("aoss_dhcp_snooping", nil, ts.object(typ, snoopingPlan(ts, true, []int64{10, 15}, []string{"trk1"})))
	failOnDiags(t, "create", resp.Diagnostics)
	want := "interface Trk1\ndhcp-snooping trust\nexit\ndhcp-snooping vlan 10 15\ndhcp-snooping"
	if len(f.config) != 1 || f.config[0] != want {
		t.Fatalf("config sent %q, want %q", f.config, want)
	}
	if got := switchSnooping(t, f); !got.Enabled || !reflect.DeepEqual(got.VLANs, []int{10, 15}) || !reflect.DeepEqual(got.Trusted, []string{"Trk1"}) {
		t.Fatalf("switch now %+v", got)
	}
	// State keeps the configured spelling.
	st := ts.attrs(typ, resp.NewState)
	if got := asStrings(t, st["trusted_ports"]); !reflect.DeepEqual(got, []string{"trk1"}) {
		t.Fatalf("trusted_ports in state = %v", got)
	}

	// Update: move to VLAN 30 only, trust port 22 as well.
	upd := ts.object(typ, snoopingPlan(ts, true, []int64{30}, []string{"trk1", "22"}))
	resp = ts.apply("aoss_dhcp_snooping", resp.NewState, upd)
	failOnDiags(t, "update", resp.Diagnostics)
	want = "interface 22\ndhcp-snooping trust\nexit\ndhcp-snooping vlan 30\nno dhcp-snooping vlan 10 15"
	if f.config[len(f.config)-1] != want {
		t.Fatalf("update sent %q, want %q", f.config[len(f.config)-1], want)
	}

	// Destroy disables snooping first, then removes VLANs and trust.
	resp = ts.apply("aoss_dhcp_snooping", resp.NewState, ts.null(typ))
	failOnDiags(t, "delete", resp.Diagnostics)
	want = "no dhcp-snooping\nno dhcp-snooping vlan 30\ninterface 22\nno dhcp-snooping trust\nexit\ninterface Trk1\nno dhcp-snooping trust\nexit"
	if f.config[len(f.config)-1] != want {
		t.Fatalf("delete sent %q, want %q", f.config[len(f.config)-1], want)
	}
	if got := switchSnooping(t, f); got.Enabled || len(got.VLANs) != 0 || len(got.Trusted) != 0 {
		t.Fatalf("switch after delete = %+v", got)
	}
}

func TestDHCPSnoopingReadBackCatchesIgnoredCommand(t *testing.T) {
	f := snoopingOff(t)
	emulate(f, "dhcp-snooping")
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_dhcp_snooping")
	resp := ts.apply("aoss_dhcp_snooping", nil, ts.object(typ, snoopingPlan(ts, true, []int64{10}, nil)))
	if !hasError(resp.Diagnostics, "after the change") {
		t.Fatalf("diagnostics = %v, want a read-back mismatch error", resp.Diagnostics)
	}
}

func TestDHCPSnoopingImport(t *testing.T) {
	// Like the production switch: VLANs and trunk trust configured, no
	// bare "dhcp-snooping" line.
	f := &fakeSwitch{shows: map[string]string{"show running-config": "dhcp-snooping vlan 10 15 25 30\ntrunk 25-26 trk1 lacp\ninterface Trk1\n   dhcp-snooping trust\n   exit\n"}}
	ts := newTestServer(t, f)
	st := ts.read("aoss_dhcp_snooping", map[string]tftypes.Value{"id": tfString(dhcpSnoopingID)})
	if asBool(t, st["enabled"]) {
		t.Fatal("enabled = true, want false without a bare dhcp-snooping line")
	}
	var vlans []tftypes.Value
	if err := st["vlans"].As(&vlans); err != nil {
		t.Fatal(err)
	}
	if len(vlans) != 4 {
		t.Fatalf("vlans = %v", vlans)
	}
	trusted := asStrings(t, st["trusted_ports"])
	sort.Strings(trusted)
	if !reflect.DeepEqual(trusted, []string{"Trk1"}) {
		t.Fatalf("trusted = %v", trusted)
	}
}
