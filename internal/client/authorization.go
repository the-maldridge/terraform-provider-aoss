package client

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// DefaultSecurityGroup is the switch's built-in authorization group. It
// is not managed by the provider.
const DefaultSecurityGroup = "default-security-group"

// AuthRule is one rule of a command-authorization group: a regular
// expression matched against the command line, and whether a match is
// permitted or denied, and logged.
type AuthRule struct {
	Command string
	Permit  bool
	Log     bool
}

// AuthGroup is a local command-authorization group: its rules keyed by
// sequence number, and the local users assigned to it.
type AuthGroup struct {
	Name  string
	Rules map[int]AuthRule
	Users []string
}

var (
	authRulePrefixRe = regexp.MustCompile(`^aaa authorization group "[^"]*" \d+ match-command `)
	authRuleRe       = regexp.MustCompile(`^aaa authorization group "([^"]*)" (\d+) match-command "(.*)" (permit|deny)( log)?$`)
	authUserRe       = regexp.MustCompile(`^aaa authentication local-user "([^"]*)" group "([^"]*)"`)
	// authUserPartRe matches a local-user line cut short before its
	// group name is complete.
	authUserPartRe  = regexp.MustCompile(`^aaa authentication local-user "[^"]*(?:"(?: group(?: "[^"]*)?)?)?$`)
	authGroupNameRe = regexp.MustCompile(`^[!#-\[\]-~][ !#-\[\]-~]{0,63}$`)
	matchCommandRe  = regexp.MustCompile(`^[ !#-~]+$`)
)

// ValidateAuthGroupName checks a group name: 1-64 printable characters
// without double quotes or backslashes, not starting with a space, and
// not the built-in group.
func ValidateAuthGroupName(name string) error {
	if !authGroupNameRe.MatchString(name) || strings.TrimSpace(name) != name {
		return errors.New("must be 1-64 printable characters without double quotes, backslashes or leading/trailing spaces")
	}
	if name == DefaultSecurityGroup {
		return fmt.Errorf("%q is the switch's built-in group and cannot be managed", DefaultSecurityGroup)
	}
	return nil
}

// ValidateMatchCommand checks a rule's command expression: printable
// characters without double quotes. Backslashes are allowed, since the
// expression is a regular expression.
func ValidateMatchCommand(cmd string) error {
	if !matchCommandRe.MatchString(cmd) || strings.TrimSpace(cmd) != cmd {
		return errors.New("must be printable characters without double quotes or leading/trailing spaces")
	}
	return nil
}

func authGroup(groups map[string]*AuthGroup, name string) *AuthGroup {
	g, ok := groups[name]
	if !ok {
		g = &AuthGroup{Name: name, Rules: map[int]AuthRule{}, Users: []string{}}
		groups[name] = g
	}
	return g
}

// ParseRunningConfigAuthGroups parses the command-authorization groups
// and their local users from a "show running-config" output, keyed by
// group name. A group that only has users assigned still appears, with
// no rules.
func ParseRunningConfigAuthGroups(output string) (map[string]*AuthGroup, error) {
	groups := make(map[string]*AuthGroup)
	for _, line := range rootLines(output) {
		if m := authRuleRe.FindStringSubmatch(line); m != nil {
			seq, err := strconv.Atoi(m[2])
			if err != nil || seq < 1 {
				return nil, fmt.Errorf("aoss: %q: invalid sequence number", line)
			}
			authGroup(groups, m[1]).Rules[seq] = AuthRule{Command: m[3], Permit: m[4] == "permit", Log: m[5] != ""}
			continue
		}
		if authRulePrefixRe.MatchString(line) {
			// A rule line in an unexpected form. Skipping it would make
			// the rule look absent and the provider re-send it.
			return nil, halfRead(line)
		}
		if m := authUserRe.FindStringSubmatch(line); m != nil {
			g := authGroup(groups, m[2])
			g.Users = append(g.Users, m[1])
			continue
		}
		if authUserPartRe.MatchString(line) {
			// Missing a user would let a group it is in be destroyed.
			return nil, halfRead(line)
		}
	}
	for _, g := range groups {
		sort.Strings(g.Users)
	}
	return groups, nil
}

// AuthRuleCommand returns the line that adds rule seq to group, in the
// form the running config prints it. Values are quoted without
// escaping: the validators exclude double quotes, and backslashes in a
// regular expression must reach the switch as written.
func AuthRuleCommand(group string, seq int, r AuthRule) string {
	action := "deny"
	if r.Permit {
		action = "permit"
	}
	line := fmt.Sprintf(`aaa authorization group "%s" %d match-command "%s" %s`, group, seq, r.Command, action)
	if r.Log {
		line += " log"
	}
	return line
}

// AuthRuleRemoveCommand returns the line that removes rule seq from
// group. The switch silently ignores `no aaa authorization group "<g>"`
// without a sequence number, so rules are always removed one by one.
func AuthRuleRemoveCommand(group string, seq int) string {
	return fmt.Sprintf(`no aaa authorization group "%s" %d`, group, seq)
}

// BuildAuthGroupConfig returns the lines that move the group's rules
// from current to desired, where desired[i] has sequence number i+1, or
// "" when nothing changes. The switch refuses to overwrite an existing
// sequence number, so every changed or surplus rule is removed before
// any rule is added. Unchanged rules are not re-sent.
func BuildAuthGroupConfig(group string, current map[int]AuthRule, desired []AuthRule) string {
	var removes, adds []string
	seqs := make([]int, 0, len(current))
	for seq := range current {
		seqs = append(seqs, seq)
	}
	sort.Ints(seqs)
	for _, seq := range seqs {
		if seq > len(desired) || desired[seq-1] != current[seq] {
			removes = append(removes, AuthRuleRemoveCommand(group, seq))
		}
	}
	for i, r := range desired {
		if cur, ok := current[i+1]; !ok || cur != r {
			adds = append(adds, AuthRuleCommand(group, i+1, r))
		}
	}
	return strings.Join(append(removes, adds...), "\n")
}

// AuthRulesEqual reports whether the switch's rules are exactly desired,
// numbered from 1.
func AuthRulesEqual(current map[int]AuthRule, desired []AuthRule) bool {
	if len(current) != len(desired) {
		return false
	}
	for i, r := range desired {
		if cur, ok := current[i+1]; !ok || cur != r {
			return false
		}
	}
	return true
}

// Command-authorization methods the provider manages. The switch also
// offers radius, tacacs and auto, which depend on servers the provider
// does not configure.
const (
	CommandAuthLocal = "local"
	CommandAuthNone  = "none"
)

var commandAuthRe = regexp.MustCompile(`^aaa authorization commands (\S+)$`)

// ParseRunningConfigCommandAuthorization returns the command-authorization
// method from a "show running-config" output: the method word of the
// root `aaa authorization commands <method>` line, or "none" when there is
// none (the switch does not print the default). `access-level` lines are
// a separate setting and ignored.
func ParseRunningConfigCommandAuthorization(output string) (string, error) {
	method := CommandAuthNone
	for _, line := range rootLines(output) {
		if line == "aaa authorization commands" || line == "aaa authorization commands access-level" {
			return "", halfRead(line)
		}
		if m := commandAuthRe.FindStringSubmatch(line); m != nil && m[1] != "access-level" {
			method = m[1]
		}
	}
	return method, nil
}

// CommandAuthorizationCommand returns the line that sets method. "none"
// is sent as `no aaa authorization commands`, which the switch accepts
// and which leaves the line out of the running config.
func CommandAuthorizationCommand(method string) string {
	if method == CommandAuthNone {
		return "no aaa authorization commands"
	}
	return "aaa authorization commands " + method
}

// LocalUserGroup returns the group a local user is assigned to, matching
// the name case-insensitively, or false if no such local user exists.
func LocalUserGroup(groups map[string]*AuthGroup, user string) (string, bool) {
	for name, g := range groups {
		for _, u := range g.Users {
			if strings.EqualFold(u, user) {
				return name, true
			}
		}
	}
	return "", false
}

// AuthRulesDiff describes how the switch's rules differ from desired,
// one entry per differing sequence number, or nil when they match.
func AuthRulesDiff(group string, current map[int]AuthRule, desired []AuthRule) []string {
	var out []string
	seqs := map[int]bool{}
	for seq := range current {
		seqs[seq] = true
	}
	for i := range desired {
		seqs[i+1] = true
	}
	ordered := make([]int, 0, len(seqs))
	for seq := range seqs {
		ordered = append(ordered, seq)
	}
	sort.Ints(ordered)
	for _, seq := range ordered {
		cur, have := current[seq]
		var want AuthRule
		wanted := seq <= len(desired)
		if wanted {
			want = desired[seq-1]
		}
		switch {
		case have && wanted && cur == want:
		case have && wanted:
			out = append(out, fmt.Sprintf("rule %d: switch has [%s], want [%s]", seq, AuthRuleCommand(group, seq, cur), AuthRuleCommand(group, seq, want)))
		case have:
			out = append(out, fmt.Sprintf("rule %d: switch has extra [%s]", seq, AuthRuleCommand(group, seq, cur)))
		default:
			out = append(out, fmt.Sprintf("rule %d: missing on switch, want [%s]", seq, AuthRuleCommand(group, seq, want)))
		}
	}
	return out
}
