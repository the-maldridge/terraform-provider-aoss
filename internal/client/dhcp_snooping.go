package client

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var interfaceAnyBlockRe = regexp.MustCompile(`^interface (\S+)$`)

// ParseRunningConfigInterfaceBlocks returns the body lines (trimmed,
// without "exit") of every root-level `interface <port|Trk<N>>` block,
// keyed by canonical member reference ("24", "Trk1"). Blocks whose name
// is not a port or trunk are skipped.
func ParseRunningConfigInterfaceBlocks(output string) map[string][]string {
	blocks := make(map[string][]string)
	cur := ""
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			cur = ""
			if m := interfaceAnyBlockRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
				if ref, err := ParseMember(m[1]); err == nil {
					cur = ref
					if _, ok := blocks[ref]; !ok {
						blocks[ref] = []string{}
					}
				}
			}
			continue
		}
		if cur == "" {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "exit" {
			cur = ""
			continue
		}
		blocks[cur] = append(blocks[cur], trimmed)
	}
	return blocks
}

// DHCPSnooping is the switch's DHCP snooping configuration: whether it
// is enabled globally, the VLANs it inspects, and the ports and trunks
// trusted to carry DHCP server replies.
type DHCPSnooping struct {
	Enabled bool
	VLANs   []int
	Trusted []string
}

var dhcpSnoopingVLANRe = regexp.MustCompile(`^dhcp-snooping vlan (.+)$`)

// ParseRunningConfigDHCPSnooping reads the DHCP snooping configuration
// from a "show running-config" output. Global enablement is the bare
// `dhcp-snooping` line; inspected VLANs come from `dhcp-snooping vlan
// <ids>` lines (ids and ranges, space-separated); trust comes from
// `dhcp-snooping trust` inside interface blocks.
func ParseRunningConfigDHCPSnooping(output string) (DHCPSnooping, error) {
	var s DHCPSnooping
	vlans := map[int]bool{}
	for _, line := range rootLines(output) {
		if line == "dhcp-snooping" {
			s.Enabled = true
			continue
		}
		m := dhcpSnoopingVLANRe.FindStringSubmatch(line)
		if m == nil {
			if line == "dhcp-snooping vlan" {
				return DHCPSnooping{}, halfRead(line)
			}
			continue
		}
		ids, err := parseVLANList(m[1])
		if err != nil {
			return DHCPSnooping{}, fmt.Errorf("aoss: %q: %w", line, err)
		}
		for _, id := range ids {
			vlans[id] = true
		}
	}
	s.VLANs = sortedInts(vlans)
	s.Trusted = []string{}
	for ref, body := range ParseRunningConfigInterfaceBlocks(output) {
		for _, l := range body {
			if l == "dhcp-snooping trust" {
				s.Trusted = append(s.Trusted, ref)
			}
		}
	}
	sortMembers(s.Trusted)
	return s, nil
}

// parseVLANList parses space- or comma-separated VLAN ids and ranges
// ("10 15 20-22").
func parseVLANList(s string) ([]int, error) {
	var out []int
	for _, tok := range strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' }) {
		lo, hi, isRange := strings.Cut(tok, "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			return nil, fmt.Errorf("invalid vlan %q", tok)
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a {
				return nil, fmt.Errorf("invalid vlan range %q", tok)
			}
		}
		if a < 1 || b > 4094 {
			return nil, fmt.Errorf("vlan %q out of range 1-4094", tok)
		}
		for id := a; id <= b; id++ {
			out = append(out, id)
		}
	}
	return out, nil
}

func sortedInts(set map[int]bool) []int {
	out := make([]int, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Ints(out)
	return out
}

func joinInts(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.Itoa(id)
	}
	return strings.Join(parts, " ")
}

// intDiff returns the ids in desired but not current, and in current but
// not desired, both sorted.
func intDiff(current, desired []int) (add, remove []int) {
	cur := map[int]bool{}
	for _, v := range current {
		cur[v] = true
	}
	des := map[int]bool{}
	for _, v := range desired {
		des[v] = true
		if !cur[v] {
			add = append(add, v)
		}
	}
	for _, v := range current {
		if !des[v] {
			remove = append(remove, v)
		}
	}
	sort.Ints(add)
	sort.Ints(remove)
	return add, remove
}

// BuildDHCPSnoopingConfig returns the configuration that moves current to
// desired, or "" when nothing changes. Lines use the forms the running
// config prints. Trust and VLANs are put in place before snooping is
// enabled, and snooping is disabled before they are removed, so the
// switch never enforces snooping without the trusted ports in place.
func BuildDHCPSnoopingConfig(current, desired DHCPSnooping) string {
	vlanAdd, vlanRemove := intDiff(current.VLANs, desired.VLANs)
	trustAdd, trustRemove := MemberDiff(current.Trusted, desired.Trusted)

	var lines []string
	if current.Enabled && !desired.Enabled {
		lines = append(lines, "no dhcp-snooping")
	}
	for _, ref := range trustAdd {
		lines = append(lines, "interface "+ref, "dhcp-snooping trust", "exit")
	}
	if len(vlanAdd) > 0 {
		lines = append(lines, "dhcp-snooping vlan "+joinInts(vlanAdd))
	}
	if len(vlanRemove) > 0 {
		lines = append(lines, "no dhcp-snooping vlan "+joinInts(vlanRemove))
	}
	for _, ref := range trustRemove {
		lines = append(lines, "interface "+ref, "no dhcp-snooping trust", "exit")
	}
	if !current.Enabled && desired.Enabled {
		lines = append(lines, "dhcp-snooping")
	}
	return strings.Join(lines, "\n")
}
