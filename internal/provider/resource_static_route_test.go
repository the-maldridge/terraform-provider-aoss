package provider

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestStaticRouteValidators(t *testing.T) {
	tests := map[string]struct {
		check   func(string) error
		value   string
		wantErr string
	}{
		"default route": {check: validateDestination, value: "0.0.0.0/0"},
		"host bits":     {check: validateDestination, value: "10.1.0.0/8", wantErr: `use "10.0.0.0/8"`},
		"no prefix len": {check: validateDestination, value: "10.0.0.0", wantErr: "not a prefix"},
		"gateway":       {check: validateNextHop, value: "192.0.2.1"},
		"blackhole":     {check: validateNextHop, value: "blackhole"},
		"uppercase":     {check: validateNextHop, value: "Reject", wantErr: `written as "reject"`},
		"hostname gw":   {check: validateNextHop, value: "gw.example", wantErr: "not an IPv4 address"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			checkDiags(t, stringDiags(stringFunc{check: tc.check}, "x", tc.value), tc.wantErr != "", tc.wantErr)
		})
	}
}

func TestParseRouteID(t *testing.T) {
	r, err := parseRouteID("10.0.0.0/8,10.1.1.1")
	if err != nil || r.Key() != "10.0.0.0/8,10.1.1.1" {
		t.Fatalf("parseRouteID = %+v, %v", r, err)
	}
	for _, bad := range []string{"10.0.0.0/8", "10.0.0.0/8,", "x,10.1.1.1", "10.0.0.0/8,vlan 10"} {
		if _, err := parseRouteID(bad); err == nil {
			t.Errorf("parseRouteID(%q): expected error", bad)
		}
	}
}

func TestStaticRouteLifecycle(t *testing.T) {
	f := fixtureSwitch(t)
	f.onConfig = func(input string) {
		rc := f.shows["show running-config"]
		if strings.HasPrefix(input, "no ") {
			rc = strings.Replace(rc, strings.TrimPrefix(input, "no ")+"\n", "", 1)
		} else {
			rc = strings.TrimRight(rc, "\n") + "\n" + input + "\n"
		}
		f.shows["show running-config"] = rc
	}
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_static_route")

	// Create.
	planned := ts.object(typ, map[string]tftypes.Value{
		"id":          tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		"destination": tfString("10.0.0.0/8"),
		"next_hop":    tfString("192.0.2.1"),
	})
	resp := ts.apply("aoss_static_route", nil, planned)
	failOnDiags(t, "create", resp.Diagnostics)
	if want := "ip route 10.0.0.0 255.0.0.0 192.0.2.1"; len(f.config) != 1 || f.config[0] != want {
		t.Fatalf("config sent %q, want %q", f.config, want)
	}
	state := ts.attrs(typ, resp.NewState)
	if id := asString(t, state["id"]); id != "10.0.0.0/8,192.0.2.1" {
		t.Fatalf("id = %q", id)
	}

	// Import and refresh of the fixture's existing default route.
	got := ts.read("aoss_static_route", map[string]tftypes.Value{"id": tfString("0.0.0.0/0,172.16.34.1")})
	if got == nil || asString(t, got["destination"]) != "0.0.0.0/0" || asString(t, got["next_hop"]) != "172.16.34.1" {
		t.Fatalf("read default route = %v", got)
	}
	// A route that is not on the switch drops out of state.
	if got := ts.read("aoss_static_route", map[string]tftypes.Value{"id": tfString("172.16.0.0/12,192.0.2.1")}); got != nil {
		t.Fatalf("read missing route = %v, want removed", got)
	}

	// Delete.
	resp = ts.apply("aoss_static_route", resp.NewState, ts.null(typ))
	failOnDiags(t, "delete", resp.Diagnostics)
	if want := "no ip route 10.0.0.0 255.0.0.0 192.0.2.1"; len(f.config) != 2 || f.config[1] != want {
		t.Fatalf("config sent %q, want delete %q", f.config, want)
	}
	if got := ts.read("aoss_static_route", map[string]tftypes.Value{"id": tfString("10.0.0.0/8,192.0.2.1")}); got != nil {
		t.Fatalf("route still read after delete: %v", got)
	}
}
