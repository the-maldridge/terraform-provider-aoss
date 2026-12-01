package provider

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// fixtureSwitch returns a fake switch serving core0's running config and
// interface summary.
func fixtureSwitch(t *testing.T) *fakeSwitch {
	t.Helper()
	return fakeSwitchFromFile(t, "../../fixtures/aoss_core0/running_config.cfg")
}

// core0Without is fixtureSwitch with every running-config line that
// starts with one of prefixes removed (indentation included), so a test
// can start with a feature core0 has configured turned off. Each prefix
// must match a line, so a re-captured fixture cannot quietly change what
// a test starts from.
func core0Without(t *testing.T, prefixes ...string) *fakeSwitch {
	t.Helper()
	f := fixtureSwitch(t)
	used := make(map[string]bool)
	var kept []string
	for _, line := range strings.SplitAfter(f.shows["show running-config"], "\n") {
		drop := false
		for _, p := range prefixes {
			if strings.HasPrefix(line, p) {
				drop, used[p] = true, true
			}
		}
		if !drop {
			kept = append(kept, line)
		}
	}
	for _, p := range prefixes {
		if !used[p] {
			t.Fatalf("core0 fixture has no line starting %q; update the test", p)
		}
	}
	f.shows["show running-config"] = strings.Join(kept, "")
	return f
}

// fakeSwitchFromFile returns a fake switch serving runningConfigPath as
// "show running-config" and the lab fixture's interface summary.
func fakeSwitchFromFile(t *testing.T, runningConfigPath string) *fakeSwitch {
	t.Helper()
	rc, err := os.ReadFile(runningConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	ifaces, err := os.ReadFile("../../fixtures/aoss_core0/shows/show_interfaces.txt")
	if err != nil {
		t.Fatal(err)
	}
	return &fakeSwitch{shows: map[string]string{
		"show running-config": string(rc),
		"show interfaces":     string(ifaces),
	}}
}

// testServer is a configured provider server backed by a fake switch.
type testServer struct {
	t       *testing.T
	server  tfprotov6.ProviderServer
	schemas *tfprotov6.GetProviderSchemaResponse
}

func newTestServer(t *testing.T, f *fakeSwitch) *testServer {
	t.Helper()
	ctx := context.Background()
	server, err := providerserver.NewProtocol6WithError(&aossProvider{version: "test", dial: f.dial})()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	ts := &testServer{t: t, server: server, schemas: schemas}
	cfg := ts.object(schemas.Provider.ValueType(), map[string]tftypes.Value{
		"host":     tftypes.NewValue(tftypes.String, "fake"),
		"username": tftypes.NewValue(tftypes.String, "u"),
		"password": tftypes.NewValue(tftypes.String, "p"),
		// Close the session after each operation so tests do not leave
		// idle timers running.
		"session_idle_timeout": tftypes.NewValue(tftypes.String, "0s"),
		"save_config":          tftypes.NewValue(tftypes.Bool, nil),
	})
	resp, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	failOnDiags(t, "ConfigureProvider", resp.Diagnostics)
	return ts
}

// resourceType returns the object type of a resource's state.
func (ts *testServer) resourceType(typ string) tftypes.Type {
	ts.t.Helper()
	s, ok := ts.schemas.ResourceSchemas[typ]
	if !ok {
		ts.t.Fatalf("unknown resource type %s", typ)
	}
	return s.ValueType()
}

// object builds a DynamicValue of typ with vals set and every other
// attribute null.
func (ts *testServer) object(typ tftypes.Type, vals map[string]tftypes.Value) *tfprotov6.DynamicValue {
	ts.t.Helper()
	obj := typ.(tftypes.Object)
	all := make(map[string]tftypes.Value, len(obj.AttributeTypes))
	for name, at := range obj.AttributeTypes {
		if v, ok := vals[name]; ok {
			all[name] = v
		} else {
			all[name] = tftypes.NewValue(at, nil)
		}
	}
	dv, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, all))
	if err != nil {
		ts.t.Fatal(err)
	}
	return &dv
}

// null is a null DynamicValue of typ: the planned state of a delete.
func (ts *testServer) null(typ tftypes.Type) *tfprotov6.DynamicValue {
	dv, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, nil))
	if err != nil {
		ts.t.Fatal(err)
	}
	return &dv
}

// apply runs ApplyResourceChange and returns its response.
func (ts *testServer) apply(typ string, prior, planned *tfprotov6.DynamicValue) *tfprotov6.ApplyResourceChangeResponse {
	ts.t.Helper()
	ot := ts.resourceType(typ)
	if prior == nil {
		prior = ts.null(ot)
	}
	resp, err := ts.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:     typ,
		PriorState:   prior,
		PlannedState: planned,
		Config:       planned,
	})
	if err != nil {
		ts.t.Fatalf("ApplyResourceChange %s: %v", typ, err)
	}
	return resp
}

// read runs ReadResource on a state holding only the given attributes and
// returns the new state as attribute values, or nil if the resource was
// removed.
func (ts *testServer) read(typ string, vals map[string]tftypes.Value) map[string]tftypes.Value {
	ts.t.Helper()
	ot := ts.resourceType(typ)
	resp, err := ts.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName:     typ,
		CurrentState: ts.object(ot, vals),
	})
	if err != nil {
		ts.t.Fatalf("ReadResource %s: %v", typ, err)
	}
	failOnDiags(ts.t, "ReadResource "+typ, resp.Diagnostics)
	return ts.attrs(ot, resp.NewState)
}

// attrs decodes a state DynamicValue; nil means a null (removed) state.
func (ts *testServer) attrs(typ tftypes.Type, dv *tfprotov6.DynamicValue) map[string]tftypes.Value {
	ts.t.Helper()
	if dv == nil {
		return nil
	}
	raw, err := dv.Unmarshal(typ)
	if err != nil {
		ts.t.Fatal(err)
	}
	if raw.IsNull() {
		return nil
	}
	var out map[string]tftypes.Value
	if err := raw.As(&out); err != nil {
		ts.t.Fatal(err)
	}
	return out
}

func tfString(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }
func tfBool(b bool) tftypes.Value     { return tftypes.NewValue(tftypes.Bool, b) }
func tfInt(n int64) tftypes.Value     { return tftypes.NewValue(tftypes.Number, n) }

func tfStringSet(vals ...string) tftypes.Value {
	elems := make([]tftypes.Value, 0, len(vals))
	for _, v := range vals {
		elems = append(elems, tfString(v))
	}
	return tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, elems)
}

func tfIntSet(vals ...int64) tftypes.Value {
	elems := make([]tftypes.Value, 0, len(vals))
	for _, v := range vals {
		elems = append(elems, tfInt(v))
	}
	return tftypes.NewValue(tftypes.Set{ElementType: tftypes.Number}, elems)
}

// asString, asBool and asInt decode a single attribute value.
func asString(t *testing.T, v tftypes.Value) string {
	t.Helper()
	var s string
	if err := v.As(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func asBool(t *testing.T, v tftypes.Value) bool {
	t.Helper()
	var b bool
	if err := v.As(&b); err != nil {
		t.Fatal(err)
	}
	return b
}

func asStrings(t *testing.T, v tftypes.Value) []string {
	t.Helper()
	var elems []tftypes.Value
	if err := v.As(&elems); err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(elems))
	for _, e := range elems {
		out = append(out, asString(t, e))
	}
	return out
}

// hasWarning reports whether diags carries a warning whose summary
// contains s.
func hasWarning(diags []*tfprotov6.Diagnostic, s string) bool {
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityWarning && strings.Contains(d.Summary, s) {
			return true
		}
	}
	return false
}

func TestVLANDeleteDefaultVLANLeavesSwitch(t *testing.T) {
	f := fixtureSwitch(t)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_vlan")
	prior := ts.object(typ, map[string]tftypes.Value{
		"id": tfString("1"), "vlan_id": tfInt(1), "name": tfString("DEFAULT_VLAN"),
		"tagged": tfStringSet(), "untagged": tfStringSet("24", "25", "26", "27", "28"), "dhcp": tfBool(true),
	})
	resp := ts.apply("aoss_vlan", prior, ts.null(typ))
	failOnDiags(t, "delete vlan 1", resp.Diagnostics)
	if !hasWarning(resp.Diagnostics, "Default VLAN not deleted") {
		t.Fatalf("diagnostics = %v, want a default-VLAN warning", resp.Diagnostics)
	}
	if got := ts.attrs(typ, resp.NewState); got != nil {
		t.Fatalf("new state = %v, want removed", got)
	}
	if len(f.removed) != 0 || len(f.config) != 0 {
		t.Fatalf("switch changed: removed=%v config=%v", f.removed, f.config)
	}
}

func TestVLANDeleteOtherVLANStillDeletes(t *testing.T) {
	f := fixtureSwitch(t)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_vlan")
	prior := ts.object(typ, map[string]tftypes.Value{
		"id": tfString("10"), "vlan_id": tfInt(10), "name": tfString("LAN"),
		"tagged": tfStringSet(), "untagged": tfStringSet(), "dhcp": tfBool(false),
	})
	resp := ts.apply("aoss_vlan", prior, ts.null(typ))
	// The fake switch keeps reporting VLAN 10 after the delete, so the
	// read-back check fails; what matters here is that it was attempted.
	if len(f.removed) != 1 || f.removed[0] != 10 {
		t.Fatalf("removed = %v, want [10] (diagnostics %v)", f.removed, resp.Diagnostics)
	}
}

func TestVLANCreateDefaultVLANDiffsAgainstSwitch(t *testing.T) {
	f := fixtureSwitch(t)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_vlan")
	// core0's VLAN 1 is untagged 1-18, 27-28 and both trunks, with no IP
	// address. Planning it without 28 must only drop 28; without reading
	// the current state the provider would resend the whole VLAN and
	// never remove 28.
	untagged := []string{"27", "Trk1", "Trk2"}
	for p := 1; p <= 18; p++ {
		untagged = append(untagged, strconv.Itoa(p))
	}
	planned := ts.object(typ, map[string]tftypes.Value{
		"id": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "vlan_id": tfInt(1), "name": tfString("DEFAULT_VLAN"),
		"tagged": tfStringSet(), "untagged": tfStringSet(untagged...), "dhcp": tfBool(false),
	})
	resp := ts.apply("aoss_vlan", nil, planned)
	failOnDiags(t, "create vlan 1", resp.Diagnostics)
	want := "vlan 1\nno untagged 28\nexit"
	if len(f.config) != 1 || f.config[0] != want {
		t.Fatalf("config sent %q, want %q", f.config, want)
	}
}
