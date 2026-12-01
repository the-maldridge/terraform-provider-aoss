package client

import (
	"os"
	"testing"
)

// TestParsersRejectHalfReadLines feeds each running-config parser a line
// cut short, as 80-column output wrapping does, and expects an error
// quoting it rather than the setting silently reading as absent.
func TestParsersRejectHalfReadLines(t *testing.T) {
	vlans := func(s string) error { _, err := ParseRunningConfigVLANs(s); return err }
	ifaces := func(s string) error { _, err := ParseRunningConfigInterfaces(s); return err }
	trunks := func(s string) error { _, err := ParseRunningConfigTrunks(s); return err }
	routes := func(s string) error { _, err := ParseRunningConfigRoutes(s); return err }
	snmp := func(s string) error { _, err := ParseRunningConfigSNMPCommunities(s); return err }
	snoop := func(s string) error { _, err := ParseRunningConfigDHCPSnooping(s); return err }
	stp := func(s string) error { _, err := ParseRunningConfigSTPPortPriorities(s); return err }
	auth := func(s string) error { _, err := ParseRunningConfigAuthGroups(s); return err }
	cmdAuth := func(s string) error { _, err := ParseRunningConfigCommandAuthorization(s); return err }
	igmp := func(s string) error { _, err := ParseRunningConfigIGMP(s); return err }
	stpGlobal := func(s string) error { _, err := ParseRunningConfigSTPGlobal(s); return err }
	system := func(s string) error { _, err := ParseRunningConfigSystemSettings(s); return err }

	tests := map[string]struct {
		parse func(string) error
		cfg   string
		line  string
	}{
		"vlan name":           {vlans, "vlan 10\n   name \"Long VLAN\n   exit\n", `   name "Long VLAN`},
		"vlan tagged":         {vlans, "vlan 10\n   tagged\n   exit\n", "   tagged"},
		"vlan no untagged":    {vlans, "vlan 10\n   no untagged\n   exit\n", "   no untagged"},
		"interface name":      {ifaces, "interface 3\n   name \"a long\n   exit\n", `   name "a long`},
		"trunk":               {trunks, "trunk 25-26 trk1\n", "trunk 25-26 trk1"},
		"route":               {routes, "ip route 10.0.0.0 255.0.0.0\n", "ip route 10.0.0.0 255.0.0.0"},
		"snmp community":      {snmp, "snmp-server community \"pub\n", `snmp-server community "pub`},
		"snooping vlan":       {snoop, "dhcp-snooping vlan\n", "dhcp-snooping vlan"},
		"stp priority":        {stp, "spanning-tree Trk1 priority\n", "spanning-tree Trk1 priority"},
		"auth rule":           {auth, `aaa authorization group "ro" 6 match-command "show interface counters"` + "\n", `aaa authorization group "ro" 6 match-command "show interface counters"`},
		"local user group":    {auth, `aaa authentication local-user "monitor" group` + "\n", `aaa authentication local-user "monitor" group`},
		"local user name":     {auth, `aaa authentication local-user "moni` + "\n", `aaa authentication local-user "moni`},
		"local user group 2":  {auth, `aaa authentication local-user "monitor" group "read` + "\n", `aaa authentication local-user "monitor" group "read`},
		"command auth":        {cmdAuth, "aaa authorization commands\n", "aaa authorization commands"},
		"igmp":                {igmp, "igmp\n", "igmp"},
		"stp bridge priority": {stpGlobal, "spanning-tree priority\n", "spanning-tree priority"},
		"stp mode":            {stpGlobal, "spanning-tree mode\n", "spanning-tree mode"},
		"activate":            {system, "activate provision\n", "activate provision"},
		"no dhcp":             {system, "no dhcp\n", "no dhcp"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := tc.parse(tc.cfg)
			if err == nil {
				t.Fatal("expected an error")
			}
			if want := halfRead(tc.line).Error(); err.Error() != want {
				t.Fatalf("error = %v, want %v", err, want)
			}
		})
	}
}

// TestParsersAcceptRealConfigs makes sure the checks do not fire on the
// captured lab running config.
func TestParsersAcceptRealConfigs(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss_core0/running_config.cfg")
	if err != nil {
		t.Fatal(err)
	}
	cfg := string(data) + "\n" + snoopingCfg + core0AAA + "aaa authentication local-user \"x\" aging-period 30\n"
	for name, parse := range map[string]func(string) error{
		"vlans":      func(s string) error { _, err := ParseRunningConfigVLANs(s); return err },
		"interfaces": func(s string) error { _, err := ParseRunningConfigInterfaces(s); return err },
		"trunks":     func(s string) error { _, err := ParseRunningConfigTrunks(s); return err },
		"routes":     func(s string) error { _, err := ParseRunningConfigRoutes(s); return err },
		"snmp":       func(s string) error { _, err := ParseRunningConfigSNMPCommunities(s); return err },
		"snooping":   func(s string) error { _, err := ParseRunningConfigDHCPSnooping(s); return err },
		"stp":        func(s string) error { _, err := ParseRunningConfigSTPPortPriorities(s); return err },
		"auth":       func(s string) error { _, err := ParseRunningConfigAuthGroups(s); return err },
		"cmd auth":   func(s string) error { _, err := ParseRunningConfigCommandAuthorization(s); return err },
		"igmp":       func(s string) error { _, err := ParseRunningConfigIGMP(s); return err },
		"stp global": func(s string) error { _, err := ParseRunningConfigSTPGlobal(s); return err },
		"system":     func(s string) error { _, err := ParseRunningConfigSystemSettings(s); return err },
	} {
		if err := parse(cfg); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
