package client

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

const snoopingCfg = `hostname "core0"
dhcp-snooping
dhcp-snooping vlan 10 15 25 30
trunk 25-26 trk1 lacp
interface 13
   name "t-mobile"
   exit
interface 24
   name "uplink"
   dhcp-snooping trust
   exit
interface Trk1
   dhcp-snooping trust
   exit
vlan 1
   name "DEFAULT_VLAN"
   exit
`

func TestParseRunningConfigInterfaceBlocks(t *testing.T) {
	got := ParseRunningConfigInterfaceBlocks(snoopingCfg)
	want := map[string][]string{
		"13":   {`name "t-mobile"`},
		"24":   {`name "uplink"`, "dhcp-snooping trust"},
		"Trk1": {"dhcp-snooping trust"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("blocks = %v, want %v", got, want)
	}
}

func TestParseRunningConfigDHCPSnooping(t *testing.T) {
	got, err := ParseRunningConfigDHCPSnooping(snoopingCfg)
	if err != nil {
		t.Fatal(err)
	}
	want := DHCPSnooping{Enabled: true, VLANs: []int{10, 15, 25, 30}, Trusted: []string{"24", "Trk1"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseRunningConfigDHCPSnoopingRangesAndMultipleLines(t *testing.T) {
	got, err := ParseRunningConfigDHCPSnooping("dhcp-snooping vlan 10 20-22\ndhcp-snooping vlan 5\n")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.VLANs, []int{5, 10, 20, 21, 22}) || got.Enabled {
		t.Fatalf("got %+v", got)
	}
	if _, err := ParseRunningConfigDHCPSnooping("dhcp-snooping vlan 10 x\n"); err == nil {
		t.Fatal("expected error for a bad vlan id")
	}
}

func TestParseRunningConfigDHCPSnoopingFixture(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss/running_config.cfg")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseRunningConfigDHCPSnooping(string(data))
	if err != nil {
		t.Fatal(err)
	}
	want := DHCPSnooping{VLANs: []int{}, Trusted: []string{}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want snooping absent", got)
	}
}

func TestBuildDHCPSnoopingConfig(t *testing.T) {
	off := DHCPSnooping{VLANs: []int{}, Trusted: []string{}}
	on := DHCPSnooping{Enabled: true, VLANs: []int{10, 15}, Trusted: []string{"Trk1"}}
	tests := map[string]struct {
		current, desired DHCPSnooping
		want             string
	}{
		"enable from nothing: trust and vlans first": {
			current: off,
			desired: on,
			want:    "interface Trk1\ndhcp-snooping trust\nexit\ndhcp-snooping vlan 10 15\ndhcp-snooping",
		},
		"disable everything: disable first": {
			current: on,
			desired: off,
			want:    "no dhcp-snooping\nno dhcp-snooping vlan 10 15\ninterface Trk1\nno dhcp-snooping trust\nexit",
		},
		"change vlans and trust while enabled": {
			current: on,
			desired: DHCPSnooping{Enabled: true, VLANs: []int{15, 30}, Trusted: []string{"24", "Trk1"}},
			want:    "interface 24\ndhcp-snooping trust\nexit\ndhcp-snooping vlan 30\nno dhcp-snooping vlan 10",
		},
		"no change": {current: on, desired: on, want: ""},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := BuildDHCPSnoopingConfig(tc.current, tc.desired); got != tc.want {
				t.Fatalf("got\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

func TestBuildDHCPSnoopingConfigReplays(t *testing.T) {
	// From nothing, replaying the generated lines as if they were the
	// running config must parse back to the desired state. Indent the
	// interface block bodies as the switch does.
	desired := DHCPSnooping{Enabled: true, VLANs: []int{10, 15, 25, 30}, Trusted: []string{"Trk1", "Trk2"}}
	gen := BuildDHCPSnoopingConfig(DHCPSnooping{VLANs: []int{}, Trusted: []string{}}, desired)
	var rc []string
	for _, l := range strings.Split(gen, "\n") {
		if l == "dhcp-snooping trust" || l == "exit" {
			l = "   " + l
		}
		rc = append(rc, l)
	}
	got, err := ParseRunningConfigDHCPSnooping(strings.Join(rc, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, desired) {
		t.Fatalf("replayed %+v, want %+v", got, desired)
	}
}
