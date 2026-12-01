package client

import (
	"net/netip"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestParseRunningConfigRoutes(t *testing.T) {
	cfg := strings.Join([]string{
		"hostname \"x\"",
		"ip route 0.0.0.0 0.0.0.0 172.16.34.1",
		"ip route 10.0.0.0 255.0.0.0 10.1.1.1",
		"ip route 10.0.0.0 255.0.0.0 10.1.1.2 metric 5",
		"ip route 192.0.2.0 255.255.255.0 blackhole",
		"ip route 198.51.100.0 255.255.255.128 reject",
		"ip route 203.0.113.0 255.255.255.0 vlan 10",
		"vlan 1",
		"   ip route 1.2.3.0 255.255.255.0 9.9.9.9",
		"   exit",
	}, "\n")
	got, err := ParseRunningConfigRoutes(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := []StaticRoute{
		{Destination: netip.MustParsePrefix("0.0.0.0/0"), NextHop: "172.16.34.1"},
		{Destination: netip.MustParsePrefix("10.0.0.0/8"), NextHop: "10.1.1.1"},
		{Destination: netip.MustParsePrefix("10.0.0.0/8"), NextHop: "10.1.1.2", Options: "metric 5"},
		{Destination: netip.MustParsePrefix("192.0.2.0/24"), NextHop: "blackhole"},
		{Destination: netip.MustParsePrefix("198.51.100.0/25"), NextHop: "reject"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("routes =\n%+v\nwant\n%+v", got, want)
	}
}

func TestParseRunningConfigRoutesFixture(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss_core0/running_config.cfg")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseRunningConfigRoutes(string(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Key() != "0.0.0.0/0,172.16.34.1" {
		t.Fatalf("routes = %+v", got)
	}
}

func TestParseRunningConfigRoutesBadMask(t *testing.T) {
	if _, err := ParseRunningConfigRoutes("ip route 10.0.0.0 255.0.255.0 1.1.1.1"); err == nil {
		t.Fatal("expected error for non-contiguous mask")
	}
}

func TestRouteCommand(t *testing.T) {
	tests := map[string]struct {
		dest, hop, want string
	}{
		"default":  {"0.0.0.0/0", "172.16.34.1", "ip route 0.0.0.0 0.0.0.0 172.16.34.1"},
		"slash 25": {"198.51.100.0/25", "reject", "ip route 198.51.100.0 255.255.255.128 reject"},
		"host":     {"192.0.2.7/32", "blackhole", "ip route 192.0.2.7 255.255.255.255 blackhole"},
		"class a":  {"10.0.0.0/8", "10.1.1.1", "ip route 10.0.0.0 255.0.0.0 10.1.1.1"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := RouteCommand(StaticRoute{Destination: netip.MustParsePrefix(tc.dest), NextHop: tc.hop})
			if got != tc.want {
				t.Fatalf("RouteCommand = %q, want %q", got, tc.want)
			}
			// What we send must parse back to the same route.
			routes, err := ParseRunningConfigRoutes(got)
			if err != nil || len(routes) != 1 || routes[0].Key() != tc.dest+","+tc.hop {
				t.Fatalf("round trip = %+v, %v", routes, err)
			}
		})
	}
}

func TestParseDestination(t *testing.T) {
	tests := map[string]string{
		"10.0.0.0/8":    "",
		"0.0.0.0/0":     "",
		"10.1.0.0/8":    "host bits set",
		"10.0.0.0":      "not a prefix",
		"2001:db8::/32": "not an IPv4 prefix",
	}
	for in, wantErr := range tests {
		_, err := ParseDestination(in)
		if wantErr == "" && err != nil {
			t.Errorf("%q: unexpected error %v", in, err)
		}
		if wantErr != "" && (err == nil || !strings.Contains(err.Error(), wantErr)) {
			t.Errorf("%q: error %v, want %q", in, err, wantErr)
		}
	}
}

func TestParseNextHop(t *testing.T) {
	tests := map[string]string{
		"10.1.1.1":    "10.1.1.1",
		"blackhole":   "blackhole",
		"Reject":      "reject",
		"vlan":        "",
		"2001:db8::1": "",
	}
	for in, want := range tests {
		got, err := ParseNextHop(in)
		if want == "" {
			if err == nil {
				t.Errorf("%q: expected error", in)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
	}
}
