// Package client drives the CLI of switches running HP AOS-S through a
// bowden session.
//
// It is the one place the provider and the fixture collector open,
// drive and close sessions, and it replays recorded sessions
// (transcripts) in tests without a switch.
package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/the-maldridge/bowden"
	"github.com/the-maldridge/bowden/channel"
	"github.com/the-maldridge/bowden/transcript"
	"github.com/the-maldridge/bowden/transport"
	bexec "github.com/the-maldridge/bowden/transport/exec"
	bserial "github.com/the-maldridge/bowden/transport/serial"
	bssh "github.com/the-maldridge/bowden/transport/ssh"
)

// Transports Config.Transport accepts.
const (
	// TransportSSH is the built-in SSH client (the default). It
	// authenticates at the protocol layer and checks the switch's host
	// key against Config.KnownHosts.
	TransportSSH = "ssh"
	// TransportExec runs the system ssh binary, so it uses the caller's
	// ~/.ssh/config, keys and known_hosts. A program that uses it with a
	// password must call exec.AskpassMain first thing in main.
	TransportExec = "exec"
	// TransportSerial is the switch's serial console, at
	// Config.SerialDevice. There is no login at the transport: the
	// session logs in itself, as the console asks (see consoleOnOpen).
	TransportSerial = "serial"
)

// DefaultBaud is the console speed of AOS-S switches out of the box,
// 9600 8N1, at which core0's console answers.
const DefaultBaud = 9600

// Config holds everything needed to open a session to a switch.
type Config struct {
	// Host is the switch address.
	Host string
	// Port defaults to 22 when zero.
	Port int
	// Username and Password log in.
	Username string
	Password string
	// Transport is TransportSSH (the default), TransportExec or
	// TransportSerial.
	Transport string
	// SerialDevice is the console's serial port for TransportSerial,
	// best given as a stable /dev/serial/by-id/... name.
	SerialDevice string
	// Baud is the console speed; 0 means DefaultBaud. The line is
	// always 8N1 without flow control.
	Baud int
	// KnownHosts is the known_hosts file the SSH transport checks the
	// host key against. Empty means ~/.ssh/known_hosts. The exec
	// transport uses ssh's own setting unless this is set.
	KnownHosts string
	// Record, when set, receives a transcript of the session: every byte
	// in both directions, the password excepted (SSH authenticates
	// before the shell starts; on the console it is written as a
	// secret, which the transcript does not keep).
	Record io.Writer
	// RecordHeader is written at the top of the transcript.
	RecordHeader []transcript.Field
}

// Client is an open (or openable) session to a switch.
type Client struct {
	dial  func(context.Context) (transport.Conn, error)
	cfg   Config
	conn  transport.Conn
	rec   *transcript.Recorder
	rp    *transcript.Replayer
	s     *bowden.Session
	label string
}

// New builds an unopened client for a live switch.
func New(cfg Config) (*Client, error) {
	if cfg.Port == 0 {
		cfg.Port = 22
	}
	var d transport.Dialer
	switch cfg.Transport {
	case TransportSSH, "":
		kh := cfg.KnownHosts
		if kh == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, fmt.Errorf("aoss: finding known_hosts: %w", err)
			}
			kh = filepath.Join(home, ".ssh", "known_hosts")
		}
		d = bssh.Config{
			Addr:       net.JoinHostPort(strings.Trim(cfg.Host, "[]"), strconv.Itoa(cfg.Port)),
			User:       cfg.Username,
			Password:   cfg.Password,
			KnownHosts: kh,
		}
	case TransportSerial:
		if cfg.SerialDevice == "" {
			return nil, errors.New("aoss: the serial transport needs a serial device")
		}
		if cfg.Baud == 0 {
			cfg.Baud = DefaultBaud
		}
		// Exclusive (the default): one program at a time types on a
		// console. Not HangupOnClose: dropping DTR resets some
		// adapters, and the switch does not log out on it anyway.
		d = bserial.Config{Device: cfg.SerialDevice, Baud: cfg.Baud}
		return &Client{dial: d.Dial, cfg: cfg, label: cfg.SerialDevice}, nil
	case TransportExec:
		d = bexec.Config{
			Host:       cfg.Host,
			Port:       cfg.Port,
			User:       cfg.Username,
			Password:   cfg.Password,
			KnownHosts: cfg.KnownHosts,
		}
	default:
		return nil, fmt.Errorf("aoss: unknown transport %q (expected %q, %q or %q)", cfg.Transport, TransportSSH, TransportExec, TransportSerial)
	}
	return &Client{dial: d.Dial, cfg: cfg, label: cfg.Host}, nil
}

// NewFromFixture builds a client that replays the transcript at path
// instead of connecting to a switch. Chunking decides how recorded reads
// are delivered: tests run all three, so a session must not depend on
// how output happens to split. Done reports whether the replay was used
// up.
func NewFromFixture(path string, chunking transcript.Chunking) (*Client, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("aoss: reading fixture: %w", err)
	}
	defer f.Close()
	tr, err := transcript.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("aoss: reading fixture %s: %w", path, err)
	}
	return newReplay(tr, chunking, path), nil
}

func newReplay(tr *transcript.Transcript, chunking transcript.Chunking, label string) *Client {
	rp := transcript.NewReplayer(tr, transcript.ReplayOptions{Chunking: chunking})
	// A console recording logs in inside the session, so the replay
	// needs the transport and the username it typed (the password is a
	// secret write, matched whatever it is).
	cfg := Config{}
	cfg.Transport, _ = tr.Get("transport")
	cfg.Username, _ = tr.Get("username")
	return &Client{
		dial:  func(context.Context) (transport.Conn, error) { return rp, nil },
		cfg:   cfg,
		rp:    rp,
		label: label,
	}
}

// console reports whether the session runs over the serial console.
func (cl *Client) console() bool { return cl.cfg.Transport == TransportSerial }

// platform is the AOS-S platform for this client's transport.
func (cl *Client) platform() *bowden.Platform {
	if cl.console() {
		return consolePlatform(cl.cfg.Username, cl.cfg.Password)
	}
	return platform()
}

// Open connects, logs in and gets the session to a privileged exec
// prompt with paging and line wrapping off.
func (cl *Client) Open(ctx context.Context) error {
	conn, err := cl.dial(ctx)
	if err != nil {
		return fmt.Errorf("aoss: connecting to %s: %w", cl.label, err)
	}
	if cl.cfg.Record != nil {
		enc, err := transcript.NewEncoder(cl.cfg.Record, cl.cfg.RecordHeader)
		if err != nil {
			_ = conn.Close()
			return fmt.Errorf("aoss: starting the transcript: %w", err)
		}
		cl.rec = transcript.NewRecorder(conn, enc)
		conn = cl.rec
	}
	cl.conn = conn
	s, err := bowden.Open(ctx, conn, cl.platform(), bowden.Options{})
	if err != nil {
		return fmt.Errorf("aoss: opening session to %s: %w", cl.label, err)
	}
	cl.s = s
	return nil
}

// Close logs out and closes the connection.
func (cl *Client) Close(ctx context.Context) error {
	if cl.s == nil {
		if cl.conn != nil {
			return cl.conn.Close()
		}
		return nil
	}
	err := cl.s.Close(ctx)
	if cl.rec != nil {
		err = errors.Join(err, cl.rec.Err())
	}
	if err != nil {
		return fmt.Errorf("aoss: closing session: %w", err)
	}
	return nil
}

// Done reports whether a replayed session used up its recording: every
// recorded write was made and all recorded output read. It is nil for a
// live session.
func (cl *Client) Done() error {
	if cl.rp == nil {
		return nil
	}
	return cl.rp.Done()
}

// Note marks a section in the recording of a session, if it is being
// recorded.
func (cl *Client) Note(text string) {
	if cl.rec != nil {
		cl.rec.Note(text)
	}
}

// Send sends one command in mode and returns its output. A command the
// switch rejects (see failures) returns its output and a
// *bowden.RejectedError.
func (cl *Client) Send(ctx context.Context, mode, input string) (string, error) {
	if cl.s == nil {
		return "", errors.New("aoss: session is not open")
	}
	r, err := cl.s.Send(ctx, mode, input)
	out := ""
	if r != nil {
		out = r.Output
	}
	if err != nil {
		return out, fmt.Errorf("aoss: sending %q: %w", input, err)
	}
	return out, nil
}

// Show runs a show command in privileged exec and returns its output.
func (cl *Client) Show(ctx context.Context, command string) (string, error) {
	return cl.Send(ctx, ModePrivileged, command)
}

// Save writes the running config to the startup config ("write memory").
func (cl *Client) Save(ctx context.Context) error {
	_, err := cl.Send(ctx, ModePrivileged, "write memory")
	return err
}

// Enter moves the session to mode.
func (cl *Client) Enter(ctx context.Context, mode string) error {
	if cl.s == nil {
		return errors.New("aoss: session is not open")
	}
	if err := cl.s.Enter(ctx, mode); err != nil {
		return fmt.Errorf("aoss: entering %s: %w", mode, err)
	}
	return nil
}

// newline is what ends a line: the console takes "\r", SSH "\n".
func (cl *Client) newline() string {
	if cl.console() {
		return consoleNewline
	}
	return "\n"
}

// Prompt sends an empty line and returns the prompt that answers it,
// without trailing spaces. The provider checks it before reusing an
// idle session. A line that is not a known prompt is an error.
func (cl *Client) Prompt(ctx context.Context) (string, error) {
	if cl.s == nil {
		return "", errors.New("aoss: session is not open")
	}
	cl.s.Channel().Discard()
	if err := cl.s.Channel().Write(ctx, []byte(cl.newline())); err != nil {
		return "", fmt.Errorf("aoss: probing: %w", err)
	}
	r, err := cl.s.WaitPrompt(ctx)
	if err != nil {
		return "", fmt.Errorf("aoss: probing: %w", err)
	}
	return r.Prompt, nil
}

// SendConfig sends configuration in configuration mode and returns to
// privileged exec. It is the unit of every resource change.
//
// input may span lines: AOS-S takes configuration one line at a time and
// prints a prompt after each, so each line is sent on its own, without
// the indentation running-config uses. A line that enters a context
// ("vlan 10") stays in configuration mode, whose prompt covers every
// context.
//
// Returning to privileged exec is best effort: the change has been
// applied by then and must not be reported as failed. A session left elsewhere fails the provider's probe and is
// replaced.
func (cl *Client) SendConfig(ctx context.Context, input string) error {
	if cl.s == nil {
		return errors.New("aoss: session is not open")
	}
	var lines []string
	for _, line := range strings.Split(input, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return errors.New("aoss: sending config: empty input")
	}
	_, err := cl.s.SendLines(ctx, ModeConfig, lines)
	if err != nil {
		return fmt.Errorf("aoss: sending config: %w", err)
	}
	_ = cl.s.Enter(ctx, ModePrivileged)
	return nil
}

// RemoveVLAN deletes a VLAN and returns to privileged exec.
//
// "no vlan <id>" asks for confirmation when deleting the VLAN would move
// a port to the default VLAN (the VLAN is a port's only untagged home):
// it prints "The following ports will be moved to the default VLAN: ..."
// and waits at "[y/n]". confirm says the question may come (see
// NeedsVLANDeleteConfirm); it is then answered once, if it is asked, and
// the command is done at the next prompt either way.
//
// The answer is "Y" and a return (the line's newline). AOS-S's (y/n) questions take a single
// key and ignore a bare return (seen at logout on core0), so the return
// is harmless.
//
// When confirm is set, a rejection in the output is not an error: the
// caller re-reads the running config and that decides whether the VLAN
// is gone. Returning to privileged exec is
// best effort, as in SendConfig.
func (cl *Client) RemoveVLAN(ctx context.Context, id int, confirm bool) error {
	if cl.s == nil {
		return errors.New("aoss: session is not open")
	}
	cmd := fmt.Sprintf("no vlan %d", id)
	var err error
	if confirm {
		_, err = cl.s.Dialog(ctx, ModeConfig, cmd, channel.Step{
			Name: "confirm",
			When: channel.Contains(`(?i)\[y/n\]`),
			Send: "Y" + cl.newline(),
			Raw:  true,
			Once: true,
		})
		var rej *bowden.RejectedError
		if errors.As(err, &rej) {
			err = nil
		}
	} else {
		_, err = cl.s.Send(ctx, ModeConfig, cmd)
	}
	if err != nil {
		return fmt.Errorf("aoss: removing vlan %d: %w", id, err)
	}
	_ = cl.s.Enter(ctx, ModePrivileged)
	return nil
}
