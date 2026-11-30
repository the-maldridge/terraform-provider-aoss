package client

import (
	"reflect"
	"strings"
	"testing"
)

// core0AAA is core0's authorization configuration, as its running config
// prints it.
const core0AAA = `snmp-server community "public"
aaa authorization group "readonly" 1 match-command "display memory" permit
aaa authorization group "readonly" 2 match-command "no page" permit
aaa authorization group "readonly" 3 match-command "no paging" permit
aaa authorization group "readonly" 4 match-command "show cpuload per-cpu" permit
aaa authorization group "readonly" 5 match-command "show interface" permit
aaa authorization group "readonly" 6 match-command "show interface counters" permit
aaa authorization group "readonly" 7 match-command "show memory" permit
aaa authorization group "readonly" 8 match-command "show summary" permit
aaa authorization group "readonly" 9 match-command "show update" permit
aaa authorization group "readonly" 10 match-command "show version" permit
aaa authorization group "readonly" 11 match-command "top memory" permit
aaa authentication local-user "monitor" group "readonly"
vlan 1
   name "DEFAULT_VLAN"
   exit
`

var core0Commands = []string{
	"display memory", "no page", "no paging", "show cpuload per-cpu", "show interface",
	"show interface counters", "show memory", "show summary", "show update", "show version", "top memory",
}

func permits(cmds ...string) []AuthRule {
	out := make([]AuthRule, len(cmds))
	for i, c := range cmds {
		out[i] = AuthRule{Command: c, Permit: true}
	}
	return out
}

func rulesMap(rules []AuthRule) map[int]AuthRule {
	m := map[int]AuthRule{}
	for i, r := range rules {
		m[i+1] = r
	}
	return m
}

func TestParseRunningConfigAuthGroupsCore0(t *testing.T) {
	groups, err := ParseRunningConfigAuthGroups(core0AAA)
	if err != nil {
		t.Fatal(err)
	}
	g := groups["readonly"]
	if g == nil || len(groups) != 1 {
		t.Fatalf("groups = %v", groups)
	}
	if !AuthRulesEqual(g.Rules, permits(core0Commands...)) {
		t.Fatalf("rules = %v", g.Rules)
	}
	if !reflect.DeepEqual(g.Users, []string{"monitor"}) {
		t.Fatalf("users = %v", g.Users)
	}
}

func TestParseRunningConfigAuthGroupsVariants(t *testing.T) {
	cfg := `aaa authorization group "ops" 2 match-command "^config.*" deny log
aaa authorization group "ops" 1 match-command "show \S+" permit
aaa authentication local-user "zed" group "ops"
aaa authentication local-user "amy" group "ops"
aaa authentication local-user "lonely" group "empty"
`
	groups, err := ParseRunningConfigAuthGroups(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]AuthRule{
		1: {Command: `show \S+`, Permit: true},
		2: {Command: "^config.*", Log: true},
	}
	if !reflect.DeepEqual(groups["ops"].Rules, want) {
		t.Fatalf("ops rules = %v", groups["ops"].Rules)
	}
	if !reflect.DeepEqual(groups["ops"].Users, []string{"amy", "zed"}) {
		t.Fatalf("ops users = %v", groups["ops"].Users)
	}
	if e := groups["empty"]; e == nil || len(e.Rules) != 0 || !reflect.DeepEqual(e.Users, []string{"lonely"}) {
		t.Fatalf("empty group = %+v", e)
	}
}

func TestBuildAuthGroupConfig(t *testing.T) {
	abc := permits("a", "b", "c")
	tests := map[string]struct {
		current map[int]AuthRule
		desired []AuthRule
		want    []string
	}{
		"create": {
			current: nil,
			desired: []AuthRule{{Command: "show version", Permit: true}, {Command: `^config.*`, Log: true}},
			want: []string{
				`aaa authorization group "g" 1 match-command "show version" permit`,
				`aaa authorization group "g" 2 match-command "^config.*" deny log`,
			},
		},
		"no change": {current: rulesMap(abc), desired: abc, want: nil},
		"append": {
			current: rulesMap(abc),
			desired: permits("a", "b", "c", "d"),
			want:    []string{`aaa authorization group "g" 4 match-command "d" permit`},
		},
		"insert renumbers the tail, removes first": {
			current: rulesMap(abc),
			desired: permits("a", "x", "b", "c"),
			want: []string{
				`no aaa authorization group "g" 2`,
				`no aaa authorization group "g" 3`,
				`aaa authorization group "g" 2 match-command "x" permit`,
				`aaa authorization group "g" 3 match-command "b" permit`,
				`aaa authorization group "g" 4 match-command "c" permit`,
			},
		},
		"change action and log": {
			current: rulesMap(abc),
			desired: []AuthRule{abc[0], {Command: "b", Log: true}, abc[2]},
			want: []string{
				`no aaa authorization group "g" 2`,
				`aaa authorization group "g" 2 match-command "b" deny log`,
			},
		},
		"shrink": {
			current: rulesMap(abc),
			desired: permits("a"),
			want:    []string{`no aaa authorization group "g" 2`, `no aaa authorization group "g" 3`},
		},
		"gaps on the switch are renumbered": {
			current: map[int]AuthRule{10: abc[0], 20: abc[1]},
			desired: permits("a", "b"),
			want: []string{
				`no aaa authorization group "g" 10`,
				`no aaa authorization group "g" 20`,
				`aaa authorization group "g" 1 match-command "a" permit`,
				`aaa authorization group "g" 2 match-command "b" permit`,
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := BuildAuthGroupConfig("g", tc.current, tc.desired)
			if want := strings.Join(tc.want, "\n"); got != want {
				t.Fatalf("got\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestBuildAuthGroupConfigReplays(t *testing.T) {
	desired := append(permits(core0Commands...), AuthRule{Command: `^config.*`, Log: true})
	gen := BuildAuthGroupConfig("readonly", nil, desired)
	groups, err := ParseRunningConfigAuthGroups(gen)
	if err != nil {
		t.Fatal(err)
	}
	if !AuthRulesEqual(groups["readonly"].Rules, desired) {
		t.Fatalf("replayed %v", groups["readonly"].Rules)
	}
}

func TestValidateAuthGroupName(t *testing.T) {
	for _, ok := range []string{"readonly", "a", "net ops", strings.Repeat("x", 64)} {
		if err := ValidateAuthGroupName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", " lead", "trail ", `q"uote`, `back\slash`, strings.Repeat("x", 65), DefaultSecurityGroup} {
		if err := ValidateAuthGroupName(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestValidateMatchCommand(t *testing.T) {
	for _, ok := range []string{"show version", `show \S+`, "^config.*$"} {
		if err := ValidateMatchCommand(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", " show", `say "hi"`, "tab\there"} {
		if err := ValidateMatchCommand(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestParseRunningConfigCommandAuthorization(t *testing.T) {
	tests := map[string]string{
		"":                                    "none",
		core0AAA:                              "none",
		"aaa authorization commands local\n":  "local",
		"aaa authorization commands radius\n": "radius",
		"aaa authorization commands access-level manager\naaa authorization commands local\n": "local",
		"aaa authorization commands access-level manager\n":                                   "none",
		"interface 1\n   aaa authorization commands local\n   exit\n":                         "none",
	}
	for cfg, want := range tests {
		if got, err := ParseRunningConfigCommandAuthorization(cfg); err != nil || got != want {
			t.Errorf("%q: got %q, %v, want %q", cfg, got, err, want)
		}
	}
	for _, m := range []string{CommandAuthLocal, CommandAuthNone} {
		if got, _ := ParseRunningConfigCommandAuthorization(CommandAuthorizationCommand(m)); got != m {
			t.Errorf("round trip %q = %q", m, got)
		}
	}
}

func TestLocalUserGroup(t *testing.T) {
	groups, err := ParseRunningConfigAuthGroups(core0AAA)
	if err != nil {
		t.Fatal(err)
	}
	if g, ok := LocalUserGroup(groups, "Monitor"); !ok || g != "readonly" {
		t.Fatalf("Monitor = %q, %v", g, ok)
	}
	if _, ok := LocalUserGroup(groups, "manager"); ok {
		t.Fatal("manager is not a local user")
	}
}

func TestAuthRulesDiff(t *testing.T) {
	cur := map[int]AuthRule{1: {Command: "a", Permit: true}, 2: {Command: "b", Permit: true}, 4: {Command: "d", Permit: true}}
	want := []AuthRule{{Command: "a", Permit: true}, {Command: "x", Permit: true}, {Command: "c", Permit: true}}
	got := AuthRulesDiff("g", cur, want)
	exp := []string{
		`rule 2: switch has [aaa authorization group "g" 2 match-command "b" permit], want [aaa authorization group "g" 2 match-command "x" permit]`,
		`rule 3: missing on switch, want [aaa authorization group "g" 3 match-command "c" permit]`,
		`rule 4: switch has extra [aaa authorization group "g" 4 match-command "d" permit]`,
	}
	if !reflect.DeepEqual(got, exp) {
		t.Fatalf("got\n%s", strings.Join(got, "\n"))
	}
	if d := AuthRulesDiff("g", rulesMap(want), want); d != nil {
		t.Fatalf("equal rules diff = %v", d)
	}
}

func TestParseRunningConfigAuthGroupsRejectsMalformedRule(t *testing.T) {
	// For example a rule cut short by line wrapping.
	cfg := `aaa authorization group "readonly" 6 match-command "show interface counters" pe` + "\nrmit\n"
	_, err := ParseRunningConfigAuthGroups(cfg)
	if err == nil || !strings.Contains(err.Error(), `match-command \"show interface counters\" pe"`) {
		t.Fatalf("err = %v, want it to quote the line", err)
	}
	// REST URI rules are a different form and still ignored.
	if _, err := ParseRunningConfigAuthGroups(`aaa authorization group "g" 1 match-uri "/x" permit` + "\n"); err != nil {
		t.Fatal(err)
	}
}
