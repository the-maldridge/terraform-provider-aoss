package client

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// IGMP is the switch's IGMP configuration: whether unknown multicast is
// filtered (`igmp filter-unknown-mcast`) and the VLANs with IGMP enabled
// (`ip igmp` in their vlan block). Per-VLAN sub-settings (querier,
// static groups, per-port forward/blocked/fastleave) are not modelled.
type IGMP struct {
	FilterUnknown bool
	VLANs         []int
}

var vlanHeaderRe = regexp.MustCompile(`^vlan (\d+)$`)

// ParseRunningConfigIGMP reads the IGMP configuration from a
// "show running-config" output.
func ParseRunningConfigIGMP(output string) (IGMP, error) {
	s := IGMP{VLANs: []int{}}
	vlan := 0 // the vlan block being read, if any
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			vlan = 0
			trimmed := strings.TrimSpace(line)
			switch {
			case trimmed == "igmp filter-unknown-mcast":
				s.FilterUnknown = true
			case trimmed == "igmp":
				return IGMP{}, halfRead(line)
			default:
				if m := vlanHeaderRe.FindStringSubmatch(trimmed); m != nil {
					vlan, _ = strconv.Atoi(m[1])
				}
			}
			continue
		}
		// `ip igmp <option>` lines are per-VLAN sub-settings, which are
		// not modelled; only the bare line enables IGMP.
		if vlan != 0 && strings.TrimSpace(line) == "ip igmp" {
			s.VLANs = append(s.VLANs, vlan)
		}
	}
	sort.Ints(s.VLANs)
	return s, nil
}

// BuildIGMPConfig returns the configuration that moves current to
// desired, or "" when nothing changes. Lines use the forms the running
// config prints. The filter is turned off before IGMP is removed from
// VLANs and turned on after it is added, so unknown multicast is never
// filtered on a VLAN that is mid-change.
//
// Entering `vlan <id>` creates the VLAN if it does not exist, so callers
// must check that every desired VLAN exists first.
func BuildIGMPConfig(current, desired IGMP) string {
	add, remove := IntDiff(current.VLANs, desired.VLANs)
	var lines []string
	if current.FilterUnknown && !desired.FilterUnknown {
		lines = append(lines, "no igmp filter-unknown-mcast")
	}
	for _, id := range remove {
		lines = append(lines, fmt.Sprintf("vlan %d", id), "no ip igmp", "exit")
	}
	for _, id := range add {
		lines = append(lines, fmt.Sprintf("vlan %d", id), "ip igmp", "exit")
	}
	if !current.FilterUnknown && desired.FilterUnknown {
		lines = append(lines, "igmp filter-unknown-mcast")
	}
	return strings.Join(lines, "\n")
}
