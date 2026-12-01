package client

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/the-maldridge/bowden/transcript"
)

const fixturePath = "../../fixtures/aoss/session.transcript"

// replayFixtures are the recorded collector sessions. idf02 is the lab
// switch, recorded before the collector set the terminal width; core0 is
// a fully configured switch recorded by cmd/collect on bowden. idf02's
// recording was converted from a scrapligo trace, so it starts with
// libscrapli's early return.
var replayFixtures = []struct {
	name, path, host     string
	setsWidth, converted bool
}{
	{"idf02", fixturePath, "idf02", false, true},
	{"core0", "../../fixtures/aoss_core0/session.transcript", "core0", true, false},
}

// chunkings are the ways a replay can deliver recorded output. A session
// must behave the same under all of them.
var chunkings = []struct {
	name string
	c    transcript.Chunking
}{
	{"as-recorded", transcript.AsRecorded},
	{"bytewise", transcript.Bytewise},
	{"coalesced", transcript.Coalesced},
}

// eachReplay runs f for every fixture under every chunking.
func eachReplay(t *testing.T, f func(t *testing.T, path, host string, c transcript.Chunking)) {
	for _, fx := range replayFixtures {
		for _, ch := range chunkings {
			t.Run(fx.name+"/"+ch.name, func(t *testing.T) { f(t, fx.path, fx.host, ch.c) })
		}
	}
}

// TestFixtureOpen replays the login of each recording and checks the
// session reaches the privileged prompt.
func TestFixtureOpen(t *testing.T) {
	for _, fx := range replayFixtures {
		t.Run(fx.name, func(t *testing.T) {
			cl, err := NewFromFixture(fx.path, transcript.AsRecorded)
			if err != nil {
				t.Fatalf("NewFromFixture: %v", err)
			}
			if cl.opts.setWidth != fx.setsWidth {
				t.Fatalf("setWidth = %v, want %v", cl.opts.setWidth, fx.setsWidth)
			}
			if cl.opts.earlyReturn != fx.converted {
				t.Fatalf("earlyReturn = %v; only a recording converted from scrapligo has one", cl.opts.earlyReturn)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := cl.Open(ctx); err != nil {
				t.Fatalf("Open: %v", err)
			}
			if mode := cl.s.Mode(); mode != ModePrivileged {
				t.Fatalf("mode after Open = %q, want %q", mode, ModePrivileged)
			}
		})
	}
}

// TestFixtureReplay replays each whole recording through Collect, the
// sequence cmd/collect ran to make it, checks what it captured and that
// the recording is used up. A write the recording does not have next
// fails the replay at once with an error naming the section.
func TestFixtureReplay(t *testing.T) {
	eachReplay(t, testFixtureReplay)
}

func testFixtureReplay(t *testing.T, path, host string, c transcript.Chunking) {
	cl, err := NewFromFixture(path, c)
	if err != nil {
		t.Fatalf("NewFromFixture: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := cl.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	got := Collect(ctx, cl, CollectOptions{})
	for _, err := range got.Errors {
		t.Error(err)
	}
	if err := cl.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := cl.Done(); err != nil {
		t.Fatalf("replay not used up: %v", err)
	}

	want := map[string][]string{
		"show_version.txt": {"YA.16.11.0026", "Image stamp:"},
		"prompts.log":      {fmt.Sprintf("privileged_exec: %q", host+"#"), fmt.Sprintf("configuration: %q", host+"(config)#")},
		"errors.log": {
			"Invalid input: badcommand123", "Incomplete input:",
			"Module not present for port or invalid port", "too long. Allowed length is",
		},
		"running_config.cfg":                 {"hostname \"" + host + "\""},
		"shows/show_vlan.txt":                {"VLAN Information"},
		"shows/show_vlan_detail.txt":         {"VLAN Information - VLAN 1"},
		"shows/show_interfaces.txt":          {"Port Counters"},
		"shows/show_interface_detail.txt":    {"Port Counters for port 1"},
		"shows/show_ip_route.txt":            {"IP Route Entries"},
		"shows/show_arp.txt":                 {"IP ARP table"},
		"shows/show_lldp_remote.txt":         {"LLDP Remote Devices Information"},
		"shows/show_lldp_local.txt":          {"LLDP Local Device Information"},
		"shows/show_system.txt":              {"General System Information"},
		"shows/show_time.txt":                {"2026"},
		"shows/show_running_config_full.txt": {"hostname"},
	}
	for file, subs := range want {
		out, ok := got.Files[file]
		if !ok {
			t.Errorf("%s not captured", file)
			continue
		}
		for _, sub := range subs {
			if !strings.Contains(out, sub) {
				t.Errorf("%s missing %q:\n%s", file, sub, out)
			}
		}
	}
	if len(got.Files) != len(want) {
		t.Errorf("captured %d files, want %d", len(got.Files), len(want))
	}
}

// TestFixtureMatchesCapture checks a replay reproduces the files the
// collector wrote next to the recording, so the parser tests that read
// those files see what the session layer delivers.
func TestFixtureMatchesCapture(t *testing.T) {
	for _, fx := range replayFixtures {
		t.Run(fx.name, func(t *testing.T) {
			cl, err := NewFromFixture(fx.path, transcript.AsRecorded)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := cl.Open(ctx); err != nil {
				t.Fatal(err)
			}
			got := Collect(ctx, cl, CollectOptions{})
			dir := filepath.Dir(fx.path)
			for _, file := range []string{"show_version.txt", "running_config.cfg", "shows/show_vlan.txt", "shows/show_interfaces.txt"} {
				disk, err := os.ReadFile(filepath.Join(dir, file))
				if err != nil {
					t.Fatal(err)
				}
				if norm(got.Files[file]) != norm(string(disk)) {
					t.Errorf("%s: replay differs from the captured file\nreplay:\n%s\ncaptured:\n%s", file, got.Files[file], disk)
				}
			}
		})
	}
}

// norm drops blank lines and trailing space, which scrapligo and bowden
// trim differently.
func norm(s string) string {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		if l = strings.TrimRight(l, " \t"); l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}
