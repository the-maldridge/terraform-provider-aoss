package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// fakeSwitch is an in-memory switch that serves canned show output and
// records what the provider asked of it. Each dial returns a new
// fakeConn, so tests can tell logins apart. The idle timer closes
// connections from its own goroutine, so fields are guarded by mu.
type fakeSwitch struct {
	mu sync.Mutex

	shows   map[string]string
	showErr error
	// prompt is what a probe sees; "" means "core0#".
	prompt string
	// configErr, if set, fails the next SendConfig and is then cleared.
	configErr error
	// onConfig, if set, is called with each config sent (with mu held) so
	// a test can update shows to reflect the change.
	onConfig func(input string)
	// onConfigErr, if set, is called like onConfig and its error is
	// returned from SendConfig, like a line the switch rejects.
	onConfigErr func(input string) error

	// saveErr, if set, fails every Save.
	saveErr error

	dials         int
	closes        int
	saves         int
	probes        int
	useAfterClose int
	showLog       []string
	config        []string
	removed       []int
	conns         []*fakeConn
}

// fakeConn is one SSH session to a fakeSwitch.
type fakeConn struct {
	sw     *fakeSwitch
	closed bool
	// dead makes every command fail, as after an idle disconnect.
	dead bool
}

func (f *fakeSwitch) dial(context.Context, *Config) (switchClient, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dials++
	c := &fakeConn{sw: f}
	f.conns = append(f.conns, c)
	return c, nil
}

// use checks the connection may be used; callers hold sw.mu.
func (c *fakeConn) use() error {
	if c.closed {
		c.sw.useAfterClose++
		return errors.New("fake switch: use of closed session")
	}
	if c.dead {
		return errors.New("fake switch: connection reset")
	}
	return nil
}

func (c *fakeConn) Show(_ context.Context, command string) (string, error) {
	f := c.sw
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := c.use(); err != nil {
		return "", err
	}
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

func (c *fakeConn) SendConfig(_ context.Context, input string) error {
	f := c.sw
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := c.use(); err != nil {
		return err
	}
	if err := f.configErr; err != nil {
		f.configErr = nil
		return err
	}
	f.config = append(f.config, input)
	if f.onConfig != nil {
		f.onConfig(input)
	}
	if f.onConfigErr != nil {
		return f.onConfigErr(input)
	}
	return nil
}

func (c *fakeConn) RemoveVLAN(_ context.Context, id int, _ bool) error {
	f := c.sw
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := c.use(); err != nil {
		return err
	}
	f.removed = append(f.removed, id)
	return nil
}

func (c *fakeConn) Prompt(context.Context) (string, error) {
	f := c.sw
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probes++
	if err := c.use(); err != nil {
		return "", err
	}
	if f.prompt == "" {
		return "core0#", nil
	}
	return f.prompt, nil
}

func (c *fakeConn) Save(context.Context) error {
	f := c.sw
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := c.use(); err != nil {
		return err
	}
	if f.saveErr != nil {
		return f.saveErr
	}
	f.saves++
	return nil
}

func (f *fakeSwitch) saveCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.saves
}

func (c *fakeConn) Close(context.Context) error {
	f := c.sw
	f.mu.Lock()
	defer f.mu.Unlock()
	if !c.closed {
		c.closed = true
		f.closes++
	}
	return nil
}

func (f *fakeSwitch) count(command string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.showLog {
		if c == command {
			n++
		}
	}
	return n
}

// stats returns dials, closes and probes.
func (f *fakeSwitch) stats() (dials, closes, probes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dials, f.closes, f.probes
}

func newFakeConfig(f *fakeSwitch) *Config {
	return &Config{Host: "fake", Username: "u", Password: "p", IdleTimeout: defaultIdleTimeout, dial: f.dial}
}

// newFakeConfigIdle is newFakeConfig with a custom idle timeout.
func newFakeConfigIdle(f *fakeSwitch, idle time.Duration) *Config {
	cfg := newFakeConfig(f)
	cfg.IdleTimeout = idle
	return cfg
}

// waitFor polls cond for up to two seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func sendConfig(cfg *Config, input string) error {
	ctx := context.Background()
	return useSwitch(ctx, cfg, func(s *session) error { return s.SendConfig(ctx, input) })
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
	if dials, _, probes := f.stats(); dials != 1 || probes != 0 {
		t.Fatalf("dials=%d probes=%d, want 1 and 0: cache hits must not touch the switch", dials, probes)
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
	if dials, _, _ := f.stats(); dials != 1 {
		t.Fatalf("dials = %d, want one session for the whole callback", dials)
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
	runningConfig, err := os.ReadFile("../../fixtures/aoss_core0/running_config.cfg")
	if err != nil {
		t.Fatal(err)
	}
	interfaces, err := os.ReadFile("../../fixtures/aoss_core0/shows/show_interfaces.txt")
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
	// aoss_interface last, so the first three refreshes are served from
	// one running-config fetch and the interface refresh reuses the open
	// session (after a probe) for "show interfaces".
	refresh := []struct{ typ, id string }{
		{"aoss_hostname", "core0"},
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
	if dials, _, probes := f.stats(); dials != 1 || probes != 1 {
		t.Errorf("dials=%d probes=%d, want one login reused once", dials, probes)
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

func TestSessionReusedAcrossOperations(t *testing.T) {
	f := &fakeSwitch{}
	cfg := newFakeConfig(f)
	for _, line := range []string{"vlan 5", "vlan 6", "vlan 7"} {
		if err := sendConfig(cfg, line); err != nil {
			t.Fatalf("SendConfig %q: %v", line, err)
		}
	}
	dials, closes, probes := f.stats()
	if dials != 1 || closes != 0 || probes != 2 {
		t.Fatalf("dials=%d closes=%d probes=%d, want 1 login kept open and probed before each reuse", dials, closes, probes)
	}
}

func TestSessionClosedAfterIdle(t *testing.T) {
	f := &fakeSwitch{}
	cfg := newFakeConfigIdle(f, 20*time.Millisecond)
	if err := sendConfig(cfg, "vlan 5"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "idle close", func() bool { _, closes, _ := f.stats(); return closes == 1 })
	if err := sendConfig(cfg, "vlan 6"); err != nil {
		t.Fatal(err)
	}
	dials, _, probes := f.stats()
	if dials != 2 || probes != 0 {
		t.Fatalf("dials=%d probes=%d, want a fresh login after the idle close", dials, probes)
	}
	if f.useAfterClose != 0 {
		t.Fatalf("closed session used %d times", f.useAfterClose)
	}
}

func TestSessionIdleTimerResetByActivity(t *testing.T) {
	f := &fakeSwitch{}
	cfg := newFakeConfigIdle(f, 200*time.Millisecond)
	for i := 0; i < 3; i++ {
		if err := sendConfig(cfg, "vlan 5"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(120 * time.Millisecond)
	}
	// 360ms have passed since the first operation, but never 200ms idle.
	if dials, closes, _ := f.stats(); dials != 1 || closes != 0 {
		t.Fatalf("dials=%d closes=%d, want the session kept open while busy", dials, closes)
	}
	waitFor(t, "idle close", func() bool { _, closes, _ := f.stats(); return closes == 1 })
}

func TestSessionDiscardedOnError(t *testing.T) {
	f := &fakeSwitch{configErr: errors.New("timeout")}
	cfg := newFakeConfig(f)
	if err := sendConfig(cfg, "vlan 5"); err == nil {
		t.Fatal("expected error")
	}
	if _, closes, _ := f.stats(); closes != 1 {
		t.Fatalf("closes = %d, want the failed session closed at once", closes)
	}
	if err := sendConfig(cfg, "vlan 6"); err != nil {
		t.Fatal(err)
	}
	dials, _, probes := f.stats()
	if dials != 2 || probes != 0 {
		t.Fatalf("dials=%d probes=%d, want a fresh login, not reuse", dials, probes)
	}
}

func TestSessionFailureAfterProbeNotRetried(t *testing.T) {
	f := &fakeSwitch{}
	cfg := newFakeConfig(f)
	if err := sendConfig(cfg, "vlan 5"); err != nil {
		t.Fatal(err)
	}
	// The session passes its probe, then the change itself fails: part of
	// it may have reached the switch, so it must not be resent.
	f.mu.Lock()
	f.configErr = errors.New("connection reset mid-change")
	f.mu.Unlock()
	if err := sendConfig(cfg, "vlan 6"); err == nil {
		t.Fatal("expected error")
	}
	dials, closes, _ := f.stats()
	if dials != 1 || closes != 1 {
		t.Fatalf("dials=%d closes=%d, want no reconnect and the session discarded", dials, closes)
	}
	if len(f.config) != 1 {
		t.Fatalf("config sent %v, want only the first change", f.config)
	}
}

func TestSessionReconnectsWhenProbeFails(t *testing.T) {
	tests := map[string]func(f *fakeSwitch){
		"dead connection":   func(f *fakeSwitch) { f.conns[0].dead = true },
		"left in vlan mode": func(f *fakeSwitch) { f.prompt = "core0(vlan-10)#" },
		"left in config":    func(f *fakeSwitch) { f.prompt = "core0(config)#" },
		"unexpected prompt": func(f *fakeSwitch) { f.prompt = "Press any key to continue" },
	}
	for name, breakIt := range tests {
		t.Run(name, func(t *testing.T) {
			f := &fakeSwitch{}
			cfg := newFakeConfig(f)
			if err := sendConfig(cfg, "vlan 5"); err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			breakIt(f)
			f.mu.Unlock()
			if err := sendConfig(cfg, "vlan 6"); err != nil {
				t.Fatalf("SendConfig after reconnect: %v", err)
			}
			dials, closes, probes := f.stats()
			if dials != 2 || closes != 1 || probes != 1 {
				t.Fatalf("dials=%d closes=%d probes=%d, want the bad session closed and a fresh login", dials, closes, probes)
			}
			if len(f.config) != 2 || f.config[1] != "vlan 6" {
				t.Fatalf("config sent %v, want vlan 6 sent once on the new session", f.config)
			}
			if f.useAfterClose != 0 {
				t.Fatalf("closed session used %d times", f.useAfterClose)
			}
		})
	}
}

func TestSessionIdleTimeoutZeroClosesEachTime(t *testing.T) {
	f := &fakeSwitch{}
	cfg := newFakeConfigIdle(f, 0)
	for _, line := range []string{"vlan 5", "vlan 6"} {
		if err := sendConfig(cfg, line); err != nil {
			t.Fatal(err)
		}
		if _, closes, _ := f.stats(); closes != f.dials {
			t.Fatalf("closes=%d dials=%d, want the session closed when the operation ends", closes, f.dials)
		}
	}
	dials, _, probes := f.stats()
	if dials != 2 || probes != 0 {
		t.Fatalf("dials=%d probes=%d, want a fresh login per operation", dials, probes)
	}
}

func TestValidateIdleTimeout(t *testing.T) {
	tests := map[string]struct {
		value   string
		wantErr bool
		errMsg  string
	}{
		"seconds":  {value: "5s"},
		"minutes":  {value: "1m30s"},
		"zero":     {value: "0s"},
		"bare 0":   {value: "0"},
		"no unit":  {value: "5", wantErr: true, errMsg: "not a duration"},
		"garbage":  {value: "soon", wantErr: true, errMsg: "not a duration"},
		"negative": {value: "-1s", wantErr: true, errMsg: "must not be negative"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			checkDiags(t, stringDiags(stringFunc{check: validateIdleTimeout}, "session_idle_timeout", tc.value), tc.wantErr, tc.errMsg)
		})
	}
}

// change sends one config line through useSwitch.
func change(t *testing.T, cfg *Config, line string) error {
	t.Helper()
	return useSwitch(context.Background(), cfg, func(s *session) error {
		return s.SendConfig(context.Background(), line)
	})
}

func TestSaveConfigAfterChange(t *testing.T) {
	f := &fakeSwitch{shows: map[string]string{"show running-config": "hostname \"core0\"\n"}}
	cfg := newFakeConfig(f)
	cfg.SaveConfig = true
	// Reads leave nothing to save.
	if err := useSwitch(context.Background(), cfg, func(s *session) error {
		_, err := s.Show(context.Background(), "show running-config")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := f.saveCount(); n != 0 {
		t.Fatalf("a read saved %d times", n)
	}
	if err := change(t, cfg, "vlan 10"); err != nil {
		t.Fatal(err)
	}
	if n := f.saveCount(); n != 1 {
		t.Fatalf("saves after a change = %d, want 1", n)
	}
	// Saved: a later read does not save again.
	if err := useSwitch(context.Background(), cfg, func(*session) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if n := f.saveCount(); n != 1 {
		t.Fatalf("saves = %d after a read, want still 1", n)
	}
}

func TestSaveConfigOffByDefault(t *testing.T) {
	f := &fakeSwitch{}
	cfg := newFakeConfig(f)
	if err := change(t, cfg, "vlan 10"); err != nil {
		t.Fatal(err)
	}
	if n := f.saveCount(); n != 0 {
		t.Fatalf("saved %d times without save_config", n)
	}
}

func TestSaveConfigLastOfBurstSaves(t *testing.T) {
	// Three changes queue up behind one that holds the switch: only the
	// last to run saves.
	f := &fakeSwitch{}
	cfg := newFakeConfig(f)
	cfg.SaveConfig = true
	holding, release := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = useSwitch(context.Background(), cfg, func(s *session) error {
			close(holding)
			<-release
			return s.SendConfig(context.Background(), "vlan 1")
		})
	}()
	<-holding
	for i := 2; i <= 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := change(t, cfg, fmt.Sprintf("vlan %d", i)); err != nil {
				t.Error(err)
			}
		}()
	}
	for atomic.LoadInt32(&cfg.waiting) != 3 {
		time.Sleep(time.Millisecond)
	}
	close(release)
	wg.Wait()
	if n := len(f.config); n != 4 {
		t.Fatalf("changes sent = %d, want 4", n)
	}
	if n := f.saveCount(); n != 1 {
		t.Fatalf("saves = %d, want 1", n)
	}
}

func TestSaveConfigFailureIsRetried(t *testing.T) {
	f := &fakeSwitch{saveErr: errors.New("flash busy")}
	cfg := newFakeConfig(f)
	cfg.SaveConfig = true
	err := change(t, cfg, "vlan 10")
	if err == nil || !strings.Contains(err.Error(), "write memory") || !strings.Contains(err.Error(), "flash busy") {
		t.Fatalf("change = %v, want the save failure", err)
	}
	f.mu.Lock()
	f.saveErr = nil
	f.mu.Unlock()
	// The next operation, even a read, saves what is still unsaved.
	if err := useSwitch(context.Background(), cfg, func(*session) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if n := f.saveCount(); n != 1 {
		t.Fatalf("saves = %d, want 1", n)
	}
}

func TestSaveConfigAfterFailedChange(t *testing.T) {
	// A change that fails may have reached the switch in part, and its
	// session is discarded: the save runs on a fresh one.
	f := &fakeSwitch{configErr: errors.New("Invalid input: vlan")}
	cfg := newFakeConfig(f)
	cfg.SaveConfig = true
	if err := change(t, cfg, "vlan 10"); err == nil {
		t.Fatal("change succeeded, want the switch's rejection")
	}
	if n := f.saveCount(); n != 1 {
		t.Fatalf("saves = %d, want 1", n)
	}
	if dials, _, _ := f.stats(); dials != 2 {
		t.Fatalf("dials = %d, want 2 (the failed session is not reused)", dials)
	}
}

func TestCloseSessions(t *testing.T) {
	f := &fakeSwitch{shows: map[string]string{"show version": "v"}}
	cfg := newFakeConfigIdle(f, time.Hour)
	if err := useSwitch(context.Background(), cfg, func(s *session) error {
		_, err := s.Show(context.Background(), "show version")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, closes, _ := f.stats(); closes != 0 {
		t.Fatalf("closed %d times before CloseSessions; the session should be kept open", closes)
	}
	CloseSessions()
	if _, closes, _ := f.stats(); closes != 1 || cfg.state.conn != nil {
		t.Fatalf("closes = %d, conn = %v; want the kept-open session closed", closes, cfg.state.conn)
	}
}
