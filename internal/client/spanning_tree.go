package client

import (
	"fmt"
	"strconv"
	"strings"
)

// DefaultSTPPortPriority is the switch's default spanning-tree port
// priority. The running config omits ports at the default.
const DefaultSTPPortPriority = 8

// MaxSTPPortPriority is the highest port priority value; the switch
// multiplies it by 16 to get the priority on the wire.
const MaxSTPPortPriority = 15

// ParseRunningConfigSTPPortPriorities returns the spanning-tree port
// priority of every port or trunk with a non-default priority, keyed by
// canonical member reference, from root-level `spanning-tree <ports>
// ... priority <n>` lines. Other spanning-tree lines (the bare
// `spanning-tree`, the bridge `spanning-tree priority <n>`, per-port
// options without a priority) are ignored.
func ParseRunningConfigSTPPortPriorities(output string) (map[string]int, error) {
	out := make(map[string]int)
	for _, line := range rootLines(output) {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "spanning-tree" {
			continue
		}
		if fields[len(fields)-1] == "priority" {
			return nil, halfRead(line)
		}
		if len(fields) < 4 {
			continue
		}
		refs, err := ParseMemberRange(fields[1])
		if err != nil {
			// Not a port list: a global spanning-tree setting.
			continue
		}
		for i := 2; i+1 < len(fields); i++ {
			if fields[i] != "priority" {
				continue
			}
			n, err := strconv.Atoi(fields[i+1])
			if err != nil || n < 0 || n > MaxSTPPortPriority {
				return nil, fmt.Errorf("aoss: %q: invalid port priority %q", line, fields[i+1])
			}
			for _, ref := range refs {
				out[ref] = n
			}
		}
	}
	return out, nil
}

// STPPortPriority returns the priority of ref, which is the default when
// the running config does not list it.
func STPPortPriority(priorities map[string]int, ref string) int {
	if p, ok := priorities[ref]; ok {
		return p
	}
	return DefaultSTPPortPriority
}

// STPPortPriorityCommand returns the line that sets ref's port priority,
// in the form the running config prints it.
func STPPortPriorityCommand(ref string, priority int) string {
	return fmt.Sprintf("spanning-tree %s priority %d", ref, priority)
}

// STPModeMSTP is the switch's default spanning-tree mode, which the
// running config does not print.
const STPModeMSTP = "mstp"

// STPGlobal is the switch-wide spanning-tree configuration.
type STPGlobal struct {
	// Enabled is the bare `spanning-tree` line.
	Enabled bool
	// Priority is the bridge priority step, 0-15 (x4096). The running
	// config prints `spanning-tree priority N` only when it is not the
	// default 8, and it persists while spanning tree is off.
	Priority int
	// Mode is "mstp" unless a `spanning-tree mode <mode>` line says
	// otherwise.
	Mode string
}

// ParseRunningConfigSTPGlobal reads the switch-wide spanning-tree
// configuration from a "show running-config" output.
func ParseRunningConfigSTPGlobal(output string) (STPGlobal, error) {
	s := STPGlobal{Priority: DefaultSTPPortPriority, Mode: STPModeMSTP}
	for _, line := range rootLines(output) {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "spanning-tree" {
			continue
		}
		switch {
		case len(fields) == 1:
			s.Enabled = true
		case fields[1] == "priority":
			if len(fields) != 3 {
				return STPGlobal{}, halfRead(line)
			}
			n, err := strconv.Atoi(fields[2])
			if err != nil || n < 0 || n > MaxSTPPortPriority {
				return STPGlobal{}, fmt.Errorf("aoss: %q: invalid bridge priority", line)
			}
			s.Priority = n
		case fields[1] == "mode":
			if len(fields) != 3 {
				return STPGlobal{}, halfRead(line)
			}
			s.Mode = fields[2]
		}
	}
	return s, nil
}

// BuildSTPGlobalConfig returns the lines that move current to desired,
// or "" when nothing changes. The priority is set before spanning tree
// is enabled, so the switch joins the topology with it, and reset after
// spanning tree is disabled. The switch has no `no` form for the
// priority; setting 8 restores the default.
func BuildSTPGlobalConfig(current, desired STPGlobal) string {
	var lines []string
	priority := func() {
		if current.Priority != desired.Priority {
			lines = append(lines, fmt.Sprintf("spanning-tree priority %d", desired.Priority))
		}
	}
	switch {
	case !current.Enabled && desired.Enabled:
		priority()
		lines = append(lines, "spanning-tree")
	case current.Enabled && !desired.Enabled:
		lines = append(lines, "no spanning-tree")
		priority()
	default:
		priority()
	}
	return strings.Join(lines, "\n")
}
