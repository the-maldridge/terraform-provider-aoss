package client

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/the-maldridge/bowden"
)

// CollectOptions names the objects the collection visits. They must
// exist; they are entered and left, never changed.
type CollectOptions struct {
	// Interface defaults to "1".
	Interface string
	// VLAN defaults to "1".
	VLAN string
}

// Collection is what Collect captured: files by path relative to the
// fixture directory, and the error of each section that failed.
type Collection struct {
	Files  map[string]string
	Errors []error
}

// Show commands Collect captures, by file name under shows/.
func collectShows(o CollectOptions) [][2]string {
	return [][2]string{
		{"show_vlan", "show vlan"},
		{"show_vlan_detail", "show vlan " + o.VLAN},
		{"show_interfaces", "show interfaces"},
		{"show_interface_detail", "show interface " + o.Interface},
		{"show_ip_route", "show ip route"},
		{"show_arp", "show arp"},
		{"show_lldp_remote", "show lldp info remote-device"},
		{"show_lldp_local", "show lldp info local-device"},
		{"show_system", "show system"},
		{"show_time", "show time"},
		{"show_running_config_full", "show running-config"},
	}
}

// Collect runs the fixture collection on an open session: the sequence
// cmd/collect records and TestFixtureReplay replays. Sharing it keeps the
// two in step; any change here needs the fixtures re-captured.
//
// Each section is marked with a note in the recording, so a replay that
// goes wrong names the section. A failed section is recorded and the
// next one runs, unless the session itself has failed.
//
// The extra prompt probes are where scrapligo's mode changes probed
// first. They are kept so the recordings converted from scrapligo
// traces replay through this same sequence; each also checks the
// session is where it should be.
//
// The switch is left as found: objects are only visited, and the
// running config is saved at the end.
func Collect(ctx context.Context, cl *Client, o CollectOptions) Collection {
	if o.Interface == "" {
		o.Interface = "1"
	}
	if o.VLAN == "" {
		o.VLAN = "1"
	}
	c := &collection{ctx: ctx, cl: cl, Collection: Collection{Files: map[string]string{}}}
	for _, s := range []struct {
		name string
		run  func() error
	}{
		{"version", func() error { return c.show("show_version.txt", "show version") }},
		{"modes", c.modes},
		{"config_sessions", func() error { return c.configSessions(o) }},
		{"error_strings", func() error { return c.errorStrings(o) }},
		{"running_config", func() error { return c.show("running_config.cfg", "show running-config") }},
		{"shows", func() error {
			var errs []error
			for _, s := range collectShows(o) {
				errs = append(errs, c.show("shows/"+s[0]+".txt", s[1]))
			}
			return errors.Join(errs...)
		}},
		{"config_restored", func() error {
			_, err := cl.Show(ctx, "write memory")
			return err
		}},
	} {
		cl.Note("section " + s.name)
		if err := s.run(); err != nil {
			c.Errors = append(c.Errors, fmt.Errorf("%s: %w", s.name, err))
		}
		if err := cl.s.Err(); err != nil {
			c.Errors = append(c.Errors, fmt.Errorf("session failed during %s, stopping: %w", s.name, err))
			break
		}
	}
	return c.Collection
}

type collection struct {
	Collection
	ctx context.Context
	cl  *Client
}

func (c *collection) show(file, cmd string) error {
	out, err := c.cl.Show(c.ctx, cmd)
	if err != nil {
		return err
	}
	c.Files[file] = out
	return nil
}

// probe reads a fresh prompt and checks it belongs to mode.
func (c *collection) probe(mode string) (string, error) {
	p, err := c.cl.Prompt(c.ctx)
	if err != nil {
		return "", err
	}
	if got := c.cl.s.Mode(); got != mode {
		return p, fmt.Errorf("prompt %q is %s, want %s", p, got, mode)
	}
	return p, nil
}

// modes records each mode's prompt in prompts.log.
func (c *collection) modes() error {
	var b strings.Builder
	for _, mode := range []string{ModePrivileged, ModeConfig} {
		if err := c.cl.Enter(c.ctx, mode); err != nil {
			return err
		}
		if _, err := c.probe(mode); err != nil {
			return err
		}
		p, err := c.probe(mode)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s: %q\n", mode, p)
	}
	c.Files["prompts.log"] = b.String()
	return c.cl.Enter(c.ctx, ModePrivileged)
}

// configSessions enters and leaves a VLAN and an interface context.
func (c *collection) configSessions(o CollectOptions) error {
	if _, err := c.probe(ModePrivileged); err != nil {
		return err
	}
	if err := c.cl.Enter(c.ctx, ModeConfig); err != nil {
		return err
	}
	for _, line := range []string{"vlan " + o.VLAN, "exit", "interface " + o.Interface, "exit"} {
		if _, err := c.cl.Send(c.ctx, ModeConfig, line); err != nil {
			return err
		}
	}
	if _, err := c.probe(ModeConfig); err != nil {
		return err
	}
	return c.cl.Enter(c.ctx, ModePrivileged)
}

// errorStrings captures the switch's rejections in errors.log. Each
// command must be rejected: one that is accepted means a failure string
// is missing from the platform, or the switch changed.
func (c *collection) errorStrings(o CollectOptions) error {
	var b strings.Builder
	var errs []error
	reject := func(mode, label, cmd string) {
		out, err := c.cl.Send(c.ctx, mode, cmd)
		var rej *bowden.RejectedError
		switch {
		case errors.As(err, &rej):
		case err != nil:
			errs = append(errs, err)
		default:
			errs = append(errs, fmt.Errorf("%q was not rejected: %q", cmd, out))
		}
		fmt.Fprintf(&b, "=== %s ===\n%s\n", label, out)
	}
	reject(ModePrivileged, "unknown_command", "show badcommand123")
	reject(ModePrivileged, "incomplete_command", "show")
	reject(ModePrivileged, "bad_interface", "show interfaces bogus0/0")
	if _, err := c.probe(ModePrivileged); err != nil {
		return errors.Join(append(errs, err)...)
	}
	if err := c.cl.Enter(c.ctx, ModeConfig); err != nil {
		return errors.Join(append(errs, err)...)
	}
	reject(ModeConfig, "config_unknown_command", "badcommand123")
	reject(ModeConfig, "config_bad_parameter", "vlan "+o.VLAN+" name "+strings.Repeat("x", 64))
	reject(ModeConfig, "config_unknown_interface", "interface bogus0/0")
	if _, err := c.probe(ModeConfig); err != nil {
		errs = append(errs, err)
	}
	c.Files["errors.log"] = b.String()
	errs = append(errs, c.cl.Enter(c.ctx, ModePrivileged))
	return errors.Join(errs...)
}
