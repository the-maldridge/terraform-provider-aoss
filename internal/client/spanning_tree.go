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
