package provider

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const core0Readonly = `aaa authorization group "readonly" 1 match-command "display memory" permit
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
`

var core0ReadonlyCommands = []string{
	"display memory", "no page", "no paging", "show cpuload per-cpu", "show interface",
	"show interface counters", "show memory", "show summary", "show update", "show version", "top memory",
}

type ruleSpec struct {
	command, action string
	log             bool
}

func permitRules(cmds ...string) []ruleSpec {
	out := make([]ruleSpec, len(cmds))
	for i, c := range cmds {
		out[i] = ruleSpec{command: c, action: "permit"}
	}
	return out
}

var authRuleTF = tftypes.Object{AttributeTypes: map[string]tftypes.Type{
	"command": tftypes.String, "action": tftypes.String, "log": tftypes.Bool,
}}

func authGroupPlan(name string, id tftypes.Value, rules []ruleSpec) map[string]tftypes.Value {
	vals := make([]tftypes.Value, len(rules))
	for i, r := range rules {
		vals[i] = tftypes.NewValue(authRuleTF, map[string]tftypes.Value{
			"command": tfString(r.command), "action": tfString(r.action), "log": tfBool(r.log),
		})
	}
	return map[string]tftypes.Value{
		"id":    id,
		"name":  tfString(name),
		"rules": tftypes.NewValue(tftypes.List{ElementType: authRuleTF}, vals),
		"users": tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, tftypes.UnknownValue),
	}
}

var unknownID = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)

// authBase is core0 without its authorization groups, local users and
// enforcement, plus extra running-config lines.
func authBase(t *testing.T, extra string) *fakeSwitch {
	t.Helper()
	f := core0Without(t, "aaa authorization commands", "aaa authorization group", "aaa authentication local-user")
	f.shows["show running-config"] = strings.TrimRight(f.shows["show running-config"], "\n") + "\n" + extra
	return f
}

// authSwitch is authBase emulating authorization-group commands.
func authSwitch(t *testing.T, extra string, ignore ...string) *fakeSwitch {
	t.Helper()
	f := authBase(t, extra)
	emulateAAA(f, ignore...)
	return f
}

func authRulesOnSwitch(f *fakeSwitch, group string) []string {
	var out []string
	for _, l := range rootLinesOf(f.shows["show running-config"]) {
		if strings.HasPrefix(l, `aaa authorization group "`+group+`" `) {
			out = append(out, l)
		}
	}
	return out
}

func TestAuthorizationGroupLifecycle(t *testing.T) {
	f := authSwitch(t, "")
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_authorization_group")

	rules := []ruleSpec{{"show version", "permit", false}, {"show system", "permit", false}}
	resp := ts.apply("aoss_authorization_group", nil, ts.object(typ, authGroupPlan("ops", unknownID, rules)))
	failOnDiags(t, "create", resp.Diagnostics)
	want := `aaa authorization group "ops" 1 match-command "show version" permit` + "\n" +
		`aaa authorization group "ops" 2 match-command "show system" permit`
	if len(f.config) != 1 || f.config[0] != want {
		t.Fatalf("create sent %q, want %q", f.config, want)
	}
	if st := ts.attrs(typ, resp.NewState); asString(t, st["id"]) != "ops" || len(asStrings(t, st["users"])) != 0 {
		t.Fatalf("state = %v", st)
	}

	// Append sends one line.
	rules = append(rules, ruleSpec{"show vlans", "permit", false})
	resp = ts.apply("aoss_authorization_group", resp.NewState, ts.object(typ, authGroupPlan("ops", tfString("ops"), rules)))
	failOnDiags(t, "append", resp.Diagnostics)
	if got := f.config[len(f.config)-1]; got != `aaa authorization group "ops" 3 match-command "show vlans" permit` {
		t.Fatalf("append sent %q", got)
	}

	// Insert a logged deny in the middle: the tail is removed before it is
	// re-added, or the emulated switch rejects the duplicate sequence.
	rules = []ruleSpec{rules[0], {`^config.*`, "deny", true}, rules[1], rules[2]}
	resp = ts.apply("aoss_authorization_group", resp.NewState, ts.object(typ, authGroupPlan("ops", tfString("ops"), rules)))
	failOnDiags(t, "insert", resp.Diagnostics)
	wantRules := []string{
		`aaa authorization group "ops" 1 match-command "show version" permit`,
		`aaa authorization group "ops" 2 match-command "^config.*" deny log`,
		`aaa authorization group "ops" 3 match-command "show system" permit`,
		`aaa authorization group "ops" 4 match-command "show vlans" permit`,
	}
	got := authRulesOnSwitch(f, "ops")
	sort.Strings(got)
	sort.Strings(wantRules)
	if !reflect.DeepEqual(got, wantRules) {
		t.Fatalf("switch rules after insert =\n%s", strings.Join(got, "\n"))
	}

	// Delete removes rule by rule.
	resp = ts.apply("aoss_authorization_group", resp.NewState, ts.null(typ))
	failOnDiags(t, "delete", resp.Diagnostics)
	if got := authRulesOnSwitch(f, "ops"); len(got) != 0 {
		t.Fatalf("rules left after delete: %q", got)
	}
	if strings.Contains(f.config[len(f.config)-1], `no aaa authorization group "ops"`+"\n") ||
		strings.HasSuffix(f.config[len(f.config)-1], `no aaa authorization group "ops"`) {
		t.Fatalf("delete used the whole-group form, which the switch ignores: %q", f.config[len(f.config)-1])
	}
}

func TestAuthorizationGroupAdoptsExisting(t *testing.T) {
	f := authSwitch(t, core0Readonly)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_authorization_group")
	resp := ts.apply("aoss_authorization_group", nil, ts.object(typ, authGroupPlan("readonly", unknownID, permitRules(core0ReadonlyCommands...))))
	failOnDiags(t, "create", resp.Diagnostics)
	if len(f.config) != 0 {
		t.Fatalf("adopting an identical group sent %q", f.config)
	}
	if users := asStrings(t, ts.attrs(typ, resp.NewState)["users"]); !reflect.DeepEqual(users, []string{"monitor"}) {
		t.Fatalf("users = %v", users)
	}
}

func TestAuthorizationGroupImportCore0(t *testing.T) {
	f := authSwitch(t, core0Readonly)
	ts := newTestServer(t, f)
	st := ts.read("aoss_authorization_group", map[string]tftypes.Value{"id": tfString("readonly")})
	if st == nil {
		t.Fatal("group not found")
	}
	var rules []tftypes.Value
	if err := st["rules"].As(&rules); err != nil {
		t.Fatal(err)
	}
	if len(rules) != 11 {
		t.Fatalf("read %d rules, want 11", len(rules))
	}
	var first map[string]tftypes.Value
	if err := rules[0].As(&first); err != nil {
		t.Fatal(err)
	}
	if asString(t, first["command"]) != "display memory" || asString(t, first["action"]) != "permit" || asBool(t, first["log"]) {
		t.Fatalf("first rule = %v", first)
	}
	if users := asStrings(t, st["users"]); !reflect.DeepEqual(users, []string{"monitor"}) {
		t.Fatalf("users = %v", users)
	}
	if st := ts.read("aoss_authorization_group", map[string]tftypes.Value{"id": tfString("nope")}); st != nil {
		t.Fatalf("missing group read = %v", st)
	}
}

func TestAuthorizationGroupDeleteRefusedWithUsers(t *testing.T) {
	f := authSwitch(t, core0Readonly)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_authorization_group")
	prior := ts.object(typ, map[string]tftypes.Value{
		"id":    tfString("readonly"),
		"name":  tfString("readonly"),
		"rules": authGroupPlan("readonly", unknownID, permitRules(core0ReadonlyCommands...))["rules"],
		"users": tfStringSet("monitor"),
	})
	resp := ts.apply("aoss_authorization_group", prior, ts.null(typ))
	if !hasError(resp.Diagnostics, "still has local users: monitor") {
		t.Fatalf("diagnostics = %v, want refusal naming monitor", resp.Diagnostics)
	}
	if len(f.config) != 0 {
		t.Fatalf("refused delete still sent %q", f.config)
	}
}

func TestAuthorizationGroupReadBackCatchesIgnoredCommand(t *testing.T) {
	f := authSwitch(t, "", `aaa authorization group "ops" 1 match-command "show version" permit`)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_authorization_group")
	resp := ts.apply("aoss_authorization_group", nil, ts.object(typ, authGroupPlan("ops", unknownID, permitRules("show version"))))
	if !hasError(resp.Diagnostics, "does not match the configured rules") {
		t.Fatalf("diagnostics = %v, want a read-back mismatch error", resp.Diagnostics)
	}
}
