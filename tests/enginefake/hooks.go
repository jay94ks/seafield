// SPDX-License-Identifier: Apache-2.0

package enginefake

import (
	"context"
	"fmt"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/pkg/sfcp/wire"
	"slices"
	"strings"
	"time"
)

// Network hooks of Seafield's "sfc" driver (purpose 36, seafield/docs/
// sfcd-socket.md): sfed asks sfcd at each libnetwork step and waits. The
// fake asks at the same points: create and created around a network
// create, delete before it goes, join when a container's endpoint is
// joined (start, or connect while running) and leave when it is left (die,
// or disconnect while running). A refusal fails the step as in sfed. The
// fake asks with e.mu released, as sfcd may read the engine meanwhile.

type hookIPAM struct{ Subnet, Gateway string }

type hookCreate struct {
	engine.Request
	NetworkID, Name string
	Labels, Options map[string]string
	IPAM            []hookIPAM
}

type hookCreated struct {
	engine.Request
	NetworkID, Name string
	Labels          map[string]string
	Bridge          string
	MTU             int
	Gateway         []string
}

type hookDelete struct {
	engine.Request
	NetworkID, Name string
	Labels          map[string]string
}

type hookJoin struct {
	engine.Request
	NetworkID, Endpoint, ContainerID, ContainerName string
	ContainerLabels                                 map[string]string
	Addresses                                       []string
	MAC, SandboxKey, HostVeth                       string
}

type hookLeave struct {
	engine.Request
	NetworkID, Endpoint, ContainerID string
	Addresses                        []string
}

// hookTimeout bounds one request to sfcd made with e.mu held; sfed waits
// for sfcd's answer the same way.
const hookTimeout = 30 * time.Second

// unlocked runs fn with e.mu released; the caller holds it.
func (e *Engine) unlocked(fn func()) {
	e.mu.Unlock()
	defer e.mu.Lock()
	fn()
}

// askLocked is askSFCD for a caller that holds e.mu: it asks with the lock
// released, as sfed does not hold the daemon while sfcd answers.
func (e *Engine) askLocked(p wire.Purpose, req any) (a sfcdAnswer, err error) {
	e.unlocked(func() {
		ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
		defer cancel()
		a, err = e.askSFCD(ctx, p, req)
	})
	return a, err
}

// hook asks sfcd one purpose 36 step and decodes the answer into reply.
// The caller holds e.mu.
func (e *Engine) hook(req any, reply any) error {
	a, err := e.askLocked(sfcp.EngineNetwork, req)
	if err != nil {
		return err
	}
	closeFDs(a.FDs)
	return a.decode(reply)
}

// hookNetworkCreate asks create for a new sfc network n (not yet in
// e.networks) and keeps the bridge device and MTU sfcd names.
func (e *Engine) hookNetworkCreate(n *netw) error {
	q := hookCreate{Request: e.envelopeLocked("create"), NetworkID: n.ID, Name: n.Name, Labels: n.Labels, Options: n.Options, IPAM: []hookIPAM{}}
	for _, c := range n.IPAM.Config {
		p := hookIPAM{Subnet: c.Subnet.String()}
		if c.Gateway.IsValid() {
			p.Gateway = c.Gateway.String()
		}
		q.IPAM = append(q.IPAM, p)
	}
	var a struct {
		engine.Reply
		Bridge string
		MTU    int
	}
	if err := e.hook(q, &a); err != nil {
		return fmt.Errorf("sfc network create: %w", err)
	}
	if a.Bridge == "" {
		return fmt.Errorf("sfc network create: sfcd named no bridge")
	}
	n.Bridge, n.MTU = a.Bridge, a.MTU
	return nil
}

// hookNetworkCreated tells sfcd the device is up.
func (e *Engine) hookNetworkCreated(n *netw) error {
	q := hookCreated{Request: e.envelopeLocked("created"), NetworkID: n.ID, Name: n.Name, Labels: n.Labels, Bridge: n.Bridge, MTU: n.MTU, Gateway: []string{}}
	for _, c := range n.IPAM.Config {
		if c.Gateway.IsValid() {
			q.Gateway = append(q.Gateway, c.Gateway.String())
		} else if gw, ok := n.gateway(); ok {
			q.Gateway = append(q.Gateway, gw.String())
		}
	}
	return e.hook(q, nil)
}

func (e *Engine) hookNetworkDelete(n *netw) error {
	return e.hook(hookDelete{Request: e.envelopeLocked("delete"), NetworkID: n.ID, Name: n.Name, Labels: n.Labels}, nil)
}

// hookJoin asks join for c's endpoint on each sfc network in names (all
// of c's when nil). A network sfcd refuses fails the start or connect.
func (e *Engine) hookJoin(c *ctr, names []string) error {
	for _, name := range e.sfcEndpoints(c, names) {
		n, es := e.lookupNetwork(name), c.Networks[name]
		_, key := c.sandboxOf()
		q := hookJoin{Request: e.envelopeLocked("join"), NetworkID: n.ID, Endpoint: es.EndpointID, ContainerID: c.ID, ContainerName: strings.TrimPrefix(c.Name, "/"), ContainerLabels: c.Config.Labels, Addresses: addressesOf(es.IPAddress.String(), es.IPPrefixLen), MAC: es.MacAddress.String(), SandboxKey: key}
		if q.ContainerLabels == nil {
			q.ContainerLabels = map[string]string{}
		}
		var a struct {
			engine.Reply
			Allow   bool
			MTU     int
			Routes  []struct{ Destination, NextHop string }
			Sysctls map[string]string
		}
		if err := e.hook(q, &a); err != nil {
			return fmt.Errorf("sfc network %s join: %w", name, err)
		}
		if !a.Allow {
			return fmt.Errorf("sfc network %s join: sfcd did not allow it", name)
		}
	}
	return nil
}

// hookLeave tells sfcd c left its sfc networks in names (all when nil).
func (e *Engine) hookLeave(c *ctr, names []string) {
	for _, name := range e.sfcEndpoints(c, names) {
		n, es := e.lookupNetwork(name), c.Networks[name]
		_ = e.hook(hookLeave{Request: e.envelopeLocked("leave"), NetworkID: n.ID, Endpoint: es.EndpointID, ContainerID: c.ID, Addresses: addressesOf(es.IPAddress.String(), es.IPPrefixLen)}, nil)
	}
}

// sfcEndpoints is the names, of those given (all of c's when nil), of the
// sfc networks c has an endpoint on, sorted.
func (e *Engine) sfcEndpoints(c *ctr, names []string) []string {
	if names == nil {
		for name := range c.Networks {
			names = append(names, name)
		}
	}
	var out []string
	for _, name := range names {
		if n := e.lookupNetwork(name); n != nil && n.Driver == sfcDriver && c.Networks[name] != nil {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func addressesOf(ip string, bits int) []string {
	if ip == "" || ip == "invalid IP" {
		return []string{}
	}
	return []string{fmt.Sprintf("%s/%d", ip, bits)}
}

// envelopeLocked is envelope for a caller that holds e.mu.
func (e *Engine) envelopeLocked(op string) engine.Request {
	return engine.Request{Schema: 1, Op: op, OpID: newOpID(), BootID: e.boot}
}
