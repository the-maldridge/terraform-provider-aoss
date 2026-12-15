package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

// switchMu serializes all switch access. The device accepts only a small
// number of concurrent SSH sessions, and terraform runs resource
// operations in parallel, so at most one operation talks to the switch at
// a time. It also guards every provider instance's switchState.
var switchMu sync.Mutex

const (
	// defaultIdleTimeout is how long an SSH session stays open with
	// nothing to do before it is closed, unless the provider's
	// session_idle_timeout says otherwise. Terraform issues a run's resource
	// operations back to back, so a short window lets them share one login
	// without holding one of the switch's few SSH slots for long.
	defaultIdleTimeout = 5 * time.Second
	// probeTimeout bounds the liveness check made before an idle session
	// is reused.
	probeTimeout = 10 * time.Second
	// closeTimeout bounds closing a session. Closing uses its own context
	// because the request context may already be cancelled.
	closeTimeout = 10 * time.Second
)

// switchClient is the part of *client.Client the provider uses. It exists
// so tests can substitute a fake switch.
type switchClient interface {
	Show(ctx context.Context, command string) (string, error)
	SendConfig(ctx context.Context, input string) error
	RemoveVLAN(ctx context.Context, id int, confirm bool) error
	// Prompt returns the current prompt; used to check an idle session is
	// alive and back in privileged exec before reusing it.
	Prompt(ctx context.Context) (string, error)
	// Save writes the running config to the startup config.
	Save(ctx context.Context) error
	Close(ctx context.Context) error
}

// dialSwitch builds and opens a session to the switch in cfg. The context
// covers only the login; the session outlives it.
//
// Over SSH the switch's host key is checked against ~/.ssh/known_hosts,
// or the file AOSS_KNOWN_HOSTS names; with a serial device the session
// runs on the console instead.
func dialSwitch(ctx context.Context, cfg *Config) (switchClient, error) {
	cl, err := client.New(client.Config{
		Host:         cfg.Host,
		Username:     cfg.Username,
		Password:     cfg.Password,
		KnownHosts:   os.Getenv("AOSS_KNOWN_HOSTS"),
		SerialDevice: cfg.SerialDevice,
		Baud:         cfg.SerialBaud,
		Transport:    transport(cfg),
	})
	if err != nil {
		return nil, err
	}
	if err := cl.Open(ctx); err != nil {
		_ = cl.Close(ctx)
		return nil, err
	}
	return cl, nil
}

// transport is the client transport cfg asks for.
func transport(cfg *Config) string {
	if cfg.SerialDevice != "" {
		return client.TransportSerial
	}
	return client.TransportSSH
}

// switchState is the per-provider-instance switch state: the show cache
// and the SSH session kept open between operations. Terraform starts a
// provider instance per operation (plan, apply), so both live for one
// run. All fields are guarded by switchMu.
//
// Show cache: every resource's refresh shares one fetch of each show
// command (typically "show running-config"). It is cleared before every
// configuration change, so reads after a write (including the read-back
// that verifies a delete) see the switch's real state. Changes made to
// the switch outside this provider while it runs are not seen, as with
// any plan snapshot.
//
// Kept-open session: after an operation the session stays open for
// Config.IdleTimeout so the next operation can reuse it instead of logging in
// again. Three rules keep one operation's failure from affecting the next:
//   - any error from the switch discards the session;
//   - before reuse, the session is probed: it must answer with a
//     privileged exec prompt, or it is closed and a fresh one opened. The
//     probe sends nothing that changes the switch, so this is the only
//     point where reconnecting automatically is safe;
//   - a failure after the probe fails the operation; it is not retried,
//     because part of a change may already have reached the switch.
type switchState struct {
	cache map[string]string
	// unsaved is set when a change is sent, and cleared when it is saved;
	// see Config.SaveConfig.
	unsaved bool

	conn      switchClient
	idleTimer *time.Timer
	idleGen   uint64
}

// states are the switch states of every configured provider in this
// process, so CloseSessions can reach them. Guarded by switchMu.
var states []*switchState

// CloseSessions logs out of every session still kept open, and keeps
// none open from then on. The plugin's main calls it when Terraform
// stops the plugin, which happens before an idle timeout runs out. Over
// SSH an abandoned session ends with the connection; on the serial
// console it would stay logged in, as a manager, for whoever uses the
// console next.
func CloseSessions() {
	switchMu.Lock()
	defer switchMu.Unlock()
	for _, st := range states {
		st.idleGen++
		if st.idleTimer != nil {
			st.idleTimer.Stop()
			st.idleTimer = nil
		}
		st.closeConn()
	}
}

// closeConn closes and forgets the kept-open session, if any.
func (st *switchState) closeConn() {
	if st.conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	_ = st.conn.Close(ctx)
	st.conn = nil
}

// session is one locked unit of switch access. It connects only when a
// command misses the cache, so a refresh served entirely from the cache
// never touches the switch.
type session struct {
	cfg    *Config
	st     *switchState
	dial   func(context.Context, *Config) (switchClient, error)
	cl     switchClient
	broken bool
}

// probe reports whether an idle session can be reused: it must answer
// with a privileged exec prompt ("core0#"). A configuration-mode prompt
// ("core0(config)#", "core0(vlan-10)#") means an earlier operation left it
// mid-change, so it is not reused. Hostnames cannot contain "(".
func probe(ctx context.Context, cl switchClient) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	prompt, err := cl.Prompt(ctx)
	if err != nil {
		return err
	}
	prompt = strings.TrimSpace(prompt)
	if !strings.HasSuffix(prompt, "#") || strings.Contains(prompt, "(") {
		return fmt.Errorf("session is not at a privileged exec prompt (got %q)", prompt)
	}
	return nil
}

func (s *session) conn(ctx context.Context) (switchClient, error) {
	if s.cl != nil {
		return s.cl, nil
	}
	if s.st.conn != nil {
		err := probe(ctx, s.st.conn)
		if err == nil {
			tflog.Debug(ctx, "aoss: reusing open switch session")
			s.cl = s.st.conn
			return s.cl, nil
		}
		// Nothing has been sent on this session in this operation, so
		// replacing it is safe.
		tflog.Debug(ctx, "aoss: open switch session failed its check; reconnecting", map[string]any{"error": err.Error()})
		s.st.closeConn()
	}
	cl, err := s.dial(ctx, s.cfg)
	if err != nil {
		return nil, err
	}
	s.st.conn = cl
	s.cl = cl
	return cl, nil
}

// fail marks the session broken when err is non-nil, so useSwitch
// discards it instead of keeping it open, and returns err.
func (s *session) fail(err error) error {
	if err != nil {
		s.broken = true
	}
	return err
}

// Show runs a show command, serving it from the cache when possible.
// Failed commands are not cached.
func (s *session) Show(ctx context.Context, command string) (string, error) {
	if out, ok := s.st.cache[command]; ok {
		tflog.Debug(ctx, "aoss: show cache hit", map[string]any{"command": command})
		return out, nil
	}
	cl, err := s.conn(ctx)
	if err != nil {
		return "", err
	}
	out, err := cl.Show(ctx, command)
	if err != nil {
		return "", s.fail(err)
	}
	if s.st.cache == nil {
		s.st.cache = make(map[string]string)
	}
	s.st.cache[command] = out
	return out, nil
}

// invalidate drops every cached show output. It runs before a change is
// sent, so even a change that fails part way leaves no stale output.
func (s *session) invalidate() {
	s.st.cache = nil
}

// SendConfig sends configuration to the switch.
func (s *session) SendConfig(ctx context.Context, input string) error {
	s.invalidate()
	s.st.unsaved = true
	cl, err := s.conn(ctx)
	if err != nil {
		return err
	}
	return s.fail(cl.SendConfig(ctx, input))
}

// RemoveVLAN deletes a VLAN on the switch.
func (s *session) RemoveVLAN(ctx context.Context, id int, confirm bool) error {
	s.invalidate()
	s.st.unsaved = true
	cl, err := s.conn(ctx)
	if err != nil {
		return err
	}
	return s.fail(cl.RemoveVLAN(ctx, id, confirm))
}

// save writes the running config to the startup config. A session
// broken by fn is replaced first: the changes it made are on the switch
// either way, and saving does not depend on how they went.
func (s *session) save(ctx context.Context) error {
	if s.broken {
		s.st.closeConn()
		s.cl, s.broken = nil, false
	}
	cl, err := s.conn(ctx)
	if err != nil {
		return err
	}
	if err := s.fail(cl.Save(ctx)); err != nil {
		return err
	}
	s.st.unsaved = false
	tflog.Debug(ctx, "aoss: saved the running config")
	return nil
}

// useSwitch runs fn with exclusive access to the switch. It reuses the
// session kept open by an earlier operation or opens one if fn needs it.
// Afterwards the session is discarded if any switch command failed, and
// otherwise kept open until the idle timeout. It returns fn's error.
//
// With Config.SaveConfig, the running config is saved after fn when
// changes are unsaved and no other operation of this provider is waiting
// for the switch. Terraform never says which operation is its last, so
// the last of a burst saves: an operation that finds others queued
// leaves the save to them. An operation that was not itself a change
// can be the one that saves. Changes still count when fn failed, since
// part of them may have reached the switch. A failed save is returned
// with fn's error, and unsaved stays set, so the next operation retries.
func useSwitch(ctx context.Context, cfg *Config, fn func(*session) error) error {
	if cfg == nil {
		return fmt.Errorf("aoss: provider is not configured")
	}
	atomic.AddInt32(&cfg.waiting, 1)
	switchMu.Lock()
	atomic.AddInt32(&cfg.waiting, -1)
	defer switchMu.Unlock()

	if cfg.state == nil {
		cfg.state = &switchState{}
		states = append(states, cfg.state)
	}
	st := cfg.state
	// Cancel any pending idle close: bumping the generation makes a timer
	// that already fired (and is waiting for switchMu) do nothing.
	st.idleGen++
	if st.idleTimer != nil {
		st.idleTimer.Stop()
		st.idleTimer = nil
	}

	dial := cfg.dial
	if dial == nil {
		dial = dialSwitch
	}
	s := &session{cfg: cfg, st: st, dial: dial}
	err := fn(s)
	if cfg.SaveConfig && st.unsaved && atomic.LoadInt32(&cfg.waiting) == 0 {
		if serr := s.save(ctx); serr != nil {
			err = errors.Join(err, fmt.Errorf("aoss: the switch was changed, but saving the running config (write memory) failed: %w", serr))
		}
	}

	if s.broken {
		tflog.Debug(ctx, "aoss: closing switch session after an error")
		st.closeConn()
	}
	if cfg.IdleTimeout <= 0 {
		// Keeping the session open is disabled.
		st.closeConn()
	}
	if st.conn != nil {
		gen := st.idleGen
		st.idleTimer = time.AfterFunc(cfg.IdleTimeout, func() {
			switchMu.Lock()
			defer switchMu.Unlock()
			if st.idleGen != gen {
				return
			}
			st.closeConn()
			st.idleTimer = nil
		})
	}
	return err
}
