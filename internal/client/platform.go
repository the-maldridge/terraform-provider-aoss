package client

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/the-maldridge/bowden"
	"github.com/the-maldridge/bowden/channel"
	"github.com/the-maldridge/bowden/term"
)

// Modes of an AOS-S session.
const (
	// ModePrivileged is privileged exec ("core0#"), where a login lands.
	ModePrivileged = "privileged_exec"
	// ModeConfig is configuration mode and every context under it:
	// "core0(config)#", "core0(vlan-1)#", "core0(eth-1)#".
	ModeConfig = "configuration"
	// ModeOperator is operator level ("core0>"). Only the console
	// platform knows it: core0's console logs in there without asking
	// anything, and "enable" goes on to privileged exec. There is no
	// transition into or out of it, so a session that ends up there
	// later still fails rather than carrying on.
	ModeOperator = "operator"
)

// Prompts, verified against core0's capture. A hostname cannot contain
// "(" or ")", so the privileged prompt leaves them out of its character
// class and cannot match a configuration prompt such as
// "core0(vlan-1)#". Both end in "#": "core0>" is operator level, which
// "exit" from privileged exec drops to (seen in core0's capture). The
// provider cannot work there, so it is no mode, and a session that ends
// up there fails instead of passing for privileged exec.
var (
	privilegedPrompt = regexp.MustCompile(`[\w.\-@/: ]{1,63}#`)
	configPrompt     = regexp.MustCompile(`[\w.\-@/: ]{1,63}\([\w.\-@/:]{1,63}\)#`)
	// operatorPrompt is "core0>", as core0's console shows it.
	operatorPrompt = regexp.MustCompile(`[\w.\-@/: ]{1,63}>`)
)

// failures are the substrings that mean the switch rejected a command.
var failures = []string{
	"Invalid input:",
	"Incomplete input:",
	"Ambiguous input:",
	"Module not present for port or invalid port",
	"too long. Allowed length is",
	// aaa authorization group refuses to overwrite a rule; without this
	// the rejection reads as success.
	"The sequence number",
}

// legend ends the restricted-rights notice AOS-S prints after a
// password login, before it shows a prompt.
const legend = "Press any key to continue"

// TerminalWidth is the width Open sets on live sessions, the switch's
// maximum. AOS-S ignores the width requested with the SSH pty and wraps
// output at 80 columns, breaking long running-config lines in two.
const TerminalWidth = 1920

// TerminalWidthCommand returns the command Open sends to set the
// terminal width.
func TerminalWidthCommand() string {
	return fmt.Sprintf("terminal width %d", TerminalWidth)
}

// platform describes AOS-S as cmd/collect recorded it on an HPE
// 2530-24G-PoEP running YA.16.11.0026.
//
// AOS-S draws its CLI on a 24-line scroll region with cursor
// addressing, so output goes through term.VTLines: stripping the escapes
// would glue the echo and the next prompt together.
func platform() *bowden.Platform {
	return &bowden.Platform{
		Name: "hp_aoss",
		Modes: []bowden.Mode{
			{Name: ModePrivileged, Prompt: privilegedPrompt},
			{Name: ModeConfig, Prompt: configPrompt},
		},
		Transitions: []bowden.Transition{
			{From: ModePrivileged, To: ModeConfig, Send: []string{"config terminal"}},
			{From: ModeConfig, To: ModePrivileged, Send: []string{"end"}},
		},
		Failures:   failures,
		Normalizer: term.VTLines,
		OnOpen:     onOpen,
		OnClose:    onClose,
	}
}

// onOpen gets past the login legend to the first prompt, then turns off
// the pager and line wrapping.
func onOpen(ctx context.Context, s *bowden.Session) error {
	ch := s.Channel()
	// The legend follows a password login. Should a switch skip it, its
	// first prompt arrives instead; a probe then reads a fresh one, so the
	// session knows its mode either way.
	m, err := ch.Expect(ctx, channel.Literal(legend), anyPrompt)
	if err != nil {
		return fmt.Errorf("waiting for the login legend: %w", err)
	}
	if m.Index == 0 {
		if err := ch.Write(ctx, []byte("\n")); err != nil {
			return err
		}
		if _, err := s.WaitPrompt(ctx); err != nil {
			return err
		}
	} else if _, err := s.Probe(ctx); err != nil {
		return err
	}
	return settle(ctx, s)
}

// settle takes a session at a known prompt to privileged exec, then
// turns off the pager and line wrapping.
func settle(ctx context.Context, s *bowden.Session) error {
	if err := s.Enter(ctx, ModePrivileged); err != nil {
		return err
	}
	// A "-- MORE --" stop would hold every later command hostage.
	if _, err := s.Send(ctx, ModePrivileged, "no page"); err != nil {
		return err
	}
	if _, err := s.Send(ctx, ModePrivileged, TerminalWidthCommand()); err != nil {
		return fmt.Errorf("setting terminal width: %w", err)
	}
	return nil
}

// anyPrompt matches a prompt of either mode.
var anyPrompt = channel.Prompt(regexp.MustCompile(privilegedPrompt.String() + "|" + configPrompt.String()))

// logoutWait bounds logging out, from "logout" to the switch hanging
// up. A logout normally takes well under a second; the wait only runs
// out if the switch asks something unexpected.
const logoutWait = 2 * time.Second

// Logout questions, as AOS-S YA.16.11 asks them. Both take a single key:
// the screen is cleared as soon as the last one is answered.
var (
	logoutQuestion = channel.Contains(`Do you want to log out \(y/n\)\?`)
	saveQuestion   = channel.Contains(`Do you want to save the current configuration \(y/n\)\?`)
)

// onClose logs out and reads until the switch hangs up, so the session
// really ends on the switch and a replay ends where its recording does.
//
// "logout" asks to confirm, then, with unsaved changes, whether to save
// them. The answers are "y" and "n": the provider saves only when its
// save_config asks it to, with an explicit "write memory", so a logout
// never saves. The questions take a single key and ignore a bare return
// (checked on core0), so the keys are sent alone. Each question is
// answered once.
//
// "exit" is no logout: from privileged exec it drops to operator level
// ("core0>").
//
// The connection is closed after logoutWait whatever happened, so a
// failed logout never fails Close.
func onClose(ctx context.Context, s *bowden.Session) error {
	return logout(ctx, s, "\n", 0)
}

// logout sends "logout" and answers its questions, as onClose describes.
// It returns when the switch hangs up or logoutWait runs out, or, when
// quiet is set, once the logout is confirmed and quiet passes without
// another question: a console line stays up after a logout, and all
// the switch sends is a cleared screen.
func logout(ctx context.Context, s *bowden.Session, newline string, quiet time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, logoutWait)
	defer cancel()
	ch := s.Channel()
	if s.Mode() != ModePrivileged {
		// Best effort: logout is only known to work from privileged exec
		// (and operator level, on the console).
		_ = s.Enter(ctx, ModePrivileged)
	}
	if err := ch.Write(ctx, []byte("logout"+newline)); err != nil {
		return err
	}
	answered := [2]bool{}
	for {
		wait := ctx
		if quiet > 0 && answered[0] {
			if answered[1] {
				return nil
			}
			var cancel context.CancelFunc
			wait, cancel = context.WithTimeout(ctx, quiet)
			defer cancel()
		}
		m, err := ch.Expect(wait, logoutQuestion, saveQuestion)
		if err != nil {
			// The switch hung up (io.ErrUnexpectedEOF: no question was
			// pending), or the wait ran out. Either way Close closes.
			return nil
		}
		if answered[m.Index] {
			continue
		}
		answered[m.Index] = true
		key := "y"
		if m.Index == 1 {
			key = "n"
		}
		if err := ch.Write(ctx, []byte(key)); err != nil {
			return err
		}
	}
}

// consoleNewline ends a line on the serial console, as a terminal's
// Enter key does. core0's console answers it; the SSH session takes
// "\n".
const consoleNewline = "\r"

// consoleOpenTimeout bounds logging in on the console. Terraform's
// requests carry no deadline, so without one a console that never
// answers would hang the run.
const consoleOpenTimeout = time.Minute

// consoleWakeAttempts is how many times Enter is pressed on a silent
// console, consoleWakeWait apart. After a logout core0's console senses
// the line speed again, and was seen to ignore the first Enter
// entirely, answering the next with "Connected at 9600 baud".
const consoleWakeAttempts = 5

// consoleWakeWait is how long to wait for a console to answer Enter. A
// variable so tests can shorten it.
var consoleWakeWait = 2 * time.Second

// consoleLogoutQuiet is how long a console logout waits, after "y",
// for the save question that unsaved changes bring. At 9600 baud the
// question takes well under a tenth of a second.
const consoleLogoutQuiet = time.Second

// Console texts, recorded on core0's console (YA.16.11.0026, 9600 8N1).
// A logged-out console answers Enter with "Connected at 9600 baud", the
// copyright banner and "Username: ", then "Password: ". A blank
// username logs in at operator level ("core0>"), where "enable" asks
// the same two questions. With Ctrl-C at "Username:" it answers
// "Unable to verify password" and stays at "core0>".
var (
	consoleUsername = channel.Prompt(regexp.MustCompile(`Username:`))
	consolePassword = channel.Prompt(regexp.MustCompile(`Password:`))
	// consoleMore is the pager of a session someone left mid-output,
	// which Ctrl-C quits.
	consoleMore = channel.Contains(`-- MORE --`)
	// consoleAnyPrompt matches a prompt of any console mode.
	consoleAnyPrompt = channel.Prompt(regexp.MustCompile(privilegedPrompt.String() + "|" + configPrompt.String() + "|" + operatorPrompt.String()))
)

// consolePlatform is platform for the serial console, where the session
// logs in itself with username and password and may land at operator
// level.
func consolePlatform(username, password string) *bowden.Platform {
	p := platform()
	p.Modes = append(p.Modes, bowden.Mode{Name: ModeOperator, Prompt: operatorPrompt})
	p.Newline = consoleNewline
	p.OnOpen = consoleOnOpen(username, password)
	p.OnClose = func(ctx context.Context, s *bowden.Session) error {
		return logout(ctx, s, consoleNewline, consoleLogoutQuiet)
	}
	return p
}

// consoleOnOpen logs in on the console. A console is a line that stays
// up between sessions, so it may show anything: nothing at all until a
// key is pressed, the login legend, a username or password question, or
// the prompt of a session someone left logged in (possibly in a VLAN or
// interface context, or at a pager). It presses Enter, answers what it
// is asked, probes the prompt so the session knows its mode, enables
// from operator level, and then goes on as onOpen does over SSH.
func consoleOnOpen(username, password string) func(context.Context, *bowden.Session) error {
	return func(ctx context.Context, s *bowden.Session) error {
		ctx, cancel := context.WithTimeout(ctx, consoleOpenTimeout)
		defer cancel()
		ch := s.Channel()
		if err := consoleWake(ctx, ch); err != nil {
			return err
		}
		if err := consoleAnswer(ctx, ch, username, password, true); err != nil {
			return fmt.Errorf("logging in on the console: %w", err)
		}
		if _, err := s.Probe(ctx); err != nil {
			return fmt.Errorf("reading the console prompt: %w", err)
		}
		if s.Mode() == ModeOperator {
			if err := consoleEnable(ctx, s, username, password); err != nil {
				return err
			}
		}
		return settle(ctx, s)
	}
}

// consoleWake presses Enter until the console sends something, at most
// consoleWakeAttempts times. It presses again only while the console is
// silent: once it has said anything, another Enter could answer a
// question meant for the login.
func consoleWake(ctx context.Context, ch *channel.Channel) error {
	for range consoleWakeAttempts {
		if err := ch.Write(ctx, []byte(consoleNewline)); err != nil {
			return fmt.Errorf("waking the console: %w", err)
		}
		deadline := time.Now().Add(consoleWakeWait)
		for time.Now().Before(deadline) {
			if ch.Buffered() != "" || ch.Err() != nil {
				return nil
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("waking the console: %w", ctx.Err())
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	return fmt.Errorf("waking the console: no answer to %d presses of Enter; check the cable, the port and serial_baud", consoleWakeAttempts)
}

// consoleEnable runs "enable" at operator level and answers its
// username and password questions.
func consoleEnable(ctx context.Context, s *bowden.Session, username, password string) error {
	ch := s.Channel()
	if err := ch.SendLine(ctx, "enable"); err != nil {
		return fmt.Errorf("enabling on the console: %w", err)
	}
	if err := consoleAnswer(ctx, ch, username, password, false); err != nil {
		return fmt.Errorf("enabling on the console: %w", err)
	}
	if _, err := s.Probe(ctx); err != nil {
		return fmt.Errorf("enabling on the console: %w", err)
	}
	if s.Mode() != ModePrivileged {
		return errors.New("enabling on the console: enable refused the username and password")
	}
	return nil
}

// consoleAnswer reads to the next prompt, answering the console's
// questions on the way: the username and password, each once (asked
// again, the switch refused them), and, at login, the legend and a
// pager someone left. The prompt it reads is consumed; the caller
// probes for a fresh one.
func consoleAnswer(ctx context.Context, ch *channel.Channel, username, password string, login bool) error {
	matchers := []channel.Matcher{consoleAnyPrompt, consoleUsername, consolePassword}
	if login {
		matchers = append(matchers, channel.Literal(legend), consoleMore)
	}
	asked := [2]bool{}
	for {
		m, err := ch.Expect(ctx, matchers...)
		if err != nil {
			return err
		}
		switch m.Index {
		case 0:
			return nil
		case 1, 2:
			if asked[m.Index-1] {
				return fmt.Errorf("the switch asked for the %s again: the username and password were refused (%s)",
					strings.ToLower(strings.TrimSuffix(strings.TrimSpace(m.Text), ":")), strings.TrimSpace(m.Before))
			}
			asked[m.Index-1] = true
			if m.Index == 1 {
				// Written raw: how the console redraws the echo of an
				// answer is not recorded, and the next question or
				// prompt is what matters.
				err = ch.Write(ctx, []byte(username+consoleNewline))
			} else {
				err = ch.WriteSecret(ctx, []byte(password+consoleNewline))
			}
		case 3:
			// Any key dismisses the legend.
			err = ch.Write(ctx, []byte(consoleNewline))
		case 4:
			// Quit the pager rather than page through the rest.
			err = ch.Write(ctx, []byte("\x03"))
		}
		if err != nil {
			return err
		}
	}
}
