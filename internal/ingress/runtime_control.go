// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
)

type ControlDrain struct {
	Revision            uint64
	Draining            bool
	StartedAt, Deadline uint64
}
type RuntimeControl struct {
	Tenant, App, Node, Route string
	Balance                  *Balance
	Revision                 uint64
	Drain                    *ControlDrain
}

// SetRuntimeControls installs a derived view of the authoritative management
// checkpoint. It owns no deployment, container, listener or independent log.
func (m *Manager) SetRuntimeControls(revision uint64, controls []RuntimeControl) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || revision < m.controlRevision {
		return refuse("runtime controls revision %d is below the installed %d (manager closed=%v)", revision, m.controlRevision, m.closed)
	}
	if revision == m.controlRevision && m.controlsInitialized {
		return nil
	}
	if len(controls) > 8192 {
		return refuse("runtime controls: %d entries (limit 8192)", len(controls))
	}
	for _, c := range controls {
		if c.Balance != nil {
			if err := c.Balance.Validate(); err != nil {
				return err
			}
		}
		if c.Drain != nil && c.Drain.Draining && (c.Drain.StartedAt == 0 || c.Drain.Deadline < c.Drain.StartedAt) {
			return refuse("runtime controls: drain started at %d with deadline %d (start must be set, deadline not before it)", c.Drain.StartedAt, c.Drain.Deadline)
		}
	}
	var owned []RuntimeControl
	if err := json.Unmarshal([]byte(marshal(controls)), &owned); err != nil {
		return err
	}
	m.controls = owned
	m.controlRevision = revision
	m.controlsInitialized = true
	for _, i := range m.instances {
		i.mu.Lock()
		i.applyRuntimeControlsLocked()
		i.mu.Unlock()
	}
	return nil
}

// Traffic hold modes (the owned VPS catalog's TrafficHolds values).
const (
	HoldExclude   = "exclude"
	HoldLowWeight = "low-weight"
)

// SetTrafficHolds installs the committed owned VPS traffic holds, node id
// to mode. An exclude hold leaves the node's backends out unless nothing else
// can serve the route; a low-weight hold gives them a small share. Requests in
// flight keep their backend.
func (m *Manager) SetTrafficHolds(holds map[string]string) {
	owned := make(map[string]string, len(holds))
	for node, mode := range holds {
		if mode == HoldExclude || mode == HoldLowWeight {
			owned[node] = mode
		}
	}
	m.trafficHolds.Store(&owned)
}

// holdSelection marks the selection's backends on held nodes.
func (m *Manager) holdSelection(q *Selection) {
	holds := m.trafficHolds.Load()
	if holds == nil || len(*holds) == 0 {
		return
	}
	for id, b := range q.Backends {
		switch (*holds)[b.Node] {
		case HoldExclude:
			if q.Avoid == nil {
				q.Avoid = map[string]bool{}
			}
			q.Avoid[id] = true
		case HoldLowWeight:
			if q.Light == nil {
				q.Light = map[string]bool{}
			}
			q.Light[id] = true
		}
	}
}

func (i *instance) applyRuntimeControlsLocked() {
	for _, timer := range i.controlTimers {
		timer.Stop()
	}
	i.controlTimers = nil
	i.controlBackendDrains = map[string]ControlDrain{}
	i.controlDrain = ControlDrain{}
	for _, c := range i.manager.controls {
		if c.Tenant != i.record.Spec.Tenant || c.App != i.record.Spec.App {
			continue
		}
		if c.Drain != nil {
			d := *c.Drain
			old, exists := i.controlBackendDrains[c.Node]
			if !exists || d.Revision > old.Revision {
				i.controlBackendDrains[c.Node] = d
			}
			if (c.Node == "" || c.Node == i.manager.node) && d.Revision > i.controlDrain.Revision {
				i.controlDrain = d
			}
		}
	}
	i.controlDraining.Store(i.controlDrain.Draining)
	for _, d := range i.controlBackendDrains {
		if !d.Draining {
			continue
		}
		delay := time.Until(time.Unix(int64(d.Deadline), 0))
		if delay < 0 {
			delay = 0
		}
		i.controlTimers = append(i.controlTimers, time.AfterFunc(delay, func() {
			i.mu.Lock()
			defer i.mu.Unlock()
			now := uint64(time.Now().Unix())
			for _, flow := range i.flows {
				if i.controlDrain.Draining && now >= i.controlDrain.Deadline || i.backendControlExpired(flow.target.Backend, now) {
					flow.cancel()
				}
			}
		}))
	}
}
func (i *instance) backendControl(node string) ControlDrain {
	d := i.controlBackendDrains[""]
	if one, ok := i.controlBackendDrains[node]; ok && one.Revision > d.Revision {
		d = one
	}
	return d
}
func (i *instance) backendControlExpired(id string, now uint64) bool {
	for _, s := range i.record.Spec.Services {
		for _, b := range s.Backends {
			if b.ID == id {
				d := i.backendControl(b.Node)
				return d.Draining && now >= d.Deadline
			}
		}
	}
	return false
}

// ValidateLocalGateways is an adapter observation. Callers sign its exact
// configuration before proposing a management change; the Raft reducer never
// enumerates interfaces or depends on another machine's clock.
//
// Only the local gateway's addresses must be on this node. The external
// gateway's addresses are the node's announced public addresses and are not
// checked (agreed with Jay at the listen/bind split): behind NAT (iwinv VPS)
// the public IP is on no interface, and that gateway listens on the node's
// bind address instead (gatewayListenAddress).
func ValidateLocalGateways(c GatewayConfiguration) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if len(c.External.AllowedSources) != 0 {
		return fmt.Errorf("%w: external: sources are only for the local gateway (the external one takes every source)", ErrRoute)
	}
	for _, a := range c.Local.Addresses {
		present, err := localInterfaceAddress(a)
		if err != nil {
			return err
		}
		if !present {
			return fmt.Errorf("INGRESS_ADDRESS_NOT_LOCAL: %s is not an address of this node", a)
		}
	}
	return nil
}

// localInterfaceAddress reports whether a is on one of this node's
// interfaces (a loopback address counts when its loopback prefix is).
func localInterfaceAddress(a netip.Addr) (bool, error) {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return false, err
	}
	a = a.Unmap()
	for _, address := range addresses {
		p, e := netip.ParsePrefix(address.String())
		if e != nil {
			continue
		}
		if p.Addr().Unmap() == a || p.Addr().IsLoopback() && a.IsLoopback() && p.Masked().Contains(a) {
			return true, nil
		}
	}
	return false, nil
}
func (m *Manager) GatewayConfiguration() (GatewayConfiguration, uint64, string) {
	m.gatewayMu.Lock()
	defer m.gatewayMu.Unlock()
	return NormalizeGatewayConfiguration(m.gatewayConfiguration), m.gatewayRevision, m.gatewayError
}

// UpdateGateways keeps identical physical listeners. The HTTP/HTTP3 SDKs
// retire changed listeners gracefully; app instances and container owners are
// untouched. A failed bind is retained as an unapplied desired revision.
func (m *Manager) UpdateGateways(ctx context.Context, c GatewayConfiguration, revision uint64) error {
	c = NormalizeGatewayConfiguration(c)
	if err := ValidateLocalGateways(c); err != nil {
		m.gatewayMu.Lock()
		m.gatewayError = "INGRESS_ADDRESS_OR_CONFIGURATION_INVALID"
		m.gatewayMu.Unlock()
		return err
	}
	m.gatewaySerial.Lock()
	defer m.gatewaySerial.Unlock()
	m.gatewayMu.Lock()
	if revision < m.gatewayRevision {
		m.gatewayMu.Unlock()
		return refuse("gateway configuration revision %d is below the installed %d", revision, m.gatewayRevision)
	}
	if revision == m.gatewayRevision && revision > 0 && marshal(c) != marshal(m.gatewayConfiguration) {
		m.gatewayMu.Unlock()
		return refuse("gateway configuration revision %d is installed with different content", revision)
	}
	if marshal(c) == marshal(m.gatewayConfiguration) && m.gatewayError == "" && len(m.gatewayRetirements) == 0 {
		m.gatewayRevision = revision
		m.gatewayError = ""
		m.settleGatewaySocketsLocked()
		m.gatewayMu.Unlock()
		return nil
	}
	old := m.gateways
	wanted := map[string]*sharedGateway{}
	retiring := []*sharedGateway{}
	for _, pair := range []struct {
		kind    string
		gateway Gateway
	}{{"external", c.External}, {"local", c.Local}} {
		g := pair.gateway
		if !g.Enabled {
			continue
		}
		sources := slices.Clone(g.AllowedSources)
		if pair.kind == "local" && len(sources) == 0 {
			for _, p := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"} {
				sources = append(sources, netip.MustParsePrefix(p))
			}
			for _, a := range m.gatewayClusterAddresses {
				sources = append(sources, netip.PrefixFrom(a, a.BitLen()))
			}
		}
		for _, l := range g.Listeners {
			if previous := old[l.ID]; previous != nil && previous.kind == pair.kind && previous.definition == l {
				previous.mu.Lock()
				previous.allowed = sources
				previous.mu.Unlock()
				wanted[l.ID] = previous
			} else {
				wanted[l.ID] = &sharedGateway{manager: m, kind: pair.kind, definition: l, allowed: sources}
			}
		}
	}
	for id, g := range old {
		if wanted[id] != g {
			retiring = append(retiring, g)
		}
	}
	m.gatewayRetirements = append(m.gatewayRetirements, retiring...)
	retiring = slices.Clone(m.gatewayRetirements)
	m.gateways = wanted
	m.gatewayClasses = map[netip.Addr]string{}
	for _, a := range c.External.Addresses {
		m.gatewayClasses[a] = "external"
	}
	for _, a := range c.Local.Addresses {
		m.gatewayClasses[a] = "local"
	}
	m.gatewayMu.Unlock()
	for _, g := range retiring {
		if err := g.shutdown(ctx); err != nil {
			m.gatewayMu.Lock()
			m.gatewayError = "GATEWAY_SHUTDOWN_FAILED"
			m.gatewayMu.Unlock()
			return err
		}
	}
	m.gatewayMu.Lock()
	m.gatewayRetirements = nil
	m.gatewayMu.Unlock()
	m.gatewayMu.Lock()
	defer m.gatewayMu.Unlock()
	for _, g := range m.gateways {
		g.mu.Lock()
		if g.listener == nil {
			if err := g.startLocked(); err != nil {
				g.mu.Unlock()
				m.gatewayError = "GATEWAY_LISTEN_FAILED"
				return err
			}
		}
		g.mu.Unlock()
	}
	m.gatewayConfiguration = c
	m.gatewayRevision = revision
	m.gatewayError = ""
	m.settleGatewaySocketsLocked()
	return nil
}
func (g *sharedGateway) shutdown(ctx context.Context) error {
	if err := g.drain(ctx); err != nil {
		return err
	}
	g.forgetSockets()
	return nil
}

// drain stops accepting and waits for the requests in flight. The
// listening sockets stay in the fd store (shutdown forgets them).
func (g *sharedGateway) drain(ctx context.Context) error {
	g.mu.Lock()
	server, qs, listener, packet := g.server, g.quic, g.listener, g.packet
	g.mu.Unlock()
	var err error
	if server != nil {
		err = server.Shutdown(ctx)
	} else if listener != nil {
		err = listener.Close()
	}
	if qs != nil {
		err = errors.Join(err, qs.Shutdown(ctx))
	}
	if err != nil {
		return err
	}
	if packet != nil {
		_ = packet.Close()
	}
	g.workers.Wait()
	g.mu.Lock()
	g.server, g.quic, g.listener, g.packet = nil, nil, nil, nil
	g.mu.Unlock()
	return nil
}

// NormalizeGatewayConfiguration owns all returned slices and fixes the order
// of set-like address/port/source/listener declarations before node signing.
func NormalizeGatewayConfiguration(c GatewayConfiguration) GatewayConfiguration {
	normalize := func(g Gateway) Gateway {
		g.Addresses = slices.Clone(g.Addresses)
		g.Ports = slices.Clone(g.Ports)
		g.AllowedSources = slices.Clone(g.AllowedSources)
		g.Listeners = slices.Clone(g.Listeners)
		slices.SortFunc(g.Addresses, func(a, b netip.Addr) int { return a.Compare(b) })
		slices.Sort(g.Ports)
		slices.SortFunc(g.AllowedSources, func(a, b netip.Prefix) int { return strings.Compare(a.String(), b.String()) })
		slices.SortFunc(g.Listeners, func(a, b Listener) int { return strings.Compare(a.ID, b.ID) })
		return g
	}
	c.External, c.Local = normalize(c.External), normalize(c.Local)
	return c
}
