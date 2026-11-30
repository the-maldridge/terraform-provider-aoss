package client

import (
	"fmt"
	"regexp"
	"strings"
)

// ManagementServices is the state of the switch's management-plane
// services. The running configuration records only the non-default
// state of each: telnet, plaintext web and TFTP server are on by default
// and appear as "no ..." lines when off; SSL web management is off by
// default and appears as "web-management ssl" when on.
type ManagementServices struct {
	Telnet       bool
	WebPlaintext bool
	WebSSL       bool
	TFTPServer   bool
}

// DesiredManagementServices is a partial ManagementServices: a nil field
// is not managed and left as it is.
type DesiredManagementServices struct {
	Telnet       *bool
	WebPlaintext *bool
	WebSSL       *bool
	TFTPServer   *bool
}

// ParseRunningConfigManagementServices reads the management-plane
// service state from a "show running-config" output.
func ParseRunningConfigManagementServices(output string) ManagementServices {
	s := ManagementServices{Telnet: true, WebPlaintext: true, TFTPServer: true}
	for _, line := range rootLines(output) {
		switch line {
		case "no telnet-server":
			s.Telnet = false
		case "no web-management", "no web-management plaintext":
			s.WebPlaintext = false
		case "web-management ssl":
			s.WebSSL = true
		case "no tftp server":
			s.TFTPServer = false
		}
	}
	return s
}

// BuildManagementServicesConfig returns the configuration lines that move
// current to desired, or "" when nothing changes. Disables use the exact
// lines the running configuration prints. The plaintext web change is
// sent before the SSL one, matching the order the switch prints them, so
// disabling plaintext can never undo enabling SSL.
func BuildManagementServicesConfig(current ManagementServices, desired DesiredManagementServices) string {
	var lines []string
	set := func(want *bool, have bool, on, off string) {
		if want == nil || *want == have {
			return
		}
		if *want {
			lines = append(lines, on)
		} else {
			lines = append(lines, off)
		}
	}
	set(desired.Telnet, current.Telnet, "telnet-server", "no telnet-server")
	set(desired.WebPlaintext, current.WebPlaintext, "web-management plaintext", "no web-management")
	set(desired.WebSSL, current.WebSSL, "web-management ssl", "no web-management ssl")
	set(desired.TFTPServer, current.TFTPServer, "tftp server", "no tftp server")
	return strings.Join(lines, "\n")
}

// SNMP community access levels and views.
const (
	SNMPAccessOperator = "operator"
	SNMPAccessManager  = "manager"
)

// SNMPCommunity is one `snmp-server community "<name>" ...` line. The
// switch's defaults (operator access, restricted view) are not printed,
// so `snmp-server community "public"` is an operator, restricted
// community.
type SNMPCommunity struct {
	Name       string
	Access     string
	Restricted bool
}

var (
	snmpCommunityRe     = regexp.MustCompile(`^snmp-server community "([^"]*)"(.*)$`)
	snmpCommunityNameRe = regexp.MustCompile(`^[!#-\[\]-~]{1,32}$`)
)

// ValidateSNMPCommunityName checks a community name: 1-32 printable
// characters without spaces, double quotes or backslashes, so it can be
// sent quoted without escaping.
func ValidateSNMPCommunityName(name string) error {
	if !snmpCommunityNameRe.MatchString(name) {
		return fmt.Errorf("must be 1-32 printable characters without spaces, double quotes or backslashes")
	}
	return nil
}

// ParseRunningConfigSNMPCommunities parses every root-level SNMP
// community line, keyed by community name.
func ParseRunningConfigSNMPCommunities(output string) (map[string]SNMPCommunity, error) {
	out := make(map[string]SNMPCommunity)
	for _, line := range rootLines(output) {
		m := snmpCommunityRe.FindStringSubmatch(line)
		if m == nil {
			if strings.HasPrefix(line, "snmp-server community ") {
				return nil, halfRead(line)
			}
			continue
		}
		c := SNMPCommunity{Name: m[1], Access: SNMPAccessOperator, Restricted: true}
		for _, tok := range strings.Fields(strings.ToLower(m[2])) {
			switch tok {
			case SNMPAccessManager, SNMPAccessOperator:
				c.Access = tok
			case "unrestricted":
				c.Restricted = false
			case "restricted":
				c.Restricted = true
			}
		}
		out[c.Name] = c
	}
	return out, nil
}

// SNMPCommunityCommand returns the line that creates or updates the
// community with every setting stated explicitly.
func SNMPCommunityCommand(c SNMPCommunity) string {
	view := "restricted"
	if !c.Restricted {
		view = "unrestricted"
	}
	return fmt.Sprintf("snmp-server community %q %s %s", c.Name, c.Access, view)
}

// halfRead reports a running-config line that starts like one the
// parser handles but does not complete. Skipping such a line would read
// the setting as absent: for example a line cut in two by output
// wrapping, which made a configured authorization rule look missing.
func halfRead(line string) error {
	return fmt.Errorf("aoss: cannot parse running-config line %q", line)
}

// rootLines returns the trimmed root-level (unindented, non-empty) lines
// of a running-config output.
func rootLines(output string) []string {
	var out []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, " ") {
			continue
		}
		out = append(out, strings.TrimSpace(line))
	}
	return out
}
