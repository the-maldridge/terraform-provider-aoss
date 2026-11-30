package provider

import (
	"regexp"
	"strings"
)

// emulate makes f apply the configuration lines it receives to its
// "show running-config" output, for the commands modelled here, the way
// the switch would record them. Lines it does not recognize are ignored.
// ignore lists lines the emulated switch accepts but does not act on,
// to test the provider's read-back checks.
func emulate(f *fakeSwitch, ignore ...string) {
	f.onConfig = func(input string) {
		rc := f.shows["show running-config"]
		for _, line := range strings.Split(input, "\n") {
			skip := false
			for _, ig := range ignore {
				if line == ig {
					skip = true
				}
			}
			if !skip {
				rc = emulateLine(rc, line)
			}
		}
		f.shows["show running-config"] = rc
	}
}

var emuCommunityRe = regexp.MustCompile(`^(no )?snmp-server community "([^"]*)"(.*)$`)

func emulateLine(rc, line string) string {
	switch line {
	case "telnet-server":
		return removeRootLine(rc, "no telnet-server")
	case "no telnet-server":
		return addRootLine(rc, line)
	case "web-management plaintext":
		return removeRootLine(rc, "no web-management")
	case "no web-management":
		return addRootLine(rc, line)
	case "web-management ssl":
		return addRootLine(rc, line)
	case "no web-management ssl":
		return removeRootLine(rc, "web-management ssl")
	case "tftp server":
		return removeRootLine(rc, "no tftp server")
	case "no tftp server":
		return addRootLine(rc, line)
	}
	if m := emuCommunityRe.FindStringSubmatch(line); m != nil {
		rc = removeRootLinePrefix(rc, `snmp-server community "`+m[2]+`"`)
		if m[1] == "" {
			// The switch omits its defaults (operator, restricted).
			out := `snmp-server community "` + m[2] + `"`
			if strings.Contains(m[3], "manager") {
				out += " manager"
			}
			if strings.Contains(m[3], "unrestricted") {
				out += " unrestricted"
			}
			rc = addRootLine(rc, out)
		}
		return rc
	}
	return rc
}

func rootLinesOf(rc string) []string {
	return strings.Split(strings.TrimRight(rc, "\n"), "\n")
}

func addRootLine(rc, line string) string {
	for _, l := range rootLinesOf(rc) {
		if l == line {
			return rc
		}
	}
	return strings.TrimRight(rc, "\n") + "\n" + line + "\n"
}

func removeRootLine(rc, line string) string {
	var out []string
	for _, l := range rootLinesOf(rc) {
		if l != line {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n") + "\n"
}

func removeRootLinePrefix(rc, prefix string) string {
	var out []string
	for _, l := range rootLinesOf(rc) {
		if !strings.HasPrefix(l, prefix) {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n") + "\n"
}
