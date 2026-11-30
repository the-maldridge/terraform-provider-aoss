package provider

import (
	"math/big"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// trunkSwitch is the fixture switch with trunk Trk1 on ports 25-26.
func trunkSwitch(t *testing.T) *fakeSwitch {
	t.Helper()
	f := fixtureSwitch(t)
	f.shows["show running-config"] = strings.TrimRight(f.shows["show running-config"], "\n") + "\ntrunk 25-26 trk1 lacp\n"
	emulate(f)
	return f
}

func stpPlan(port string, priority int64) map[string]tftypes.Value {
	return map[string]tftypes.Value{
		"id":       tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		"port":     tfString(port),
		"priority": tfInt(priority),
	}
}

func TestSpanningTreePortLifecycle(t *testing.T) {
	f := trunkSwitch(t)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_spanning_tree_port")

	resp := ts.apply("aoss_spanning_tree_port", nil, ts.object(typ, stpPlan("trk1", 4)))
	failOnDiags(t, "create", resp.Diagnostics)
	if want := "spanning-tree Trk1 priority 4"; len(f.config) != 1 || f.config[0] != want {
		t.Fatalf("config sent %q, want %q", f.config, want)
	}
	st := ts.attrs(typ, resp.NewState)
	if asString(t, st["id"]) != "Trk1" || asString(t, st["port"]) != "trk1" {
		t.Fatalf("state = %v", st)
	}

	// Refresh keeps the configured spelling and reads the priority.
	got := ts.read("aoss_spanning_tree_port", map[string]tftypes.Value{"id": tfString("Trk1"), "port": tfString("trk1")})
	if asString(t, got["port"]) != "trk1" {
		t.Fatalf("read port = %v", got["port"])
	}
	if p := asInt(t, got["priority"]); p != 4 {
		t.Fatalf("read priority = %d", p)
	}

	// An unchanged priority sends nothing.
	resp = ts.apply("aoss_spanning_tree_port", resp.NewState, ts.object(typ, map[string]tftypes.Value{
		"id": tfString("Trk1"), "port": tfString("trk1"), "priority": tfInt(4),
	}))
	failOnDiags(t, "noop update", resp.Diagnostics)
	if len(f.config) != 1 {
		t.Fatalf("no-op update sent %q", f.config[1:])
	}

	// Destroy restores the default.
	resp = ts.apply("aoss_spanning_tree_port", resp.NewState, ts.null(typ))
	failOnDiags(t, "delete", resp.Diagnostics)
	if want := "spanning-tree Trk1 priority 8"; f.config[len(f.config)-1] != want {
		t.Fatalf("delete sent %q, want %q", f.config[len(f.config)-1], want)
	}
	if strings.Contains(f.shows["show running-config"], "spanning-tree Trk1") {
		t.Fatal("priority line still present after delete")
	}
}

func TestSpanningTreePortImportAndMissingMember(t *testing.T) {
	f := trunkSwitch(t)
	f.shows["show running-config"] += "spanning-tree Trk1 priority 4\n"
	ts := newTestServer(t, f)

	st := ts.read("aoss_spanning_tree_port", map[string]tftypes.Value{"id": tfString("Trk1")})
	if st == nil || asString(t, st["port"]) != "Trk1" {
		t.Fatalf("import read = %v", st)
	}
	// A port at the default reads as 8.
	st = ts.read("aoss_spanning_tree_port", map[string]tftypes.Value{"id": tfString("3")})
	if p := asInt(t, st["priority"]); p != 8 {
		t.Fatalf("port 3 priority = %d, want 8", p)
	}
	// A trunk that does not exist drops out of state.
	if st := ts.read("aoss_spanning_tree_port", map[string]tftypes.Value{"id": tfString("Trk7")}); st != nil {
		t.Fatalf("missing trunk read = %v, want removed", st)
	}
}

func TestSpanningTreePortReadBackCatchesIgnoredCommand(t *testing.T) {
	f := trunkSwitch(t)
	emulate(f, "spanning-tree 5 priority 2")
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_spanning_tree_port")
	resp := ts.apply("aoss_spanning_tree_port", nil, ts.object(typ, stpPlan("5", 2)))
	if !hasError(resp.Diagnostics, "after the change") {
		t.Fatalf("diagnostics = %v, want a read-back mismatch error", resp.Diagnostics)
	}
}

func asInt(t *testing.T, v tftypes.Value) int64 {
	t.Helper()
	var n big.Float
	if err := v.As(&n); err != nil {
		t.Fatal(err)
	}
	i, _ := n.Int64()
	return i
}
