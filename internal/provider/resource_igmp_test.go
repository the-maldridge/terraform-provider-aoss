package provider

import (
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

func igmpPlan(filter bool, vlans ...int64) map[string]tftypes.Value {
	return map[string]tftypes.Value{
		"id":                       tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		"filter_unknown_multicast": tfBool(filter),
		"vlans":                    tfIntSet(vlans...),
	}
}

func switchIGMP(t *testing.T, f *fakeSwitch) client.IGMP {
	t.Helper()
	s, err := client.ParseRunningConfigIGMP(f.shows["show running-config"])
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// igmpOff is core0 with IGMP off everywhere.
func igmpOff(t *testing.T) *fakeSwitch {
	t.Helper()
	return core0Without(t, "igmp filter-unknown-mcast", "   ip igmp")
}

func TestIGMPLifecycle(t *testing.T) {
	f := igmpOff(t)
	emulate(f)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_igmp")

	resp := ts.apply("aoss_igmp", nil, ts.object(typ, igmpPlan(true, 25)))
	failOnDiags(t, "create", resp.Diagnostics)
	if want := "vlan 25\nip igmp\nexit\nigmp filter-unknown-mcast"; len(f.config) != 1 || f.config[0] != want {
		t.Fatalf("create sent %q, want %q", f.config, want)
	}
	if got := switchIGMP(t, f); !reflect.DeepEqual(got, client.IGMP{FilterUnknown: true, VLANs: []int{25}}) {
		t.Fatalf("switch now %+v", got)
	}
	// The VLAN keeps its other settings.
	vlans, err := client.ParseRunningConfigVLANs(f.shows["show running-config"])
	if err != nil || vlans[25].ID != 25 {
		t.Fatalf("vlan 25 after IGMP = %+v, %v", vlans[25], err)
	}

	// Move IGMP to VLANs 10 and 30.
	resp = ts.apply("aoss_igmp", resp.NewState, ts.object(typ, map[string]tftypes.Value{
		"id": tfString(igmpID), "filter_unknown_multicast": tfBool(true), "vlans": tfIntSet(10, 30),
	}))
	failOnDiags(t, "update", resp.Diagnostics)
	if want := "vlan 25\nno ip igmp\nexit\nvlan 10\nip igmp\nexit\nvlan 30\nip igmp\nexit"; f.config[len(f.config)-1] != want {
		t.Fatalf("update sent %q, want %q", f.config[len(f.config)-1], want)
	}

	// Destroy turns the filter off first, then IGMP on each VLAN.
	resp = ts.apply("aoss_igmp", resp.NewState, ts.null(typ))
	failOnDiags(t, "delete", resp.Diagnostics)
	if want := "no igmp filter-unknown-mcast\nvlan 10\nno ip igmp\nexit\nvlan 30\nno ip igmp\nexit"; f.config[len(f.config)-1] != want {
		t.Fatalf("delete sent %q, want %q", f.config[len(f.config)-1], want)
	}
	if got := switchIGMP(t, f); got.FilterUnknown || len(got.VLANs) != 0 {
		t.Fatalf("switch after delete = %+v", got)
	}
}

func TestIGMPRefusesMissingVLAN(t *testing.T) {
	f := fixtureSwitch(t)
	emulate(f)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_igmp")
	resp := ts.apply("aoss_igmp", nil, ts.object(typ, igmpPlan(false, 25, 999)))
	if !hasError(resp.Diagnostics, "VLAN 999 does not exist") {
		t.Fatalf("diagnostics = %v, want missing VLAN refusal", resp.Diagnostics)
	}
	if len(f.config) != 0 {
		t.Fatalf("refused apply still sent %q", f.config)
	}
	if strings.Contains(f.shows["show running-config"], "vlan 999") {
		t.Fatal("VLAN 999 was created")
	}
}

func TestIGMPReadBackCatchesIgnoredCommand(t *testing.T) {
	f := igmpOff(t)
	emulate(f, "igmp filter-unknown-mcast")
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_igmp")
	resp := ts.apply("aoss_igmp", nil, ts.object(typ, igmpPlan(true, 25)))
	if !hasError(resp.Diagnostics, "after the change") {
		t.Fatalf("diagnostics = %v, want a read-back mismatch error", resp.Diagnostics)
	}
}

func TestIGMPImportCore0(t *testing.T) {
	f := fakeSwitchFromFile(t, "../../fixtures/aoss_core0/running_config.cfg")
	ts := newTestServer(t, f)
	st := ts.read("aoss_igmp", map[string]tftypes.Value{"id": tfString(igmpID)})
	if !asBool(t, st["filter_unknown_multicast"]) {
		t.Fatal("filter_unknown_multicast = false, want true")
	}
	var vlans []tftypes.Value
	if err := st["vlans"].As(&vlans); err != nil || len(vlans) != 1 || asInt(t, vlans[0]) != 25 {
		t.Fatalf("vlans = %v, %v", vlans, err)
	}
}
