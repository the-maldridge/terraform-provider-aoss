package client

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/the-maldridge/bowden/transcript"
)

// Console sessions. The bytes marked RECORDED were read from core0's
// console (YA.16.11.0026, 9600 8N1) through this package, as user
// "admin": a login from a logged-out console (whose first Enter went
// unanswered), "enable" at a console left at "core0>", Ctrl-C at
// "Username:", and "logout". They are regrouped into one read per
// write, with the usernames changed to "manager". The rest (a pager, a
// session left in a context, a refused password, the save question)
// is SYNTHETIC, written in the same style.

// Screen control core0 wraps around every console line.
const (
	// cPrompt draws a prompt line at the bottom of the screen.
	cPrompt = "\x1b[1;24r\x1b[24;1H\x1b[24;1H\x1b[2K\x1b[24;1H\x1b[?25h\x1b[24;1H\x1b[24;1H"
	// cAfter parks the cursor after a prompt.
	cAfter = " \x1b[24;1H\x1b[24;8H\x1b[24;1H\x1b[?25h\x1b[24;8H"
	// cScroll scrolls the screen up a line after a command.
	cScroll = "\x1b[1;0H\x1b[1M\x1b[24;1H\x1b[1L\x1b[24;8H\x1b[24;1H\x1b[2K\x1b[24;1H\x1b[?25h\x1b[24;1H\x1b[1;24r\x1b[24;1H"
)

// RECORDED: what a logged-out console sends when Enter is pressed and
// heard: the speed it sensed, the banner, and the login questions.
const (
	recordedBanner = "\x00\x02\x17\x03\r\n\r\nConnected at 9600 baud\r\n\r\n\x1b[2J\x1b[?7h\x1b[1;23r\x1b[?6l\x1b[1;1H\x1b[?25l\x1b[1;1H" +
		"HP J9773A 2530-24G-PoEP Switch\r\nSoftware revision YA.16.11.0026\r\n\r\n (C) Copyright 2025 Hewlett Packard Enterprise Development LP\r\n\r\n" +
		"                      RESTRICTED RIGHTS LEGEND\r\n Confidential computer software. Valid license from Hewlett Packard Enterprise\r\n" +
		" Development LP required for possession, use or copying. Consistent with FAR\r\n 12.211 and 12.212, Commercial Computer Software, Computer Software\r\n" +
		" Documentation, and Technical Data for Commercial Items are licensed to the\r\n U.S. Government under vendor's standard commercial license.\r\n\r\n" +
		"We'd like to keep you up to date about:\r\n  * Software feature updates\r\n  * New product announcements\r\n  * Special events\r\n" +
		"Please register your products now at:  www.hpe.com/networking/register\r\n\r\n\x1b[1;19r\x1b[1;1H\x1b[1;24r\x1b[19;1H\x1b[24;1HUsername:"
	// recordedUsername is the echo of "manager" at "Username:", drawn
	// a character at a time, and the password question.
	recordedUsername = " \x1b[?25h\x1b[24;1H\x1b[?25h\x1b[24;11H\x1b[24;11H\x1b[?25h\x1b[24;11H" +
		"\x1b[24;11Hm\x1b[?25h\x1b[24;12H\x1b[24;12Ha\x1b[?25h\x1b[24;13H\x1b[24;13Hn\x1b[?25h\x1b[24;14H\x1b[24;14Ha\x1b[?25h\x1b[24;15H" +
		"\x1b[24;15Hg\x1b[?25h\x1b[24;16H\x1b[24;16He\x1b[?25h\x1b[24;17H\x1b[24;17Hr\x1b[?25h\x1b[24;18H" +
		"\x1b[1;1H\x1b[?25l\x1b[24;18H\x1b[24;1H\r\n\x1b[?25h\x1b[24;18H\x1b[1;24r\x1b[24;1H\x1b[24;1HPassword: \x1b[?25h\x1b[24;1H\x1b[?25h\x1b[24;11H"
	// recordedLoggedIn follows the password at login.
	recordedLoggedIn = "\x1b[1;1H\x1b[?25l\x1b[24;11H\x1b[24;1H\r\n\x1b[?25h\x1b[24;11H\x1b[1;24r\x1b[24;1H\x1b[?6l\x1b[1;24r\x1b[?7h\x1b[2J" +
		"\x1b[1;1H\x1b[1920;1920H\x1b[6n\x1b[1;1HYour previous successful login (as manager) was on 2026-12-15 00:16:26     \r\n from the console\r\n" +
		cPrompt + "core0#" + cAfter
)

// cprompt is a prompt as the console draws it.
func cprompt(p string) string { return cPrompt + p + cAfter }

// ccmd is a console command typed at "core0#": written with "\r",
// echoed, answered with out, and ended with prompt.
func ccmd(line, out, prompt string) []transcript.Event {
	return ccmdAt("core0#", line, out, prompt)
}

// ccmdAt is ccmd typed at the prompt at, whose length places the echo.
func ccmdAt(at, line, out, prompt string) []transcript.Event {
	if out != "" {
		out = "\r\n" + out
	}
	col := fmt.Sprintf("\x1b[24;%dH", len(at)+2)
	return []transcript.Event{w(line + "\r"), r(col + line + col + "\x1b[?25h" + cScroll + out + cprompt(prompt))}
}

// cprobe is an empty line answered by prompt (RECORDED for "core0>").
func cprobe(prompt string) []transcript.Event {
	return []transcript.Event{w("\r"), r(cScroll + cprompt(prompt))}
}

// consoleEnableEvents runs enable at "core0>" and answers its questions,
// landing at "core0#" (RECORDED).
func consoleEnableEvents() []transcript.Event {
	return []transcript.Event{
		w("enable\r"),
		r("\x1b[24;8Henable\x1b[24;8H\x1b[?25h\x1b[24;14H" + cScroll + "\x1b[1;24r\x1b[24;1H\x1b[24;1HUsername:"),
		w("manager\r"),
		r(recordedUsername),
		{Kind: transcript.Write, Secret: true},
		r("\x1b[1;1H\x1b[?25l\x1b[24;11H\x1b[24;1H\r\n\x1b[?25h\x1b[24;11H\x1b[1;24r\x1b[24;1H" +
			"Your previous successful login (as manager) was on 2026-12-15 00:13:55     \r\n from the console\r\n" + cprompt("core0#")),
	}
}

// operatorConsole is a console someone left logged in at operator
// level: Enter redraws the prompt (RECORDED).
func operatorConsole() []transcript.Event {
	return []transcript.Event{w("\r"), r(cScroll + cprompt("core0>"))}
}

// consoleSettle is the pager and the terminal width off, at "core0#".
func consoleSettle() []transcript.Event {
	return join(ccmd("no page", "", "core0#"), ccmd(TerminalWidthCommand(), "", "core0#"))
}

// consoleLogout is "logout" and its confirmation (RECORDED).
func consoleLogout() []transcript.Event {
	return []transcript.Event{
		w("logout\r"),
		r("\x1b[24;8Hlogout\x1b[24;8H\x1b[?25h\x1b[24;14H" + cScroll + "\x1b[1;24r\x1b[24;1H\x1b[24;1H\x1b[2K\x1b[24;1H\x1b[?25h\x1b[24;1H\x1b[24;1HDo you want to log out (y/n)? \x1b[24;1H\x1b[24;31H\x1b[24;1H\x1b[?25h\x1b[24;31H"),
		w("y"),
		r("y\x1b[2J\x1b[?7h\x1b[1;24r\x1b[?6l\x1b[24;1H\x1b[?25h\x1b[24;1H\x1b[?6l\x1b[1;0r\x1b[?7h\x1b[2J\x1b[24;1H\x1b[1;1H\x1b[2K\x1b[24;1H"),
	}
}

func join(evs ...[]transcript.Event) []transcript.Event {
	var out []transcript.Event
	for _, e := range evs {
		out = append(out, e...)
	}
	return out
}

// consoleReplay opens a console replay of events under every chunking
// and runs f, or, with wantErr, checks Open fails with it.
func consoleReplay(t *testing.T, events []transcript.Event, wantErr string, f func(t *testing.T, ctx context.Context, cl *Client)) {
	t.Helper()
	for _, ch := range chunkings {
		t.Run(ch.name, func(t *testing.T) {
			tr := &transcript.Transcript{
				Header: []transcript.Field{{Key: "transport", Value: TransportSerial}, {Key: "username", Value: "manager"}},
				Events: events,
			}
			cl := newReplay(tr, ch.c, t.Name())
			cl.cfg.Password = "secret"
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := cl.Open(ctx)
			if wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), wantErr) {
					t.Fatalf("Open: %v, want an error containing %q", err, wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			f(t, ctx, cl)
		})
	}
}

// closeUsed logs out and checks the whole recording was used.
func closeUsed(t *testing.T, ctx context.Context, cl *Client) {
	t.Helper()
	if err := cl.Close(ctx); err != nil {
		t.Fatal(err)
	}
	used(t, cl)
}

// A console left at operator level: enable asks for the username and
// password.
func TestConsoleOperatorLogin(t *testing.T) {
	events := join(
		operatorConsole(),
		cprobe("core0>"),
		consoleEnableEvents(),
		cprobe("core0#"),
		consoleSettle(),
		ccmd("show version", "Image stamp:    /ws/swbuildm\r\n                YA.16.11.0026\r\n", "core0#"),
		cprobe("core0#"),
		consoleLogout(),
	)
	consoleReplay(t, events, "", func(t *testing.T, ctx context.Context, cl *Client) {
		out, err := cl.Show(ctx, "show version")
		if err != nil || !strings.Contains(out, "YA.16.11.0026") {
			t.Fatalf("Show = %q, %v", out, err)
		}
		p, err := cl.Prompt(ctx)
		if err != nil || p != "core0#" {
			t.Fatalf("Prompt = %q, %v", p, err)
		}
		closeUsed(t, ctx, cl)
	})
}

// A logged-out console ignored the first Enter after a logout, then
// answered the next with the banner and the login questions, landing
// at "core0#" (RECORDED).
func TestConsoleLogin(t *testing.T) {
	events := join(
		[]transcript.Event{
			w("\r"),
			w("\r"),
			r(recordedBanner),
			w("manager\r"),
			r(recordedUsername),
			{Kind: transcript.Write, Secret: true},
			r(recordedLoggedIn),
		},
		cprobe("core0#"),
		consoleSettle(),
		consoleLogout(),
	)
	consoleReplay(t, events, "", func(t *testing.T, ctx context.Context, cl *Client) { closeUsed(t, ctx, cl) })
}

// A console that never answers fails after a few presses of Enter
// instead of waiting forever: Terraform's requests have no deadline.
func TestConsoleSilent(t *testing.T) {
	var events []transcript.Event
	for range consoleWakeAttempts {
		events = append(events, w("\r"))
	}
	consoleReplay(t, events, "no answer to 5 presses of Enter", nil)
}

// TestMain shortens the wait for a console to answer Enter: a replay
// answers at once, and the console recordings start with an Enter the
// switch ignored, which would otherwise cost each replay two seconds.
func TestMain(m *testing.M) {
	consoleWakeWait = 50 * time.Millisecond
	os.Exit(m.Run())
}

// A console left logged in, in a VLAN context: no login, and "end"
// back to privileged exec.
func TestConsoleLeftInContext(t *testing.T) {
	events := join(
		[]transcript.Event{w("\r"), r(cScroll + cprompt("core0(vlan-10)#"))},
		cprobe("core0(vlan-10)#"),
		ccmdAt("core0(vlan-10)#", "end", "", "core0#"),
		consoleSettle(),
		consoleLogout(),
	)
	consoleReplay(t, events, "", func(t *testing.T, ctx context.Context, cl *Client) { closeUsed(t, ctx, cl) })
}

// A console left at a pager: Ctrl-C quits it.
func TestConsoleLeftAtPager(t *testing.T) {
	events := join(
		[]transcript.Event{
			w("\r"),
			r("\x1b[24;1H-- MORE --, next page: Space, next line: Enter, quit: Control-C"),
			w("\x03"),
			r("\x1b[24;1H\x1b[2K" + cprompt("core0#")),
		},
		cprobe("core0#"),
		consoleSettle(),
		consoleLogout(),
	)
	consoleReplay(t, events, "", func(t *testing.T, ctx context.Context, cl *Client) { closeUsed(t, ctx, cl) })
}

// enable answering with the operator prompt (RECORDED, after Ctrl-C at
// "Username:") means it refused: Open fails instead of carrying on at
// operator level.
func TestConsoleEnableRefused(t *testing.T) {
	events := join(
		operatorConsole(),
		cprobe("core0>"),
		consoleEnableEvents()[:5],
		[]transcript.Event{r("\x1b[1;1H\x1b[?25l\x1b[24;11H\x1b[24;1H\r\n\x1b[?25h\x1b[24;11HUnable to verify password\r\n" + cprompt("core0>"))},
		cprobe("core0>"),
	)
	consoleReplay(t, events, "enable refused the username and password", nil)
}

// A question asked again means the answer was refused; it must fail
// rather than answer again or wait for a prompt.
func TestConsoleLoginRefused(t *testing.T) {
	events := []transcript.Event{
		w("\r"),
		r(recordedBanner),
		w("manager\r"),
		r(recordedUsername),
		{Kind: transcript.Write, Secret: true},
		r("\r\nInvalid password\r\n\x1b[24;1HUsername: "),
	}
	consoleReplay(t, events, "the username and password were refused", nil)
}

// With unsaved changes, logout asks whether to save after the
// confirmation; the answer is no, since saving is save_config's job.
func TestConsoleLogoutUnsaved(t *testing.T) {
	logout := consoleLogout()
	events := join(
		[]transcript.Event{w("\r"), r(cScroll + cprompt("core0#"))},
		cprobe("core0#"),
		consoleSettle(),
		logout[:3],
		[]transcript.Event{
			r("y\x1b[24;1H\x1b[2KDo you want to save the current configuration (y/n)? "),
			w("n"),
		},
	)
	consoleReplay(t, events, "", func(t *testing.T, ctx context.Context, cl *Client) { closeUsed(t, ctx, cl) })
}

// The operator prompt is a mode of the console platform only, and no
// console question or privileged prompt passes for it.
func TestConsolePrompts(t *testing.T) {
	tests := []struct {
		line string
		want string // the mode, "" for none
	}{
		{"core0>", ModeOperator},
		{"core0#", ModePrivileged},
		{"core0(vlan-10)#", ModeConfig},
		{"Username:", ""},
		{"Password:", ""},
		{"Do you want to log out (y/n)?", ""},
	}
	for _, tc := range tests {
		got := ""
		for _, m := range consolePlatform("u", "p").Modes {
			if fm := m.Prompt.FindStringIndex(tc.line); fm != nil && fm[0] == 0 && fm[1] == len(tc.line) {
				if got != "" {
					t.Errorf("%q matches %s and %s", tc.line, got, m.Name)
				}
				got = m.Name
			}
		}
		if got != tc.want {
			t.Errorf("%q is mode %q, want %q", tc.line, got, tc.want)
		}
	}
	for _, m := range platform().Modes {
		if m.Name == ModeOperator {
			t.Errorf("the SSH platform has %s; core0> must fail there", ModeOperator)
		}
	}
}
