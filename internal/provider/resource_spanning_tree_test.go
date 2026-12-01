package provider

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

func stpGlobalPlan(enabled bool, priority int64) map[string]tftypes.Value {
	return map[string]tftypes.Value{
		"id":       tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		"enabled":  tfBool(enabled),
		"priority": tfInt(priority),
	}
}

func switchSTPGlobal(t *testing.T, f *fakeSwitch) client.STPGlobal {
	t.Helper()
	s, err := client.ParseRunningConfigSTPGlobal(f.shows["show running-config"])
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// core0Switch serves core0's running config: spanning tree off, port
// priorities set, bridge priority at the default.
func core0Switch(t *testing.T) *fakeSwitch {
	t.Helper()
	f := fakeSwitchFromFile(t, "../../fixtures/aoss_core0/running_config.cfg")
	emulate(f)
	return f
}

func TestSpanningTreeLifecycle(t *testing.T) {
	f := core0Switch(t)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_spanning_tree")

	// The priority is set before spanning tree starts.
	resp := ts.apply("aoss_spanning_tree", nil, ts.object(typ, stpGlobalPlan(true, 12)))
	failOnDiags(t, "create", resp.Diagnostics)
	if want := "spanning-tree priority 12\nspanning-tree"; len(f.config) != 1 || f.config[0] != want {
		t.Fatalf("create sent %q, want %q", f.config, want)
	}
	if got := switchSTPGlobal(t, f); got != (client.STPGlobal{Enabled: true, Priority: 12, Mode: "mstp"}) {
		t.Fatalf("switch now %+v", got)
	}

	// Priority only.
	resp = ts.apply("aoss_spanning_tree", resp.NewState, ts.object(typ, map[string]tftypes.Value{
		"id": tfString(stpID), "enabled": tfBool(true), "priority": tfInt(4),
	}))
	failOnDiags(t, "update", resp.Diagnostics)
	if got := f.config[len(f.config)-1]; got != "spanning-tree priority 4" {
		t.Fatalf("update sent %q", got)
	}

	// Destroy stops spanning tree, then restores the default priority.
	// The port priorities are untouched.
	resp = ts.apply("aoss_spanning_tree", resp.NewState, ts.null(typ))
	failOnDiags(t, "delete", resp.Diagnostics)
	if got := f.config[len(f.config)-1]; got != "no spanning-tree\nspanning-tree priority 8" {
		t.Fatalf("delete sent %q", got)
	}
	if got := switchSTPGlobal(t, f); got != (client.STPGlobal{Priority: 8, Mode: "mstp"}) {
		t.Fatalf("switch after delete = %+v", got)
	}
	if !strings.Contains(f.shows["show running-config"], "spanning-tree Trk1 priority 4") {
		t.Fatal("port priority lost")
	}
}

func TestSpanningTreeRefusesOtherMode(t *testing.T) {
	f := core0Switch(t)
	f.shows["show running-config"] = strings.TrimRight(f.shows["show running-config"], "\n") + "\nspanning-tree mode rapid-pvst\n"
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_spanning_tree")
	resp := ts.apply("aoss_spanning_tree", nil, ts.object(typ, stpGlobalPlan(true, 8)))
	if !hasError(resp.Diagnostics, "rapid-pvst mode") {
		t.Fatalf("diagnostics = %v, want mode refusal", resp.Diagnostics)
	}
	if len(f.config) != 0 {
		t.Fatalf("refused apply sent %q", f.config)
	}
}

func TestSpanningTreeReadBackCatchesIgnoredCommand(t *testing.T) {
	f := fakeSwitchFromFile(t, "../../fixtures/aoss_core0/running_config.cfg")
	emulate(f, "spanning-tree")
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_spanning_tree")
	resp := ts.apply("aoss_spanning_tree", nil, ts.object(typ, stpGlobalPlan(true, 8)))
	if !hasError(resp.Diagnostics, "after the change") {
		t.Fatalf("diagnostics = %v, want a read-back mismatch error", resp.Diagnostics)
	}
}

func TestSpanningTreeImportCore0(t *testing.T) {
	ts := newTestServer(t, core0Switch(t))
	st := ts.read("aoss_spanning_tree", map[string]tftypes.Value{"id": tfString(stpID)})
	if asBool(t, st["enabled"]) || asInt(t, st["priority"]) != 8 {
		t.Fatalf("read = %v, want off at priority 8", st)
	}
}
