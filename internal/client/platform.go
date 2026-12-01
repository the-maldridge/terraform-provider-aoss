package client

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/the-maldridge/bowden"
	"github.com/the-maldridge/bowden/channel"
	"github.com/the-maldridge/bowden/term"
)

// Modes of an AOS-S session.
const (
	// ModePrivileged is privileged exec ("idf02#"), where a login lands.
	ModePrivileged = "privileged_exec"
	// ModeConfig is configuration mode and every context under it:
	// "idf02(config)#", "idf02(vlan-1)#", "idf02(eth-1)#".
	ModeConfig = "configuration"
)

// Prompts, verified against both fixtures. A hostname cannot contain
// "(" or ")", so the privileged prompt leaves them out of its character
// class and cannot match a configuration prompt. (hp_aoss.yaml allowed
// them and relied on excluding "(config", which let "idf02(vlan-1)#"
// match both modes.) Both end in "#": "core0>" is operator level, which
// "exit" from privileged exec drops to (seen in core0's capture). The
// provider cannot work there, so it is no mode, and a session that ends
// up there fails instead of passing for privileged exec.
var (
	privilegedPrompt = regexp.MustCompile(`[\w.\-@/: ]{1,63}#`)
	configPrompt     = regexp.MustCompile(`[\w.\-@/: ]{1,63}\([\w.\-@/:]{1,63}\)#`)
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

// openOptions are the parts of the login a recording may predate.
type openOptions struct {
	// earlyReturn sends a return before reading anything, as libscrapli
	// did. Recordings converted from scrapligo traces start with it; a
	// live session must not, because if the legend is already shown the
	// return dismisses it, and the second return OnOpen sends would leave
	// an extra prompt behind.
	earlyReturn bool
	// setWidth sends TerminalWidthCommand. Recordings made before
	// cmd/collect sent it do not contain it.
	setWidth bool
	// exitOnClose closes with "exit" instead of logging out, as
	// recordings made before the logout was known do.
	exitOnClose bool
}

// platform describes AOS-S as cmd/collect recorded it on an HPE
// 2530-24G-PoEP running YA.16.11.0026.
//
// AOS-S draws its CLI on a 24-line scroll region with cursor
// addressing, so output goes through term.VTLines: stripping the escapes
// would glue the echo and the next prompt together.
func platform(o openOptions) *bowden.Platform {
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
		OnOpen:     func(ctx context.Context, s *bowden.Session) error { return onOpen(ctx, s, o) },
		OnClose:    func(ctx context.Context, s *bowden.Session) error { return onClose(ctx, s, o) },
	}
}

// onOpen gets past the login legend to the first prompt, then turns off
// the pager and line wrapping.
func onOpen(ctx context.Context, s *bowden.Session, o openOptions) error {
	ch := s.Channel()
	if o.earlyReturn {
		if err := ch.Write(ctx, []byte("\n")); err != nil {
			return err
		}
	}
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
	// A "-- MORE --" stop would hold every later command hostage.
	if _, err := s.Send(ctx, ModePrivileged, "no page"); err != nil {
		return err
	}
	if o.setWidth {
		if _, err := s.Send(ctx, ModePrivileged, TerminalWidthCommand()); err != nil {
			return fmt.Errorf("setting terminal width: %w", err)
		}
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
// ("core0>"). Recordings made before this close with it, and replay it.
//
// The connection is closed after logoutWait whatever happened, so a
// failed logout never fails Close.
func onClose(ctx context.Context, s *bowden.Session, o openOptions) error {
	ctx, cancel := context.WithTimeout(ctx, logoutWait)
	defer cancel()
	ch := s.Channel()
	if o.exitOnClose {
		if err := ch.Write(ctx, []byte("exit\n")); err != nil {
			return err
		}
		_, _ = ch.WaitClosed(ctx)
		return nil
	}
	if s.Mode() != ModePrivileged {
		// Best effort: logout is only known to work from privileged exec.
		_ = s.Enter(ctx, ModePrivileged)
	}
	if err := ch.Write(ctx, []byte("logout\n")); err != nil {
		return err
	}
	answered := [2]bool{}
	for {
		m, err := ch.Expect(ctx, logoutQuestion, saveQuestion)
		if err != nil {
			// The switch hung up (io.ErrUnexpectedEOF: no question was
			// pending), or logoutWait ran out. Either way Close closes.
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
