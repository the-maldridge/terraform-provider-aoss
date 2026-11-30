package provider

import (
	"context"
	"fmt"
	"sync"

	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

// switchMu serializes all switch access. The device accepts only a small
// number of concurrent SSH sessions, and terraform runs resource
// operations in parallel, so at most one session is open at a time. It
// also guards every provider instance's show cache.
var switchMu sync.Mutex

// switchClient is the part of *client.Client the provider uses. It exists
// so tests can substitute a fake switch.
type switchClient interface {
	Show(ctx context.Context, command string) (string, error)
	SendConfig(ctx context.Context, input string) error
	RemoveVLAN(ctx context.Context, id int, confirm bool) error
	Close(ctx context.Context) error
}

// liveClient adapts *client.Client to switchClient.
type liveClient struct{ *client.Client }

func (c liveClient) SendConfig(ctx context.Context, input string) error {
	_, err := c.Client.SendConfig(ctx, input)
	return err
}

// dialSwitch builds and opens a session to the switch in cfg.
func dialSwitch(ctx context.Context, cfg *Config) (switchClient, error) {
	cl, err := client.New(client.ClientConfig{
		Host:     cfg.Host,
		Username: cfg.Username,
		Password: cfg.Password,
	})
	if err != nil {
		return nil, err
	}
	if err := cl.Open(ctx); err != nil {
		_ = cl.Close(ctx)
		return nil, err
	}
	return liveClient{cl}, nil
}

// showCache holds the output of "show" commands for one provider
// instance, keyed by command. Terraform starts a provider instance per
// operation (plan, apply), so during a plan every resource's refresh
// shares one fetch of each command, typically "show running-config",
// instead of logging in and fetching it again.
//
// The cache is cleared before every configuration change, so reads after
// a write (including the read-back that verifies a delete) see the
// switch's real state. Changes made to the switch outside this provider
// while it runs are not seen, as with any plan snapshot.
//
// All access happens with switchMu held.
type showCache struct {
	out map[string]string
}

// session is one locked unit of switch access. It opens the SSH session
// only when a command misses the cache, so a refresh served entirely
// from the cache never logs in.
type session struct {
	cfg   *Config
	cache *showCache
	dial  func(context.Context, *Config) (switchClient, error)
	cl    switchClient
}

func (s *session) conn(ctx context.Context) (switchClient, error) {
	if s.cl == nil {
		cl, err := s.dial(ctx, s.cfg)
		if err != nil {
			return nil, err
		}
		s.cl = cl
	}
	return s.cl, nil
}

// Show runs a show command, serving it from the cache when possible.
// Failed commands are not cached.
func (s *session) Show(ctx context.Context, command string) (string, error) {
	if out, ok := s.cache.out[command]; ok {
		tflog.Debug(ctx, "aoss: show cache hit", map[string]any{"command": command})
		return out, nil
	}
	cl, err := s.conn(ctx)
	if err != nil {
		return "", err
	}
	out, err := cl.Show(ctx, command)
	if err != nil {
		return "", err
	}
	if s.cache.out == nil {
		s.cache.out = make(map[string]string)
	}
	s.cache.out[command] = out
	return out, nil
}

// invalidate drops every cached show output. It runs before a change is
// sent, so even a change that fails part way leaves no stale output.
func (s *session) invalidate() {
	s.cache.out = nil
}

// SendConfig sends configuration to the switch.
func (s *session) SendConfig(ctx context.Context, input string) error {
	s.invalidate()
	cl, err := s.conn(ctx)
	if err != nil {
		return err
	}
	return cl.SendConfig(ctx, input)
}

// RemoveVLAN deletes a VLAN on the switch.
func (s *session) RemoveVLAN(ctx context.Context, id int, confirm bool) error {
	s.invalidate()
	cl, err := s.conn(ctx)
	if err != nil {
		return err
	}
	return cl.RemoveVLAN(ctx, id, confirm)
}

// useSwitch runs fn with exclusive access to the switch, opening an SSH
// session only if fn needs one, and closes that session afterwards. It
// returns the error from fn (or from opening the session within it).
func useSwitch(ctx context.Context, cfg *Config, fn func(*session) error) error {
	if cfg == nil {
		return fmt.Errorf("aoss: provider is not configured")
	}
	switchMu.Lock()
	defer switchMu.Unlock()
	dial := cfg.dial
	if dial == nil {
		dial = dialSwitch
	}
	if cfg.cache == nil {
		cfg.cache = &showCache{}
	}
	s := &session{cfg: cfg, cache: cfg.cache, dial: dial}
	defer func() {
		if s.cl != nil {
			_ = s.cl.Close(ctx)
		}
	}()
	return fn(s)
}
