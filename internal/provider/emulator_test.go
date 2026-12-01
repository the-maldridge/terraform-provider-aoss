package provider

import (
	"regexp"
	"sort"
	"strconv"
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
		block := "" // the interface or vlan block being configured, if any
		for _, line := range strings.Split(input, "\n") {
			if strings.HasPrefix(line, "interface ") || emuVLANHeaderRe.MatchString(line) {
				block = line
				continue
			}
			if line == "exit" {
				block = ""
				continue
			}
			if block != "" {
				skip := false
				for _, ig := range ignore {
					skip = skip || line == ig
				}
				if !skip {
					rc = emulateBlockLine(rc, block, line)
				}
				continue
			}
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

var (
	emuVLANHeaderRe  = regexp.MustCompile(`^vlan \d+$`)
	emuSTPBridgeRe   = regexp.MustCompile(`^spanning-tree priority (\d+)$`)
	emuSTPPriorityRe = regexp.MustCompile(`^spanning-tree (\S+) priority (\d+)$`)
	emuCommunityRe   = regexp.MustCompile(`^(no )?snmp-server community "([^"]*)"(.*)$`)
	emuSnoopVLANRe   = regexp.MustCompile(`^(no )?dhcp-snooping vlan (.+)$`)
)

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
	switch line {
	case "allow-unsupported-transceiver confirm":
		return addRootLine(rc, "allow-unsupported-transceiver")
	case "no dhcp config-file-update", "no dhcp image-file-update",
		"activate software-update disable", "activate provision disable":
		return addRootLine(rc, line)
	case "dhcp config-file-update", "dhcp image-file-update":
		return removeRootLine(rc, "no "+line)
	case "activate software-update enable", "activate provision enable":
		return removeRootLine(rc, strings.TrimSuffix(line, "enable")+"disable")
	case "spanning-tree":
		return addRootLine(rc, line)
	case "no spanning-tree":
		return removeRootLine(rc, "spanning-tree")
	case "igmp filter-unknown-mcast":
		return addRootLine(rc, line)
	case "no igmp filter-unknown-mcast":
		return removeRootLine(rc, "igmp filter-unknown-mcast")
	case "aaa authorization commands local":
		return addRootLine(removeRootLinePrefix(rc, "aaa authorization commands "), line)
	case "no aaa authorization commands":
		return removeRootLinePrefix(rc, "aaa authorization commands ")
	case "dhcp-snooping":
		return addRootLine(rc, line)
	case "no dhcp-snooping":
		return removeRootLine(rc, "dhcp-snooping")
	}
	if m := emuSTPBridgeRe.FindStringSubmatch(line); m != nil {
		// The default bridge priority (8) is not printed.
		rc = removeRootLinePrefix(rc, "spanning-tree priority ")
		if m[1] != "8" {
			rc = addRootLine(rc, line)
		}
		return rc
	}
	if m := emuSTPPriorityRe.FindStringSubmatch(line); m != nil {
		// The switch prints only non-default priorities.
		rc = removeRootLine(rc, line)
		rc = removeRootLinePrefix(rc, "spanning-tree "+m[1]+" priority ")
		if m[2] != "8" {
			rc = addRootLine(rc, line)
		}
		return rc
	}
	if m := emuSnoopVLANRe.FindStringSubmatch(line); m != nil {
		// Keep one line listing the inspected VLANs, as the switch does.
		have := map[string]bool{}
		for _, l := range rootLinesOf(rc) {
			if v, ok := strings.CutPrefix(l, "dhcp-snooping vlan "); ok {
				for _, id := range strings.Fields(v) {
					have[id] = true
				}
			}
		}
		for _, id := range strings.Fields(m[2]) {
			have[id] = m[1] == ""
		}
		rc = removeRootLinePrefix(rc, "dhcp-snooping vlan ")
		var ids []int
		for id, on := range have {
			if on {
				n, _ := strconv.Atoi(id)
				ids = append(ids, n)
			}
		}
		if len(ids) > 0 {
			sort.Ints(ids)
			parts := make([]string, len(ids))
			for i, n := range ids {
				parts[i] = strconv.Itoa(n)
			}
			rc = addRootLine(rc, "dhcp-snooping vlan "+strings.Join(parts, " "))
		}
		return rc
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

// emulateBlockLine applies line inside the block opened by header
// ("interface Trk1", "vlan 25"): the block is created if needed and
// dropped when it becomes empty.
func emulateBlockLine(rc, header, line string) string {
	lines := rootLinesOf(rc)
	start := -1
	for i, l := range lines {
		if l == header {
			start = i
		}
	}
	var body []string
	if start >= 0 {
		end := start + 1
		for end < len(lines) && strings.HasPrefix(lines[end], " ") {
			if strings.TrimSpace(lines[end]) != "exit" {
				body = append(body, strings.TrimSpace(lines[end]))
			}
			end++
		}
		lines = append(lines[:start], lines[end:]...)
	}
	if neg, ok := strings.CutPrefix(line, "no "); ok {
		var kept []string
		for _, b := range body {
			if b != neg {
				kept = append(kept, b)
			}
		}
		body = kept
	} else {
		present := false
		for _, b := range body {
			present = present || b == line
		}
		if !present {
			body = append(body, line)
		}
	}
	if len(body) > 0 {
		block := []string{header}
		for _, b := range body {
			block = append(block, "   "+b)
		}
		block = append(block, "   exit")
		lines = append(lines, block...)
	}
	return strings.Join(lines, "\n") + "\n"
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
