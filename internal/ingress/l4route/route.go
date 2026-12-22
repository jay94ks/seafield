// SPDX-License-Identifier: Apache-2.0

// Package l4route holds the ingress/tcp:v1 and ingress/udp:v1 Routables of
// the ingress tree (devel/design: next-version/ingress-l4.md). A tree point
// of one of these kinds is a tcp or udp seat of a node (tree.Address.L4): it
// has no host or path, so it never meets an HTTP request, and the gateway
// serves it from its own listener (a later change). Compile only checks the
// Config, purely, as the FSM runs it.
//
// Config keys: Sources (client CIDRs allowed; none means open, which the
// status shows as a warning) and Limits, the per-service caps of
// ingress-l4.md 3 (a missing key takes the node's default).
package l4route

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// The kinds.
var (
	TCP = tree.Kind{Module: "ingress", Name: "tcp", Tag: 1}
	UDP = tree.Kind{Module: "ingress", Name: "udp", Tag: 1}
	// Passthrough is a host on a port whose TLS is passed on unread: its
	// config is a tcp seat's (sources and connection limits).
	Passthrough = tree.Kind{Module: "ingress", Name: "tls-passthrough", Tag: 1}
	// VPN is the entrance of a virtual app on a udp seat: the VPN daemon,
	// not the gateway, owns the port. Its config names the virtual app.
	VPN = tree.Kind{Module: "ingress", Name: "vpn", Tag: 1}
)

// MaxSources is the most client ranges one seat lists.
const MaxSources = 64

// Caps a limit may not pass (the node's ingress memory budget counts the
// real use; these only keep a record sane).
const (
	maxConnections = 1 << 20
	maxPerClient   = 1 << 16
	maxFlows       = 1 << 20
	maxPPS         = 1 << 20
)

// TCPLimits are the caps of one tcp service; 0 takes the node default.
type TCPLimits struct {
	Connections int `json:",omitempty"`
	PerClient   int `json:",omitempty"`
}

// UDPLimits are the caps of one udp service; 0 takes the node default.
type UDPLimits struct {
	Flows int `json:",omitempty"`
	PPS   int `json:",omitempty"`
}

// TCPConfig and UDPConfig are the Config of each kind.
type TCPConfig struct {
	Sources []string   `json:",omitempty"`
	Limits  *TCPLimits `json:",omitempty"`
}

type UDPConfig struct {
	Sources []string   `json:",omitempty"`
	Limits  *UDPLimits `json:",omitempty"`
}

// VPNConfig is the Config of ingress/vpn:v1: the virtual app (of the seat's
// tenant) the seat is an entrance of, and the client ranges allowed.
type VPNConfig struct {
	App     string
	Sources []string `json:",omitempty"`
}

// ErrNoHTTP is what a seat's handler answers: a tcp or udp seat is not
// reached through an HTTP request.
var ErrNoHTTP = errors.New("an L4 seat does not serve HTTP requests")

type routable struct{ kind tree.Kind }

func (r routable) Kind() tree.Kind { return r.kind }

func (r routable) Compile(config json.RawMessage, _ []tree.ChildRef, exact bool) (tree.Handler, []string, error) {
	var warnings []string
	var sources []string
	var err error
	if r.kind == TCP || r.kind == Passthrough {
		var c TCPConfig
		if warnings, err = decode(r.kind, config, exact, &c); err != nil {
			return nil, nil, err
		}
		if l := c.Limits; l != nil && (l.Connections < 0 || l.Connections > maxConnections || l.PerClient < 0 || l.PerClient > maxPerClient) {
			return nil, nil, bad(r.kind, "limits outside the caps")
		}
		sources = c.Sources
	} else if r.kind == VPN {
		var c VPNConfig
		if warnings, err = decode(r.kind, config, exact, &c); err != nil {
			return nil, nil, err
		}
		if c.App == "" || len(c.App) > 64 {
			return nil, nil, bad(r.kind, "the virtual app is named")
		}
		sources = c.Sources
	} else {
		var c UDPConfig
		if warnings, err = decode(r.kind, config, exact, &c); err != nil {
			return nil, nil, err
		}
		if l := c.Limits; l != nil && (l.Flows < 0 || l.Flows > maxFlows || l.PPS < 0 || l.PPS > maxPPS) {
			return nil, nil, bad(r.kind, "limits outside the caps")
		}
		sources = c.Sources
	}
	if len(sources) > MaxSources {
		return nil, nil, bad(r.kind, "too many sources")
	}
	for _, s := range sources {
		if _, perr := netip.ParsePrefix(s); perr != nil {
			return nil, nil, bad(r.kind, "sources: "+s+" is not a CIDR")
		}
	}
	return handler{}, warnings, nil
}

func bad(k tree.Kind, why string) error {
	return &tree.Error{Code: tree.CodeInvalid, At: k.String(), Why: "config: " + why}
}

// decode reads config into v: unknown keys are an error for an exact kind
// and a warning (ignored) for one that follows the latest.
func decode(k tree.Kind, config json.RawMessage, exact bool, v any) ([]string, error) {
	raw := bytes.TrimSpace(config)
	if len(raw) == 0 {
		return nil, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		if !strings.Contains(err.Error(), "unknown field") {
			return nil, bad(k, err.Error())
		}
		if exact {
			return nil, &tree.Error{Code: tree.CodeConfigUnknown, At: k.String(), Why: err.Error()}
		}
		if err := json.Unmarshal(raw, v); err != nil {
			return nil, bad(k, err.Error())
		}
		return []string{k.String() + ": " + err.Error() + ": ignored"}, nil
	}
	return nil, nil
}

type handler struct{}

func (handler) Handle(*tree.Request) (tree.Action, error) { return nil, ErrNoHTTP }

func init() {
	tree.Register(routable{TCP})
	tree.Register(routable{UDP})
	tree.Register(routable{Passthrough})
	tree.Register(routable{VPN})
}
