package client

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"
)

// Static route next hops other than a gateway address.
const (
	// NextHopBlackhole silently drops matching traffic.
	NextHopBlackhole = "blackhole"
	// NextHopReject drops matching traffic and returns ICMP unreachable.
	NextHopReject = "reject"
)

// StaticRoute is one root-level `ip route <network> <mask> <next-hop>`
// line of the running configuration. Destination is the masked IPv4
// prefix and NextHop is a gateway address, "blackhole" or "reject".
// Anything after the next hop (metric, distance, name, ...) is kept in
// Options but not interpreted.
type StaticRoute struct {
	Destination netip.Prefix
	NextHop     string
	Options     string
}

// Key identifies a route: one destination may have several next hops.
func (r StaticRoute) Key() string {
	return r.Destination.String() + "," + r.NextHop
}

var routeLineRe = regexp.MustCompile(`^ip route (\S+) (\S+) (\S+)(?: (.*))?$`)

// ParseRunningConfigRoutes parses every root-level `ip route` line of a
// "show running-config" output. Lines whose next hop is not an IPv4
// address, "blackhole" or "reject" (for example "vlan 10") are skipped.
func ParseRunningConfigRoutes(output string) ([]StaticRoute, error) {
	var routes []StaticRoute
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, " ") {
			continue
		}
		m := routeLineRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			if strings.HasPrefix(line, "ip route ") {
				return nil, halfRead(line)
			}
			continue
		}
		dest, err := prefixFromMask(m[1], m[2])
		if err != nil {
			return nil, fmt.Errorf("aoss: %q: %w", line, err)
		}
		hop, err := ParseNextHop(m[3])
		if err != nil {
			continue
		}
		routes = append(routes, StaticRoute{Destination: dest, NextHop: hop, Options: m[4]})
	}
	return routes, nil
}

// ParseDestination parses a route destination in CIDR form
// ("10.0.0.0/8"). It must be IPv4 and have no host bits set, since the
// switch stores only the network.
func ParseDestination(s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q is not a prefix such as \"10.0.0.0/8\"", s)
	}
	if !p.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("%q is not an IPv4 prefix", s)
	}
	if p != p.Masked() {
		return netip.Prefix{}, fmt.Errorf("%q has host bits set; use %q", s, p.Masked().String())
	}
	return p, nil
}

// ParseNextHop parses a route next hop: an IPv4 gateway address,
// "blackhole" or "reject".
func ParseNextHop(s string) (string, error) {
	switch strings.ToLower(s) {
	case NextHopBlackhole, NextHopReject:
		return strings.ToLower(s), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil || !a.Is4() {
		return "", fmt.Errorf("%q is not an IPv4 address, %q or %q", s, NextHopBlackhole, NextHopReject)
	}
	return a.String(), nil
}

// RouteCommand returns the configuration line that adds the route, in the
// form the running configuration prints it.
func RouteCommand(r StaticRoute) string {
	mask := net.IP(net.CIDRMask(r.Destination.Bits(), 32)).String()
	return fmt.Sprintf("ip route %s %s %s", r.Destination.Addr(), mask, r.NextHop)
}

// prefixFromMask builds a prefix from dotted-quad address and mask.
func prefixFromMask(addr, mask string) (netip.Prefix, error) {
	a, err := netip.ParseAddr(addr)
	if err != nil || !a.Is4() {
		return netip.Prefix{}, fmt.Errorf("invalid network %q", addr)
	}
	m := net.ParseIP(mask).To4()
	if m == nil {
		return netip.Prefix{}, fmt.Errorf("invalid mask %q", mask)
	}
	bits, size := net.IPMask(m).Size()
	if size != 32 {
		return netip.Prefix{}, fmt.Errorf("non-contiguous mask %q", mask)
	}
	return netip.PrefixFrom(a, bits).Masked(), nil
}
