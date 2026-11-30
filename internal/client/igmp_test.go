package client

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestParseRunningConfigIGMP(t *testing.T) {
	cfg := `igmp filter-unknown-mcast
vlan 25
   name "Media"
   untagged 19
   no ip address
   ip igmp
   exit
vlan 30
   name "Management"
   ip igmp querier
   exit
vlan 40
   ip igmp
   exit
interface 5
   ip igmp
   exit
`
	got, err := ParseRunningConfigIGMP(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// vlan 30 has only a sub-setting; an `ip igmp` outside a vlan block
	// is not a VLAN.
	want := IGMP{FilterUnknown: true, VLANs: []int{25, 40}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseRunningConfigIGMPCore0(t *testing.T) {
	got, err := ParseRunningConfigIGMP(core0RunningConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	if want := (IGMP{FilterUnknown: true, VLANs: []int{25}}); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseRunningConfigIGMPIdf02Fixture(t *testing.T) {
	data, err := readIdf02RunningConfig(t)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseRunningConfigIGMP(data)
	if err != nil {
		t.Fatal(err)
	}
	if want := (IGMP{VLANs: []int{}}); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want IGMP off", got)
	}
}

func TestBuildIGMPConfig(t *testing.T) {
	off := IGMP{VLANs: []int{}}
	core0 := IGMP{FilterUnknown: true, VLANs: []int{25}}
	tests := map[string]struct {
		current, desired IGMP
		want             []string
	}{
		"enable: vlans before filter": {
			current: off, desired: core0,
			want: []string{"vlan 25", "ip igmp", "exit", "igmp filter-unknown-mcast"},
		},
		"disable: filter before vlans": {
			current: core0, desired: off,
			want: []string{"no igmp filter-unknown-mcast", "vlan 25", "no ip igmp", "exit"},
		},
		"move vlans, filter stays": {
			current: core0, desired: IGMP{FilterUnknown: true, VLANs: []int{10, 25, 30}},
			want: []string{"vlan 10", "ip igmp", "exit", "vlan 30", "ip igmp", "exit"},
		},
		"remove a vlan": {
			current: IGMP{VLANs: []int{10, 25}}, desired: IGMP{VLANs: []int{25}},
			want: []string{"vlan 10", "no ip igmp", "exit"},
		},
		"no change": {current: core0, desired: core0, want: nil},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := BuildIGMPConfig(tc.current, tc.desired); got != strings.Join(tc.want, "\n") {
				t.Fatalf("got\n%s\nwant\n%s", got, strings.Join(tc.want, "\n"))
			}
		})
	}
}

func readIdf02RunningConfig(t *testing.T) (string, error) {
	t.Helper()
	data, err := os.ReadFile("../../fixtures/aoss/running_config.cfg")
	return string(data), err
}
