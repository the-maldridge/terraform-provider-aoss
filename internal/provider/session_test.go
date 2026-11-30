package provider

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// fakeSwitch is an in-memory switchClient that serves canned show output
// and records what the provider asked of it.
type fakeSwitch struct {
	shows   map[string]string
	showErr error

	dials   int
	closes  int
	showLog []string
	config  []string
	removed []int
}

func (f *fakeSwitch) dial(context.Context, *Config) (switchClient, error) {
	f.dials++
	return f, nil
}

func (f *fakeSwitch) Show(_ context.Context, command string) (string, error) {
	f.showLog = append(f.showLog, command)
	if f.showErr != nil {
		return "", f.showErr
	}
	out, ok := f.shows[command]
	if !ok {
		return "", errors.New("fake switch: unexpected command " + command)
	}
	return out, nil
}

func (f *fakeSwitch) SendConfig(_ context.Context, input string) error {
	f.config = append(f.config, input)
	return nil
}

func (f *fakeSwitch) RemoveVLAN(_ context.Context, id int, _ bool) error {
	f.removed = append(f.removed, id)
	return nil
}

func (f *fakeSwitch) Close(context.Context) error {
	f.closes++
	return nil
}

func (f *fakeSwitch) count(command string) int {
	n := 0
	for _, c := range f.showLog {
		if c == command {
			n++
		}
	}
	return n
}

func newFakeConfig(f *fakeSwitch) *Config {
	return &Config{Host: "fake", Username: "u", Password: "p", dial: f.dial}
}

func TestSessionCachesShow(t *testing.T) {
	ctx := context.Background()
	f := &fakeSwitch{shows: map[string]string{"show running-config": "cfg-1"}}
	cfg := newFakeConfig(f)

	for i := 0; i < 3; i++ {
		err := useSwitch(ctx, cfg, func(s *session) error {
			out, err := s.Show(ctx, "show running-config")
			if err == nil && out != "cfg-1" {
				t.Fatalf("Show = %q, want cfg-1", out)
			}
			return err
		})
		if err != nil {
			t.Fatalf("useSwitch: %v", err)
		}
	}
	if got := f.count("show running-config"); got != 1 {
		t.Fatalf("running-config fetched %d times, want 1", got)
	}
	if f.dials != 1 || f.closes != 1 {
		t.Fatalf("dials=%d closes=%d, want 1 and 1: cache hits must not log in", f.dials, f.closes)
	}
}

func TestSessionWriteInvalidatesCache(t *testing.T) {
	ctx := context.Background()
	f := &fakeSwitch{shows: map[string]string{"show running-config": "before"}}
	cfg := newFakeConfig(f)

	err := useSwitch(ctx, cfg, func(s *session) error {
		if _, err := s.Show(ctx, "show running-config"); err != nil {
			return err
		}
		f.shows["show running-config"] = "after"
		if err := s.SendConfig(ctx, "vlan 5"); err != nil {
			return err
		}
		// The read-back after a write must reach the switch.
		out, err := s.Show(ctx, "show running-config")
		if err == nil && out != "after" {
			t.Fatalf("Show after SendConfig = %q, want fresh output", out)
		}
		f.shows["show running-config"] = "after-delete"
		if err := s.RemoveVLAN(ctx, 5, false); err != nil {
			return err
		}
		out, err = s.Show(ctx, "show running-config")
		if err == nil && out != "after-delete" {
			t.Fatalf("Show after RemoveVLAN = %q, want fresh output", out)
		}
		return err
	})
	if err != nil {
		t.Fatalf("useSwitch: %v", err)
	}
	if got := f.count("show running-config"); got != 3 {
		t.Fatalf("running-config fetched %d times, want 3", got)
	}
	if f.dials != 1 {
		t.Fatalf("dials = %d, want one session for the whole callback", f.dials)
	}
}

func TestSessionDoesNotCacheErrors(t *testing.T) {
	ctx := context.Background()
	f := &fakeSwitch{showErr: errors.New("timeout")}
	cfg := newFakeConfig(f)
	show := func() error {
		return useSwitch(ctx, cfg, func(s *session) error {
			_, err := s.Show(ctx, "show running-config")
			return err
		})
	}
	if err := show(); err == nil {
		t.Fatal("expected error")
	}
	f.showErr = nil
	f.shows = map[string]string{"show running-config": "ok"}
	if err := show(); err != nil {
		t.Fatalf("second show: %v", err)
	}
	if got := f.count("show running-config"); got != 2 {
		t.Fatalf("running-config fetched %d times, want 2 (errors must not be cached)", got)
	}
}

func TestSessionCachePerProviderInstance(t *testing.T) {
	ctx := context.Background()
	f := &fakeSwitch{shows: map[string]string{"show running-config": "x"}}
	for _, cfg := range []*Config{newFakeConfig(f), newFakeConfig(f)} {
		if err := useSwitch(ctx, cfg, func(s *session) error {
			_, err := s.Show(ctx, "show running-config")
			return err
		}); err != nil {
			t.Fatalf("useSwitch: %v", err)
		}
	}
	if got := f.count("show running-config"); got != 2 {
		t.Fatalf("running-config fetched %d times, want 2 (one per provider instance)", got)
	}
}

// TestRefreshFetchesRunningConfigOnce refreshes one of every resource
// through the real provider server, as terraform plan does, and checks
// the switch was logged into once and each show command ran once.
func TestRefreshFetchesRunningConfigOnce(t *testing.T) {
	ctx := context.Background()
	runningConfig, err := os.ReadFile("../../fixtures/aoss/running_config.cfg")
	if err != nil {
		t.Fatal(err)
	}
	interfaces, err := os.ReadFile("../../fixtures/aoss/shows/show_interfaces.txt")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSwitch{shows: map[string]string{
		"show running-config": string(runningConfig),
		"show interfaces":     string(interfaces),
	}}

	server, err := providerserver.NewProtocol6WithError(&aossProvider{version: "test", dial: f.dial})()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}

	providerType := schemas.Provider.ValueType()
	providerCfg := dynamicValue(t, providerType, map[string]string{"host": "fake", "username": "u", "password": "p"})
	cresp, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: providerCfg})
	if err != nil {
		t.Fatal(err)
	}
	failOnDiags(t, "ConfigureProvider", cresp.Diagnostics)

	// Ids present in the fixture running config, in a fixed order:
	// aoss_interface last, so the first three refreshes share one login
	// and running-config fetch, and the interface refresh logs in once more
	// only for "show interfaces".
	refresh := []struct{ typ, id string }{
		{"aoss_hostname", "idf02"},
		{"aoss_vlan", "30"},
		{"aoss_management_vlan", "30"},
		{"aoss_interface", "24"},
	}
	for _, r := range refresh {
		typ, id := r.typ, r.id
		state := dynamicValue(t, schemas.ResourceSchemas[typ].ValueType(), map[string]string{"id": id})
		rresp, err := server.ReadResource(ctx, &tfprotov6.ReadResourceRequest{TypeName: typ, CurrentState: state})
		if err != nil {
			t.Fatalf("ReadResource %s: %v", typ, err)
		}
		failOnDiags(t, "ReadResource "+typ, rresp.Diagnostics)
		if rresp.NewState == nil {
			t.Fatalf("%s %s: resource dropped from state", typ, id)
		}
		raw, err := rresp.NewState.Unmarshal(schemas.ResourceSchemas[typ].ValueType())
		if err != nil {
			t.Fatal(err)
		}
		if raw.IsNull() {
			t.Fatalf("%s %s: resource removed from state; fixture should contain it", typ, id)
		}
	}

	if got := f.count("show running-config"); got != 1 {
		t.Errorf("show running-config ran %d times across %d refreshes, want 1", got, len(refresh))
	}
	if got := f.count("show interfaces"); got != 1 {
		t.Errorf("show interfaces ran %d times, want 1", got)
	}
	if f.dials != 2 {
		t.Errorf("logged in %d times, want 2 (once per distinct show command)", f.dials)
	}
}

// dynamicValue builds an object of typ with the given string attributes
// set and every other attribute null.
func dynamicValue(t *testing.T, typ tftypes.Type, set map[string]string) *tfprotov6.DynamicValue {
	t.Helper()
	obj, ok := typ.(tftypes.Object)
	if !ok {
		t.Fatalf("type %s is not an object", typ)
	}
	vals := make(map[string]tftypes.Value, len(obj.AttributeTypes))
	for name, at := range obj.AttributeTypes {
		if v, ok := set[name]; ok {
			vals[name] = tftypes.NewValue(at, v)
			continue
		}
		vals[name] = tftypes.NewValue(at, nil)
	}
	dv, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, vals))
	if err != nil {
		t.Fatal(err)
	}
	return &dv
}

func failOnDiags(t *testing.T, what string, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s: %s", what, d.Summary, d.Detail)
		}
	}
}
