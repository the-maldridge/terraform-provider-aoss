package client

import (
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestParseVersion(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss_core0/show_version.txt")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	got, err := ParseVersion(string(data))
	if err != nil {
		t.Fatalf("ParseVersion: %v", err)
	}
	want := Version{
		BuildDate:  "Jun 17 2025 02:34:30",
		Version:    "YA.16.11.0026",
		BootImage:  "Primary",
		RomVersion: "YA.15.20",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseVersion() = %+v, want %+v", got, want)
	}
}

func TestParseSystem(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss_core0/shows/show_system.txt")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	got, err := ParseSystem(string(data))
	if err != nil {
		t.Fatalf("ParseSystem: %v", err)
	}
	want := System{
		SystemName:       "core0",
		SoftwareRevision: "YA.16.11.0026",
		BaseMAC:          "e0071b-9715a0",
		RomVersion:       "YA.15.20",
		Serial:           "CN68FP41RN",
		Uptime:           "4 days",
		MemTotal:         "67,108,864",
		MemFree:          "37,297,916",
		CPUUtil:          "47",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseSystem() = %+v, want %+v", got, want)
	}
}

func TestParseTime(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss_core0/shows/show_time.txt")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	got, err := ParseTime(string(data))
	if err != nil {
		t.Fatalf("ParseTime: %v", err)
	}
	want := Time{
		DayOfWeek: "Tue",
		Month:     "Dec",
		Day:       "1",
		Time:      "04:57:17",
		Year:      "2026",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseTime() = %+v, want %+v", got, want)
	}
}

func TestParseArp(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss_core0/shows/show_arp.txt")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	got, err := ParseArp(string(data))
	if err != nil {
		t.Fatalf("ParseArp: %v", err)
	}
	// Both neighbors are reached through trunks.
	want := []ArpEntry{
		{IP: "172.16.34.1", MAC: "f41e57-36fd7c", Type: "dynamic", Port: "Trk1"},
		{IP: "172.16.34.3", MAC: "002590-f492a0", Type: "dynamic", Port: "Trk2"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseArp() = %+v, want %+v", got, want)
	}
}

func TestParseIPRoute(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss_core0/shows/show_ip_route.txt")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	got, err := ParseIPRoute(string(data))
	if err != nil {
		t.Fatalf("ParseIPRoute: %v", err)
	}
	cases := []struct {
		name string
		want IPRoute
	}{
		{
			name: "default static",
			want: IPRoute{
				Destination: "0.0.0.0/0",
				Gateway:     "172.16.34.1",
				VLAN:        "30",
				Type:        "static",
				SubType:     "",
				Metric:      "1",
				Distance:    "1",
			},
		},
		{
			name: "loopback reject",
			want: IPRoute{
				Destination: "127.0.0.0/8",
				Gateway:     "reject",
				VLAN:        "",
				Type:        "static",
				SubType:     "",
				Metric:      "0",
				Distance:    "0",
			},
		},
		{
			name: "loopback connected",
			want: IPRoute{
				Destination: "127.0.0.1/32",
				Gateway:     "",
				VLAN:        "",
				Type:        "connected",
				SubType:     "",
				Metric:      "1",
				Distance:    "0",
			},
		},
		{
			name: "management connected",
			want: IPRoute{
				Destination: "172.16.34.0/24",
				Gateway:     "Management",
				VLAN:        "30",
				Type:        "connected",
				SubType:     "",
				Metric:      "1",
				Distance:    "0",
			},
		},
	}
	if len(got) != len(cases) {
		t.Fatalf("ParseIPRoute() returned %d rows, want %d: %+v", len(got), len(cases), got)
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !reflect.DeepEqual(got[i], tc.want) {
				t.Errorf("ParseIPRoute()[%d] = %+v, want %+v", i, got[i], tc.want)
			}
		})
	}
}

func TestParseVLAN(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss_core0/shows/show_vlan.txt")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	got, err := ParseVLAN(string(data))
	if err != nil {
		t.Fatalf("ParseVLAN: %v", err)
	}
	names := map[string]string{
		"1":   "DEFAULT_VLAN",
		"10":  "LAN",
		"15":  "Trusted",
		"20":  "WAN",
		"25":  "Media",
		"30":  "Management",
		"101": "Peering",
		"112": "Stargate",
	}
	if len(got) != len(names) {
		t.Fatalf("ParseVLAN() returned %d rows, want %d: %+v", len(got), len(names), got)
	}
	for _, row := range got {
		want := VLAN{
			ID:     row.ID,
			Name:   names[row.ID],
			Status: "Port-based",
			Voice:  "No",
			Jumbo:  "No",
		}
		if !reflect.DeepEqual(row, want) {
			t.Errorf("ParseVLAN() row = %+v, want %+v", row, want)
		}
	}
}

func TestParseInterfaces(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss_core0/shows/show_interfaces.txt")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	got, err := ParseInterfaces(string(data))
	if err != nil {
		t.Fatalf("ParseInterfaces: %v", err)
	}
	// Ports with traffic, and the trunk members (23-24 in Trk2, 25-26 in
	// Trk1); every other port is idle.
	busy := map[int]InterfaceCounters{
		14: {TotalBytes: "1,818,425,265", TotalFrames: "1,733,382", ErrorsRx: "17"},
		19: {TotalBytes: "52,309,797", TotalFrames: "157,116"},
		21: {TotalBytes: "29,848,830", TotalFrames: "416,938"},
		22: {TotalBytes: "35,012,002", TotalFrames: "462,691"},
		23: {Trunk: "Trk2", TotalBytes: "1,775,928,690", TotalFrames: "3,864,406"},
		24: {Trunk: "Trk2", TotalBytes: "1,192,919,035", TotalFrames: "2,986,159"},
		25: {Trunk: "Trk1", TotalBytes: "3,179,554,008", TotalFrames: "6,021,754"},
		26: {Trunk: "Trk1", TotalBytes: "1,042,059,377", TotalFrames: "2,955,756"},
	}
	want := make([]InterfaceCounters, 0, 28)
	for port := 1; port <= 28; port++ {
		ic := InterfaceCounters{TotalBytes: "0", TotalFrames: "0", ErrorsRx: "0"}
		if b, ok := busy[port]; ok {
			ic = b
			if ic.ErrorsRx == "" {
				ic.ErrorsRx = "0"
			}
		}
		ic.Port = strconv.Itoa(port)
		ic.DropsTx = "0"
		ic.FlowCtrl = "off"
		want = append(want, ic)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseInterfaces() = %+v, want %+v", got, want)
	}
}

func TestParseInterfacesTrunkMembers(t *testing.T) {
	input := `
 Status and Counters - Port Counters

                                                                     Flow
  Port       Total Bytes    Total Frames   Errors Rx    Drops Tx     Ctrl
  ---------- -------------- -------------- ------------ ------------ ----
  9-Trk1     0              0              0            0            off
  10-Trk1    0              0              0            0            off
  24         81,140,314     827,733        0            0            off
`
	got, err := ParseInterfaces(input)
	if err != nil {
		t.Fatalf("ParseInterfaces: %v", err)
	}
	want := []InterfaceCounters{
		{Port: "9", Trunk: "Trk1", TotalBytes: "0", TotalFrames: "0", ErrorsRx: "0", DropsTx: "0", FlowCtrl: "off"},
		{Port: "10", Trunk: "Trk1", TotalBytes: "0", TotalFrames: "0", ErrorsRx: "0", DropsTx: "0", FlowCtrl: "off"},
		{Port: "24", Trunk: "", TotalBytes: "81,140,314", TotalFrames: "827,733", ErrorsRx: "0", DropsTx: "0", FlowCtrl: "off"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseInterfaces() = %+v, want %+v", got, want)
	}
}

func TestParseInterfaceDetail(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss_core0/shows/show_interface_detail.txt")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	got, err := ParseInterfaceDetail(string(data))
	if err != nil {
		t.Fatalf("ParseInterfaceDetail: %v", err)
	}
	zero := make(map[string]string)
	for _, field := range []string{
		"bytes_rx", "bytes_tx", "unicast_rx", "unicast_tx", "bcast_mcast_rx",
		"bcast_mcast_tx", "fcs_rx", "drops_tx", "alignment_rx", "collisions_tx",
		"runts_rx", "late_collisions_tx", "giants_rx", "excessive_collisions",
		"total_rx_errors", "deferred_tx", "discard_rx", "out_queue_len",
		"unknown_protos", "rate_rx_bps", "rate_tx_bps", "rate_unicast_rx_pps",
		"rate_unicast_tx_pps", "rate_bmcast_rx_pps", "rate_bmcast_tx_pps",
		"utilization_rx", "utilization_tx",
	} {
		zero[field] = "0"
	}
	want := InterfaceDetail{
		Port:                "1",
		Name:                "",
		MACAddress:          "e0071b-9715bf",
		LinkStatus:          "Down",
		PortEnabled:         "No",
		BytesRx:             zero["bytes_rx"],
		BytesTx:             zero["bytes_tx"],
		UnicastRx:           zero["unicast_rx"],
		UnicastTx:           zero["unicast_tx"],
		BcastMcastRx:        zero["bcast_mcast_rx"],
		BcastMcastTx:        zero["bcast_mcast_tx"],
		FCSRx:               zero["fcs_rx"],
		DropsTx:             zero["drops_tx"],
		AlignmentRx:         zero["alignment_rx"],
		CollisionsTx:        zero["collisions_tx"],
		RuntsRx:             zero["runts_rx"],
		LateCollisionsTx:    zero["late_collisions_tx"],
		GiantsRx:            zero["giants_rx"],
		ExcessiveCollisions: zero["excessive_collisions"],
		TotalRxErrors:       zero["total_rx_errors"],
		DeferredTx:          zero["deferred_tx"],
		DiscardRx:           zero["discard_rx"],
		OutQueueLen:         zero["out_queue_len"],
		UnknownProtos:       zero["unknown_protos"],
		RateRxBps:           zero["rate_rx_bps"],
		RateTxBps:           zero["rate_tx_bps"],
		RateUnicastRxPps:    zero["rate_unicast_rx_pps"],
		RateUnicastTxPps:    zero["rate_unicast_tx_pps"],
		RateBmcastRxPps:     zero["rate_bmcast_rx_pps"],
		RateBmcastTxPps:     zero["rate_bmcast_tx_pps"],
		UtilizationRx:       zero["utilization_rx"],
		UtilizationTx:       zero["utilization_tx"],
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseInterfaceDetail() = %+v, want %+v", got, want)
	}
}

func TestParseLLDPNeighbors(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss_core0/shows/show_lldp_remote.txt")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	got, err := ParseLLDPNeighbors(string(data))
	if err != nil {
		t.Fatalf("ParseLLDPNeighbors: %v", err)
	}
	// Port 22's system name has a space in it.
	want := []LLDPNeighbor{
		{LocalPort: "22", ChassisID: "cme00.nonroutab...", PortID: "FastEthernet0/0", PortDescr: "", SysName: "Cisco 2811"},
		{LocalPort: "25", ChassisID: "f4 1e 57 36 fd 7c", PortID: "sfp-sfpplus12", PortDescr: "br0/bo...", SysName: "edge0"},
		{LocalPort: "25", ChassisID: "edge0", PortID: "br0/bond0/sfp-s...", PortDescr: "", SysName: "MikroTik"},
		{LocalPort: "26", ChassisID: "f4 1e 57 36 fd 7c", PortID: "sfp-sfpplus11", PortDescr: "br0/bo...", SysName: "edge0"},
		{LocalPort: "26", ChassisID: "matrix-edge", PortID: "br0/sfp1", PortDescr: "", SysName: "MikroTik"},
		{LocalPort: "26", ChassisID: "matrix-edge", PortID: "peer0", PortDescr: "", SysName: "MikroTik"},
		{LocalPort: "26", ChassisID: "f4 1e 57 36 fd 7c", PortID: "mgmt0", PortDescr: "mgmt0", SysName: "edge0"},
		{LocalPort: "26", ChassisID: "f4 1e 57 36 fd 7c", PortID: "gate0", PortDescr: "gate0", SysName: "edge0"},
		{LocalPort: "26", ChassisID: "f4 1e 57 36 fd 7c", PortID: "lan0", PortDescr: "lan0", SysName: "edge0"},
		{LocalPort: "26", ChassisID: "f4 1e 57 36 fd 7c", PortID: "peer0", PortDescr: "peer0", SysName: "edge0"},
		{LocalPort: "26", ChassisID: "f4 1e 57 36 fd 7c", PortID: "wan0", PortDescr: "wan0", SysName: "edge0"},
		{LocalPort: "26", ChassisID: "f4 1e 57 36 fd 7c", PortID: "trust0", PortDescr: "trust0", SysName: "edge0"},
		{LocalPort: "26", ChassisID: "f4 1e 57 36 fd 7c", PortID: "media0", PortDescr: "media0", SysName: "edge0"},
		{LocalPort: "26", ChassisID: "edge0", PortID: "br0/bond0/sfp-s...", PortDescr: "", SysName: "MikroTik"},
		{LocalPort: "26", ChassisID: "edge0", PortID: "mgmt0", PortDescr: "", SysName: "MikroTik"},
		{LocalPort: "26", ChassisID: "edge0", PortID: "gate0", PortDescr: "", SysName: "MikroTik"},
		{LocalPort: "26", ChassisID: "edge0", PortID: "lan0", PortDescr: "", SysName: "MikroTik"},
		{LocalPort: "26", ChassisID: "edge0", PortID: "peer0", PortDescr: "", SysName: "MikroTik"},
		{LocalPort: "26", ChassisID: "edge0", PortID: "wan0", PortDescr: "", SysName: "MikroTik"},
		{LocalPort: "26", ChassisID: "edge0", PortID: "trust0", PortDescr: "", SysName: "MikroTik"},
		{LocalPort: "26", ChassisID: "edge0", PortID: "media0", PortDescr: "", SysName: "MikroTik"},
		{LocalPort: "26", ChassisID: "edge0", PortID: "br0/sfp-sfpplus4", PortDescr: "", SysName: "MikroTik"},
		{LocalPort: "26", ChassisID: "edge0", PortID: "peer_internal", PortDescr: "", SysName: "MikroTik"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseLLDPNeighbors() = %+v, want %+v", got, want)
	}
}

func TestParseLLDPInfo(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss_core0/shows/show_lldp_local.txt")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	got, err := ParseLLDPInfo(string(data))
	if err != nil {
		t.Fatalf("ParseLLDPInfo: %v", err)
	}
	want := LLDPInfo{
		ChassisID:           "e0 07 1b 97 15 a0",
		SystemName:          "core0",
		SystemDescription:   "HP J9773A 2530-24G-PoEP Switch, revision YA.16.11.00...",
		SystemCapsSupported: "bridge",
		SystemCapsEnabled:   "bridge",
		MgmtType:            "ipv4",
		MgmtAddress:         "172.16.34.2",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseLLDPInfo() = %+v, want %+v", got, want)
	}
}

func TestParseRunningConfig(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss_core0/running_config.cfg")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	got, err := ParseRunningConfig(string(data))
	if err != nil {
		t.Fatalf("ParseRunningConfig: %v", err)
	}
	want := RunningConfig{
		Release:        "YA.16.11.0026",
		Hostname:       "core0",
		ManagementVLAN: "30",
		PrimaryVLAN:    "10",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseRunningConfig() = %+v, want %+v", got, want)
	}
}

func TestParseRequiresSingleRecord(t *testing.T) {
	cases := map[string]struct {
		parse func(string) (any, error)
	}{
		"version":        {func(s string) (any, error) { return ParseVersion(s) }},
		"system":         {func(s string) (any, error) { return ParseSystem(s) }},
		"time":           {func(s string) (any, error) { return ParseTime(s) }},
		"interface":      {func(s string) (any, error) { return ParseInterfaceDetail(s) }},
		"lldp_local":     {func(s string) (any, error) { return ParseLLDPInfo(s) }},
		"running_config": {func(s string) (any, error) { return ParseRunningConfig(s) }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := tc.parse("")
			if err == nil || !strings.Contains(err.Error(), "got 0 records, want 1") {
				t.Errorf("parse(\"\") error = %v, want ... got 0 records, want 1", err)
			}
		})
	}
}
