package provider

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func commandAuthPlan(method string) map[string]tftypes.Value {
	return map[string]tftypes.Value{
		"id":     tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		"method": tfString(method),
	}
}

func switchCommandAuth(f *fakeSwitch) []string {
	var out []string
	for _, l := range rootLinesOf(f.shows["show running-config"]) {
		if strings.HasPrefix(l, "aaa authorization commands ") {
			out = append(out, l)
		}
	}
	return out
}

func TestCommandAuthorizationLifecycle(t *testing.T) {
	f := fixtureSwitch(t)
	f.shows["show running-config"] = strings.TrimRight(f.shows["show running-config"], "\n") + "\n" + core0Readonly
	emulate(f)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_command_authorization")

	resp := ts.apply("aoss_command_authorization", nil, ts.object(typ, commandAuthPlan("local")))
	failOnDiags(t, "create", resp.Diagnostics)
	if len(f.config) != 1 || f.config[0] != "aaa authorization commands local" {
		t.Fatalf("create sent %q", f.config)
	}
	if got := switchCommandAuth(f); len(got) != 1 {
		t.Fatalf("switch = %q", got)
	}

	// Refresh reads it back unchanged.
	if st := ts.read("aoss_command_authorization", map[string]tftypes.Value{"id": tfString(commandAuthID)}); asString(t, st["method"]) != "local" {
		t.Fatalf("read = %v", st)
	}

	// method = "none" turns it off; the line disappears.
	resp = ts.apply("aoss_command_authorization", resp.NewState, ts.object(typ, map[string]tftypes.Value{
		"id": tfString(commandAuthID), "method": tfString("none"),
	}))
	failOnDiags(t, "update none", resp.Diagnostics)
	if f.config[len(f.config)-1] != "no aaa authorization commands" || len(switchCommandAuth(f)) != 0 {
		t.Fatalf("update sent %q, switch %q", f.config[len(f.config)-1], switchCommandAuth(f))
	}
	if st := ts.read("aoss_command_authorization", map[string]tftypes.Value{"id": tfString(commandAuthID)}); st == nil || asString(t, st["method"]) != "none" {
		t.Fatalf("read after off = %v, want method none kept in state", st)
	}

	// Back on, then destroy turns it off again.
	resp = ts.apply("aoss_command_authorization", resp.NewState, ts.object(typ, map[string]tftypes.Value{
		"id": tfString(commandAuthID), "method": tfString("local"),
	}))
	failOnDiags(t, "update local", resp.Diagnostics)
	n := len(f.config)
	resp = ts.apply("aoss_command_authorization", resp.NewState, ts.null(typ))
	failOnDiags(t, "delete", resp.Diagnostics)
	if len(f.config) != n+1 || f.config[n] != "no aaa authorization commands" || len(switchCommandAuth(f)) != 0 {
		t.Fatalf("delete sent %q, switch %q", f.config[n:], switchCommandAuth(f))
	}

	// Deleting when already off sends nothing.
	resp = ts.apply("aoss_command_authorization", ts.object(typ, map[string]tftypes.Value{
		"id": tfString(commandAuthID), "method": tfString("local"),
	}), ts.null(typ))
	failOnDiags(t, "delete again", resp.Diagnostics)
	if len(f.config) != n+1 {
		t.Fatalf("idempotent delete sent %q", f.config[n+1:])
	}
}

func TestCommandAuthorizationRefusesProviderLocalUser(t *testing.T) {
	f := fixtureSwitch(t)
	// The test provider logs in as "u"; make it a local user.
	f.shows["show running-config"] = strings.TrimRight(f.shows["show running-config"], "\n") + "\n" + core0Readonly +
		"aaa authentication local-user \"U\" group \"readonly\"\n"
	emulate(f)
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_command_authorization")
	resp := ts.apply("aoss_command_authorization", nil, ts.object(typ, commandAuthPlan("local")))
	if !hasError(resp.Diagnostics, `local user in group "readonly"`) {
		t.Fatalf("diagnostics = %v, want lockout refusal", resp.Diagnostics)
	}
	if len(f.config) != 0 {
		t.Fatalf("refused enable still sent %q", f.config)
	}

	// Turning enforcement off is always allowed.
	f.shows["show running-config"] += "aaa authorization commands local\n"
	resp = ts.apply("aoss_command_authorization", nil, ts.object(typ, commandAuthPlan("none")))
	failOnDiags(t, "turn off", resp.Diagnostics)
}

func TestCommandAuthorizationReadBackCatchesIgnoredCommand(t *testing.T) {
	f := fixtureSwitch(t)
	emulate(f, "aaa authorization commands local")
	ts := newTestServer(t, f)
	typ := ts.resourceType("aoss_command_authorization")
	resp := ts.apply("aoss_command_authorization", nil, ts.object(typ, commandAuthPlan("local")))
	if !hasError(resp.Diagnostics, "after the change") {
		t.Fatalf("diagnostics = %v, want a read-back mismatch error", resp.Diagnostics)
	}
}
