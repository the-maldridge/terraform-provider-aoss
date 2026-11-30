package client

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestParseRunningConfigManagementServices(t *testing.T) {
	tests := map[string]struct {
		cfg  string
		want ManagementServices
	}{
		"factory defaults": {
			cfg:  "hostname \"x\"\n",
			want: ManagementServices{Telnet: true, WebPlaintext: true, TFTPServer: true},
		},
		"hardened": {
			cfg:  "no telnet-server\nno web-management\nweb-management ssl\nno tftp server\n",
			want: ManagementServices{WebSSL: true},
		},
		"ssl only disabled line ignored": {
			cfg:  "no web-management ssl\n",
			want: ManagementServices{Telnet: true, WebPlaintext: true, TFTPServer: true},
		},
		"indented lines ignored": {
			cfg:  "interface 1\n   no telnet-server\n   exit\n",
			want: ManagementServices{Telnet: true, WebPlaintext: true, TFTPServer: true},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := ParseRunningConfigManagementServices(tc.cfg); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestParseRunningConfigManagementServicesFixture(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/aoss/running_config.cfg")
	if err != nil {
		t.Fatal(err)
	}
	got := ParseRunningConfigManagementServices(string(data))
	want := ManagementServices{Telnet: false, WebPlaintext: false, WebSSL: true, TFTPServer: true}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func bptr(b bool) *bool { return &b }

func TestBuildManagementServicesConfig(t *testing.T) {
	defaults := ManagementServices{Telnet: true, WebPlaintext: true, TFTPServer: true}
	hardened := ManagementServices{WebSSL: true}
	tests := map[string]struct {
		current ManagementServices
		desired DesiredManagementServices
		want    string
	}{
		"harden from defaults": {
			current: defaults,
			desired: DesiredManagementServices{Telnet: bptr(false), WebPlaintext: bptr(false), WebSSL: bptr(true), TFTPServer: bptr(false)},
			want:    "no telnet-server\nno web-management\nweb-management ssl\nno tftp server",
		},
		"restore defaults": {
			current: hardened,
			desired: DesiredManagementServices{Telnet: bptr(true), WebPlaintext: bptr(true), WebSSL: bptr(false), TFTPServer: bptr(true)},
			want:    "telnet-server\nweb-management plaintext\nno web-management ssl\ntftp server",
		},
		"unmanaged left alone": {
			current: defaults,
			desired: DesiredManagementServices{Telnet: bptr(false)},
			want:    "no telnet-server",
		},
		"no change": {
			current: hardened,
			desired: DesiredManagementServices{Telnet: bptr(false), WebSSL: bptr(true)},
			want:    "",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := BuildManagementServicesConfig(tc.current, tc.desired)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			// From factory defaults, the generated lines are exactly what the
			// running config would show, so they must parse to the desired
			// state.
			if tc.current == defaults {
				after := ParseRunningConfigManagementServices(got)
				for _, c := range []struct {
					want *bool
					have bool
				}{
					{tc.desired.Telnet, after.Telnet},
					{tc.desired.WebPlaintext, after.WebPlaintext},
					{tc.desired.WebSSL, after.WebSSL},
					{tc.desired.TFTPServer, after.TFTPServer},
				} {
					if c.want != nil && *c.want != c.have {
						t.Errorf("replayed %q = %+v, want %+v", got, after, tc.desired)
					}
				}
			}
		})
	}
}

func TestParseRunningConfigSNMPCommunities(t *testing.T) {
	cfg := strings.Join([]string{
		`snmp-server community "public"`,
		`snmp-server community "ops" manager`,
		`snmp-server community "rw" Manager Unrestricted`,
		`snmp-server community "ro" operator unrestricted`,
		`snmp-server contact "noc"`,
	}, "\n")
	got, err := ParseRunningConfigSNMPCommunities(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]SNMPCommunity{
		"public": {Name: "public", Access: "operator", Restricted: true},
		"ops":    {Name: "ops", Access: "manager", Restricted: true},
		"rw":     {Name: "rw", Access: "manager", Restricted: false},
		"ro":     {Name: "ro", Access: "operator", Restricted: false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestSNMPCommunityCommandRoundTrip(t *testing.T) {
	for _, c := range []SNMPCommunity{
		{Name: "public", Access: "operator", Restricted: true},
		{Name: "rw!x#1", Access: "manager", Restricted: false},
	} {
		line := SNMPCommunityCommand(c)
		all, err := ParseRunningConfigSNMPCommunities(line)
		if err != nil {
			t.Fatal(err)
		}
		got := all[c.Name]
		if got != c {
			t.Fatalf("%q parsed as %+v, want %+v", line, got, c)
		}
	}
	if got := SNMPCommunityCommand(SNMPCommunity{Name: "public", Access: "operator", Restricted: true}); got != `snmp-server community "public" operator restricted` {
		t.Fatalf("command = %q", got)
	}
}

func TestValidateSNMPCommunityName(t *testing.T) {
	for _, ok := range []string{"public", "a", "Ab1!#$%&'()*+,-./:;<=>?", "@[]^_`{|}~", strings.Repeat("x", 32)} {
		if err := ValidateSNMPCommunityName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "has space", `q"uote`, `back\slash`, strings.Repeat("x", 33), "tab\t"} {
		if err := ValidateSNMPCommunityName(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}
