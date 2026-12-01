package client

import (
	"net/netip"
	"os"
	"reflect"
	"strconv"
	"testing"
)

// core0's running config is a fully configured switch: trunks, DHCP
// snooping, authorization groups and enforcement, spanning-tree
// priorities, a static route and hardened management. Every
// running-config parser is checked against it, which the sparse lab
// fixture cannot do.
func core0RunningConfig(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../fixtures/aoss_core0/running_config.cfg")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCore0RunningConfig(t *testing.T) {
	rc := core0RunningConfig(t)

	t.Run("template", func(t *testing.T) {
		got, err := ParseRunningConfig(rc)
		if err != nil {
			t.Fatal(err)
		}
		want := RunningConfig{Release: "YA.16.11.0026", Hostname: "core0", ManagementVLAN: "30", PrimaryVLAN: "10"}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("trunks", func(t *testing.T) {
		got, err := ParseRunningConfigTrunks(rc)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]TrunkConfig{
			"trk1": {Name: "trk1", Ports: []string{"25", "26"}, Mode: "lacp"},
			"trk2": {Name: "trk2", Ports: []string{"23", "24"}, Mode: "lacp"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v", got)
		}
	})

	t.Run("vlans", func(t *testing.T) {
		got, err := ParseRunningConfigVLANs(rc)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 8 {
			t.Fatalf("parsed %d vlans, want 8", len(got))
		}
		trunks := []string{"Trk1", "Trk2"}
		for id, want := range map[int]VLANConfig{
			// `no untagged 19-22` then `untagged 1-18,27-28,Trk1-Trk2`.
			1:   {ID: 1, Name: "DEFAULT_VLAN", Tagged: []string{}, Untagged: append(seqMembers(1, 18), "27", "28", "Trk1", "Trk2")},
			25:  {ID: 25, Name: "Media", Tagged: trunks, Untagged: []string{"19"}},
			30:  {ID: 30, Name: "Management", Tagged: trunks, Untagged: []string{"21", "22"}, DHCP: true},
			112: {ID: 112, Name: "Stargate", Tagged: trunks, Untagged: []string{"20"}},
		} {
			if !reflect.DeepEqual(got[id], want) {
				t.Errorf("vlan %d = %+v, want %+v", id, got[id], want)
			}
		}
	})

	t.Run("interfaces", func(t *testing.T) {
		got, err := ParseRunningConfigInterfaces(rc)
		if err != nil {
			t.Fatal(err)
		}
		// Ports 1-18 and 27-28 are disabled; 19-24 are named. The
		// `interface Trk1` block is not a port.
		if len(got) != 26 {
			t.Fatalf("parsed %d ports, want 26", len(got))
		}
		for port, want := range map[int]InterfaceConfig{
			1:  {Port: 1, Shutdown: true},
			19: {Port: 19, Name: "pageport"},
			24: {Port: 24, Name: "sneakyserve-trunk"},
			28: {Port: 28, Shutdown: true},
		} {
			if got[port] != want {
				t.Errorf("port %d = %+v, want %+v", port, got[port], want)
			}
		}
	})

	t.Run("routes", func(t *testing.T) {
		got, err := ParseRunningConfigRoutes(rc)
		if err != nil {
			t.Fatal(err)
		}
		want := []StaticRoute{{Destination: netip.MustParsePrefix("0.0.0.0/0"), NextHop: "172.16.34.1"}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v", got)
		}
	})

	t.Run("management services", func(t *testing.T) {
		// core0 was captured with plaintext web management on (no
		// "no web-management" line).
		got := ParseRunningConfigManagementServices(rc)
		if want := (ManagementServices{WebPlaintext: true, WebSSL: true}); got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("snmp communities", func(t *testing.T) {
		got, err := ParseRunningConfigSNMPCommunities(rc)
		if err != nil {
			t.Fatal(err)
		}
		// The switch prints `operator` once it was sent explicitly.
		want := map[string]SNMPCommunity{"public": {Name: "public", Access: SNMPAccessOperator, Restricted: true}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v", got)
		}
	})

	t.Run("dhcp snooping", func(t *testing.T) {
		got, err := ParseRunningConfigDHCPSnooping(rc)
		if err != nil {
			t.Fatal(err)
		}
		want := DHCPSnooping{Enabled: true, VLANs: []int{10, 15, 25, 30}, Trusted: []string{"Trk1"}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v", got)
		}
	})

	t.Run("spanning tree", func(t *testing.T) {
		got, err := ParseRunningConfigSTPPortPriorities(rc)
		if err != nil {
			t.Fatal(err)
		}
		if want := map[string]int{"Trk1": 4, "Trk2": 4}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("authorization", func(t *testing.T) {
		groups, err := ParseRunningConfigAuthGroups(rc)
		if err != nil {
			t.Fatal(err)
		}
		g := groups["readonly"]
		if g == nil || len(groups) != 1 {
			t.Fatalf("groups = %v", groups)
		}
		// Rule 6 is 83 characters: recorded with the terminal width set,
		// it arrives on one line.
		if !AuthRulesEqual(g.Rules, permits(core0Commands...)) {
			t.Fatalf("rules = %v", g.Rules)
		}
		if !reflect.DeepEqual(g.Users, []string{"monitor"}) {
			t.Fatalf("users = %v", g.Users)
		}
		method, err := ParseRunningConfigCommandAuthorization(rc)
		if err != nil || method != CommandAuthLocal {
			t.Fatalf("command authorization = %q, %v", method, err)
		}
	})
}

func seqMembers(from, to int) []string {
	var out []string
	for i := from; i <= to; i++ {
		out = append(out, strconv.Itoa(i))
	}
	return out
}
