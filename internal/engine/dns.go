// SPDX-License-Identifier: Apache-2.0

package engine

// This file (formerly package enginedns) holds the bodies of purpose 39 EngineDNS (sfed serves,
// seafield/docs/sfcd-socket.md) and the seafield.dns event the engine's
// embedded DNS sends on the purpose 32 feed. sfcd decides a container's
// upstream list (cluster, tenant and app levels, denials applied); the
// engine only uses the list it was given, in order.

import (
	"fmt"
	"net/netip"
	"strconv"

	"github.com/moby/moby/api/types/events"
)

// MaxServers is the longest upstream list the engine takes. sfcd sends the
// first MaxServers of a longer list.
const DNSMaxServers = 8

// Modes of SetUpstreams.
const (
	// Default: the engine's own upstreams (the host's resolvers).
	DNSDefault = "default"
	// Servers: exactly the listed upstreams, in order.
	DNSServers = "servers"
	// None: resolve no outside name (only names the engine itself knows).
	DNSNone = "none"
)

// SetUpstreams is op "set-upstreams": replace the embedded DNS upstreams of
// one container (ID or name). The engine applies it to the running
// resolver at once and keeps it with the container's configuration, so it
// holds across engine restarts. Servers is [] unless Mode is "servers",
// then 1 to MaxServers entries "ip" or "ip:port" ("[ipv6]:port"); the port
// defaults to 53.
type DNSSetUpstreams struct {
	Request
	Container string
	Mode      string
	Servers   []string
}

// UpstreamsSet is its answer: what the container now uses, servers in
// canonical "ip:port" form.
type DNSUpstreamsSet struct {
	Reply
	Mode    string
	Servers []string
}

// Validate checks q and returns the servers in canonical form.
func (q DNSSetUpstreams) Validate() ([]string, error) {
	if q.Op != "set-upstreams" || q.Container == "" {
		return nil, fmt.Errorf("set-upstreams needs a container")
	}
	if q.Servers == nil {
		return nil, fmt.Errorf("servers must be [] rather than null")
	}
	switch q.Mode {
	case DNSDefault, DNSNone:
		if len(q.Servers) != 0 {
			return nil, fmt.Errorf("mode %s takes no servers", q.Mode)
		}
		return []string{}, nil
	case DNSServers:
	default:
		return nil, fmt.Errorf("mode %q is not default, servers or none", q.Mode)
	}
	if len(q.Servers) == 0 || len(q.Servers) > DNSMaxServers {
		return nil, fmt.Errorf("mode servers takes 1 to %d servers", DNSMaxServers)
	}
	out := make([]string, 0, len(q.Servers))
	for _, s := range q.Servers {
		ap, err := DNSParseServer(s)
		if err != nil {
			return nil, err
		}
		out = append(out, ap.String())
	}
	return out, nil
}

// ParseServer reads "ip" or "ip:port" ("[ipv6]:port"), port 53 by default.
func DNSParseServer(s string) (netip.AddrPort, error) {
	if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
		return netip.AddrPortFrom(a.Unmap(), 53), nil
	}
	ap, err := netip.ParseAddrPort(s)
	if err != nil || ap.Addr().Zone() != "" || ap.Port() == 0 {
		return netip.AddrPort{}, fmt.Errorf("server %q is not ip or ip:port", s)
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()), nil
}

// Action is the container event the embedded DNS sends.
const DNSAction = "seafield.dns"

// Results a seafield.dns event names.
const (
	DNSOK       = "ok"
	DNSNXDomain = "nxdomain"
	DNSServFail = "servfail"
	DNSRefused  = "refused"
	DNSTimeout  = "timeout"
	DNSError    = "error"
)

// Result is one seafield.dns event: Count answers from Upstream with the
// same Result, folded for about a second per (container, upstream,
// result). The first failure after a success is sent at once. RTTms is
// the slowest answer in the fold. Queried names are never sent.
type DNSResult struct {
	Container string
	Upstream  string
	Result    string
	RTTms     int
	Count     int
}

// Attributes are the event attributes Result adds to the container's own.
func (r DNSResult) Attributes() map[string]string {
	return map[string]string{"upstream": r.Upstream, "result": r.Result, "rtt_ms": strconv.Itoa(r.RTTms), "count": strconv.Itoa(r.Count)}
}

// Parse reads a seafield.dns event; ok is false for any other event or a
// malformed one.
func DNSParse(m events.Message) (DNSResult, bool) {
	if m.Type != events.ContainerEventType || string(m.Action) != DNSAction {
		return DNSResult{}, false
	}
	a := m.Actor.Attributes
	rtt, err1 := strconv.Atoi(a["rtt_ms"])
	count, err2 := strconv.Atoi(a["count"])
	if err1 != nil || err2 != nil || rtt < 0 || count < 1 || a["upstream"] == "" {
		return DNSResult{}, false
	}
	switch a["result"] {
	case DNSOK, DNSNXDomain, DNSServFail, DNSRefused, DNSTimeout, DNSError:
	default:
		return DNSResult{}, false
	}
	return DNSResult{Container: m.Actor.ID, Upstream: a["upstream"], Result: a["result"], RTTms: rtt, Count: count}, true
}
