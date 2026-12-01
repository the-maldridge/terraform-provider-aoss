package client

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/the-maldridge/bowden/transcript"
)

// loginPrefix returns the idf02 recording up to its first command
// ("show version"): the login, the legend and "no page". A synthetic
// session is this prefix plus hand-written events, so Open replays the
// real login and the test only has to write the flow it is about.
func loginPrefix(t *testing.T) *transcript.Transcript {
	t.Helper()
	f, err := os.Open(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr, err := transcript.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range tr.Events {
		if e.Kind == transcript.Write && string(e.Data) == "show version" {
			tr.Events = tr.Events[:i]
			return tr
		}
	}
	t.Fatalf("%s: no \"show version\"", fixturePath)
	return nil
}

// w and r build written and read events.
func w(s string) transcript.Event { return transcript.Event{Kind: transcript.Write, Data: []byte(s)} }
func r(s string) transcript.Event { return transcript.Event{Kind: transcript.Read, Data: []byte(s)} }

// cmd is a command the switch echoes, answers with out, and ends with
// prompt.
func cmd(line, out, prompt string) []transcript.Event {
	return []transcript.Event{w(line + "\n"), r(line + "\r\n" + out + prompt + " ")}
}

// synthetic opens a replay of the login followed by events, under every
// chunking, and runs f with it.
func synthetic(t *testing.T, events [][]transcript.Event, f func(t *testing.T, ctx context.Context, cl *Client)) {
	t.Helper()
	for _, ch := range chunkings {
		t.Run(ch.name, func(t *testing.T) {
			tr := loginPrefix(t)
			for _, ev := range events {
				tr.Events = append(tr.Events, ev...)
			}
			cl := newReplay(tr, ch.c, t.Name())
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := cl.Open(ctx); err != nil {
				t.Fatalf("Open: %v", err)
			}
			f(t, ctx, cl)
		})
	}
}

// used checks a replay ended exactly where its recording does. A prompt
// matches without its trailing space, so the session's reader may still
// be taking the last bytes when the operation returns; they get a moment
// to arrive.
func used(t *testing.T, cl *Client) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		err := cl.Done()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("replay not used up: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRemoveVLANPrompted(t *testing.T) {
	// The VLAN is a port's only untagged home, so the switch asks before
	// moving the port to the default VLAN. The answer is sent once.
	synthetic(t, [][]transcript.Event{
		cmd("config terminal", "", "idf02(config)#"),
		{
			w("no vlan 3\n"),
			r("no vlan 3\r\nThe following ports will be moved to the default VLAN:\r\n6-10\r\nDo you want to continue? [y/n] "),
			w("Y\n"),
			r("Y\r\nidf02(config)# "),
		},
		cmd("end", "", "idf02#"),
	}, func(t *testing.T, ctx context.Context, cl *Client) {
		if err := cl.RemoveVLAN(ctx, 3, true); err != nil {
			t.Fatalf("RemoveVLAN(3, true): %v", err)
		}
		used(t, cl)
	})
}

func TestRemoveVLANNoPrompt(t *testing.T) {
	// confirm allows the question, but no port is orphaned so it is not
	// asked: nothing is typed and the prompt ends the command.
	synthetic(t, [][]transcript.Event{
		cmd("config terminal", "", "idf02(config)#"),
		cmd("no vlan 3", "", "idf02(config)#"),
		cmd("end", "", "idf02#"),
	}, func(t *testing.T, ctx context.Context, cl *Client) {
		if err := cl.RemoveVLAN(ctx, 3, true); err != nil {
			t.Fatalf("RemoveVLAN(3, true): %v", err)
		}
		used(t, cl)
	})
}

func TestRemoveVLANRejected(t *testing.T) {
	synthetic(t, [][]transcript.Event{
		cmd("config terminal", "", "idf02(config)#"),
		cmd("no vlan 3", "Invalid input: 3\r\n", "idf02(config)#"),
	}, func(t *testing.T, ctx context.Context, cl *Client) {
		err := cl.RemoveVLAN(ctx, 3, false)
		if err == nil || !strings.Contains(err.Error(), "Invalid input") {
			t.Fatalf("RemoveVLAN(3, false) = %v, want the switch's rejection", err)
		}
	})
}

func TestSendConfigMultiLine(t *testing.T) {
	// A block is sent a line at a time, each line waiting for its prompt;
	// lines that enter a context stay in configuration mode.
	synthetic(t, [][]transcript.Event{
		cmd("config terminal", "", "idf02(config)#"),
		cmd("vlan 10", "", "idf02(vlan-10)#"),
		cmd("name \"Users\"", "", "idf02(vlan-10)#"),
		cmd("exit", "", "idf02(config)#"),
		cmd("interface 1", "", "idf02(eth-1)#"),
		cmd("exit", "", "idf02(config)#"),
		cmd("end", "", "idf02#"),
	}, func(t *testing.T, ctx context.Context, cl *Client) {
		if err := cl.SendConfig(ctx, "vlan 10\n   name \"Users\"\n   exit\n\ninterface 1\nexit\n"); err != nil {
			t.Fatalf("SendConfig: %v", err)
		}
		used(t, cl)
	})
}

func TestSendConfigStopsAtRejection(t *testing.T) {
	// The first rejected line ends the change; later lines are not sent.
	synthetic(t, [][]transcript.Event{
		cmd("config terminal", "", "idf02(config)#"),
		cmd("vlan 10", "", "idf02(vlan-10)#"),
		cmd("name "+strings.Repeat("x", 40), "String xxxxxxxxxxxxxxxxxxxxxxxxxxxxx... too long. Allowed length is 32\r\n characters.\r\n", "idf02(vlan-10)#"),
	}, func(t *testing.T, ctx context.Context, cl *Client) {
		err := cl.SendConfig(ctx, "vlan 10\nname "+strings.Repeat("x", 40)+"\nexit")
		if err == nil || !strings.Contains(err.Error(), "too long") {
			t.Fatalf("SendConfig = %v, want the switch's rejection", err)
		}
		used(t, cl)
	})
}

func TestPromptSeesContext(t *testing.T) {
	// The provider refuses to reuse a session that is not at privileged
	// exec; Prompt must report the context prompt as it is.
	synthetic(t, [][]transcript.Event{
		cmd("config terminal", "", "idf02(config)#"),
		cmd("vlan 10", "", "idf02(vlan-10)#"),
		{w("\n"), r("\r\nidf02(vlan-10)# ")},
	}, func(t *testing.T, ctx context.Context, cl *Client) {
		if _, err := cl.Send(ctx, ModeConfig, "vlan 10"); err != nil {
			t.Fatal(err)
		}
		got, err := cl.Prompt(ctx)
		if err != nil || got != "idf02(vlan-10)#" {
			t.Fatalf("Prompt = %q, %v; want %q", got, err, "idf02(vlan-10)#")
		}
		used(t, cl)
	})
}

func TestNeedsVLANDeleteConfirm(t *testing.T) {
	cases := map[string]struct {
		v    VLANConfig
		want bool
	}{
		"untagged ports":             {VLANConfig{ID: 3, Untagged: []string{"6", "7"}}, true},
		"tagged trunk only":          {VLANConfig{ID: 10, Tagged: []string{"Trk1"}}, false},
		"tagged ports only":          {VLANConfig{ID: 15, Tagged: []string{"24", "25"}}, false},
		"no members":                 {VLANConfig{ID: 1}, false},
		"untagged with tagged mixed": {VLANConfig{ID: 20, Tagged: []string{"Trk2"}, Untagged: []string{"12"}}, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := NeedsVLANDeleteConfirm(tc.v); got != tc.want {
				t.Fatalf("NeedsVLANDeleteConfirm(%+v) = %v, want %v", tc.v, got, tc.want)
			}
		})
	}
}

func TestOpenSetsTerminalWidthWhenRecorded(t *testing.T) {
	// A recording made after cmd/collect started setting the width: the
	// width command follows "no page", before any command.
	synthetic(t, [][]transcript.Event{
		cmd(TerminalWidthCommand(), "", "idf02#"),
		cmd("show time", "Mon Nov 30 12:00:00 2026\r\n", "idf02#"),
	}, func(t *testing.T, ctx context.Context, cl *Client) {
		if !cl.opts.setWidth {
			t.Fatal("a recording with the width command must replay it")
		}
		if _, err := cl.Show(ctx, "show time"); err != nil {
			t.Fatalf("Show after Open: %v", err)
		}
		used(t, cl)
	})
}

func TestOpenFailsWhenTerminalWidthRejected(t *testing.T) {
	tr := loginPrefix(t)
	tr.Events = append(tr.Events, cmd(TerminalWidthCommand(), "Invalid input: width\r\n", "idf02#")...)
	cl := newReplay(tr, transcript.AsRecorded, t.Name())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := cl.Open(ctx)
	if err == nil || !strings.Contains(err.Error(), "setting terminal width") {
		t.Fatalf("Open = %v, want a terminal width error", err)
	}
}

func TestOpenWithoutLegend(t *testing.T) {
	// Should a switch skip the legend and print its prompt straight away,
	// Open probes for a fresh prompt instead of waiting for the legend.
	tr := &transcript.Transcript{Events: []transcript.Event{
		r("idf02# "),
		w("\n"), r("\r\nidf02# "),
		w("no page\n"), r("no page\r\nidf02# "),
		w(TerminalWidthCommand() + "\n"), r(TerminalWidthCommand() + "\r\nidf02# "),
	}}
	cl := newReplay(tr, transcript.Bytewise, t.Name())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := cl.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	used(t, cl)
}

func TestOldFixtureSkipsTerminalWidth(t *testing.T) {
	cl, err := NewFromFixture(fixturePath, transcript.AsRecorded)
	if err != nil {
		t.Fatal(err)
	}
	if cl.opts.setWidth {
		t.Fatal("the idf02 recording predates the width command and must not replay it")
	}
}

// The logout questions, as core0 asks them.
const (
	askLogout = "Do you want to log out (y/n)? "
	askSave   = "Do you want to save the current configuration (y/n)? "
)

func TestCloseLogsOutWithoutSaving(t *testing.T) {
	// Unsaved changes: the switch confirms the logout, then asks to save.
	// The answers are single keys, and the save is declined.
	synthetic(t, [][]transcript.Event{{
		w("logout\n"), r("logout\r\n" + askLogout),
		w("y"), r("y\r\n" + askSave),
		w("n"),
	}}, func(t *testing.T, ctx context.Context, cl *Client) {
		if err := cl.Close(ctx); err != nil {
			t.Fatalf("Close: %v", err)
		}
		used(t, cl)
	})
}

func TestCloseLogsOutSaved(t *testing.T) {
	// Nothing unsaved: only the logout is confirmed.
	synthetic(t, [][]transcript.Event{{
		w("logout\n"), r("logout\r\n" + askLogout),
		w("y"),
	}}, func(t *testing.T, ctx context.Context, cl *Client) {
		if err := cl.Close(ctx); err != nil {
			t.Fatalf("Close: %v", err)
		}
		used(t, cl)
	})
}

func TestCloseLeavesConfigurationFirst(t *testing.T) {
	// A session closed in configuration mode returns to privileged exec
	// before logging out.
	synthetic(t, [][]transcript.Event{
		cmd("config terminal", "", "idf02(config)#"),
		cmd("vlan 10", "", "idf02(vlan-10)#"),
		cmd("end", "", "idf02#"),
		{
			w("logout\n"), r("logout\r\n" + askLogout),
			w("y"), r("y\r\n" + askSave),
			w("n"),
		},
	}, func(t *testing.T, ctx context.Context, cl *Client) {
		if _, err := cl.Send(ctx, ModeConfig, "vlan 10"); err != nil {
			t.Fatal(err)
		}
		if err := cl.Close(ctx); err != nil {
			t.Fatalf("Close: %v", err)
		}
		used(t, cl)
	})
}

func TestCloseFollowsRecording(t *testing.T) {
	// idf02 was recorded before the logout was known and closes with
	// exit; core0 logs out.
	for _, fx := range replayFixtures {
		cl, err := NewFromFixture(fx.path, transcript.AsRecorded)
		if err != nil {
			t.Fatal(err)
		}
		if cl.opts.exitOnClose != fx.converted {
			t.Errorf("%s: exitOnClose = %v, want %v", fx.name, cl.opts.exitOnClose, fx.converted)
		}
	}
}

func TestSave(t *testing.T) {
	synthetic(t, [][]transcript.Event{
		cmd("write memory", "", "idf02#"),
	}, func(t *testing.T, ctx context.Context, cl *Client) {
		if err := cl.Save(ctx); err != nil {
			t.Fatalf("Save: %v", err)
		}
		used(t, cl)
	})
}
