package provider

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	emuAuthAddRe    = regexp.MustCompile(`^aaa authorization group "([^"]*)" (\d+) match-command `)
	emuAuthRemoveRe = regexp.MustCompile(`^no aaa authorization group "([^"]*)"(?: (\d+))?$`)
)

// emulateAAA makes f apply authorization-group lines the way the switch
// was observed to (config_results.txt): adding a sequence number that
// already exists is rejected, `no ... <seq>` removes one rule, and `no`
// without a sequence number is accepted but does nothing. Lines are
// applied in order, so lines before a rejected one stay applied. Lines
// in ignore are accepted and do nothing.
func emulateAAA(f *fakeSwitch, ignore ...string) {
	f.onConfigErr = func(input string) error {
		rc := f.shows["show running-config"]
		defer func() { f.shows["show running-config"] = rc }()
		for _, line := range strings.Split(input, "\n") {
			skip := false
			for _, ig := range ignore {
				skip = skip || line == ig
			}
			if skip {
				continue
			}
			if m := emuAuthAddRe.FindStringSubmatch(line); m != nil {
				prefix := fmt.Sprintf(`aaa authorization group "%s" %s `, m[1], m[2])
				for _, l := range rootLinesOf(rc) {
					if strings.HasPrefix(l, prefix) {
						return fmt.Errorf("aoss: device rejected %q: The sequence number %s already exists.", line, m[2])
					}
				}
				rc = addRootLine(rc, line)
				continue
			}
			if m := emuAuthRemoveRe.FindStringSubmatch(line); m != nil && m[2] != "" {
				rc = removeRootLinePrefix(rc, fmt.Sprintf(`aaa authorization group "%s" %s `, m[1], m[2]))
			}
		}
		return nil
	}
}
