// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

var specTreeRevision atomic.Uint64

// routeSpecsViaTree installs a tree that sends each Route of the Specs to
// its app on the gateway port, as the app's Auto slots would, and opens
// the tree gate. Tests keep writing Routes on their Specs to say where
// requests go; the ingress itself reads only the tree.
func routeSpecsViaTree(t *testing.T, m *Manager, ports []uint16, specs ...Spec) tree.Tree {
	t.Helper()
	var ops []tree.Op
	hosts := map[string]bool{}
	slots := map[string]int{}
	for _, port := range ports {
		p := strconv.Itoa(int(port))
		for _, s := range specs {
			for _, r := range s.Routes {
				if !hosts[r.Host] {
					hosts[r.Host] = true
					ops = append(ops, treeOp(t, tree.OpDomainAdd, r.Host, tree.DomainValue{}))
				}
				path := r.Prefix
				if path != "/" {
					path = strings.TrimSuffix(path, "/")
				}
				address := r.Host + ":" + p + path
				entry := tree.Entry{ID: "e-" + s.App + "-" + r.ID, Target: tree.Target{Kind: tree.TargetApp, Tenant: s.Tenant, Name: s.App, Service: r.Service}}
				if r.Balance != nil {
					entry.Target.Balance, _ = json.Marshal(r.Balance)
				}
				if at, ok := slots[address]; ok {
					var v tree.SlotValue
					_ = json.Unmarshal(ops[at].Value, &v)
					v.Entries = append(v.Entries, entry)
					ops[at] = treeOp(t, tree.OpSlotAdd, address, v)
					continue
				}
				slots[address] = len(ops)
				slot := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{entry}}
				if r.Limits != nil {
					slot.Limits, _ = json.Marshal(r.Limits)
				}
				ops = append(ops, treeOp(t, tree.OpSlotAdd, address, slot))
			}
		}
	}
	tr := treeApply(t, tree.Tree{}, ops...)
	m.SetTree(specTreeRevision.Add(1), tr, treeTestResolver)
	m.OpenTree()
	return tr
}

// serveDirect stands a local gateway on every own listener address of the
// Specs (an instance owns no socket now) and routes the Specs' Routes on
// those ports through the tree. Call it once per manager, before
// Reconcile. A Spec without Tenant and App gets test ones: tree targets
// name both. It returns the first listener's address.
func serveDirect(t *testing.T, m *Manager, specs ...*Spec) netip.AddrPort {
	t.Helper()
	var listeners []Listener
	var addresses []netip.Addr
	var ports []uint16
	seen := map[string]bool{}
	values := make([]Spec, 0, len(specs))
	for n, s := range specs {
		if s.App == "" {
			s.Tenant, s.App = "tenant", "app-"+strconv.Itoa(n+1)
		}
		values = append(values, *s)
		for _, x := range s.Listeners {
			if x.Shared != "" || seen[x.Address] {
				continue
			}
			seen[x.Address] = true
			a := netip.MustParseAddrPort(x.Address)
			x.ID = "direct-" + strconv.Itoa(len(listeners)+1)
			listeners = append(listeners, x)
			if !slices.Contains(addresses, a.Addr()) {
				addresses = append(addresses, a.Addr())
			}
			ports = append(ports, a.Port())
		}
	}
	if err := m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: addresses, Ports: ports, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}, Listeners: listeners}}, nil); err != nil {
		t.Fatal(err)
	}
	routeSpecsViaTree(t, m, ports, values...)
	return netip.MustParseAddrPort(listeners[0].Address)
}

// tlsTreeFor gives the bare Manager a TLS gateway on :443 and a tree whose
// slots send each host there to the Spec's app, so the Spec's certificate
// observations cover those hosts.
func tlsTreeFor(t *testing.T, m *Manager, s *Spec, hosts ...string) {
	t.Helper()
	if s.App == "" {
		s.Tenant, s.App = "tenant", "app"
	}
	if len(s.Services) == 0 {
		s.Services = []Service{{ID: "web"}}
	}
	if m.gateways == nil {
		m.gateways = map[string]*sharedGateway{}
	}
	m.gateways["tls"] = &sharedGateway{manager: m, kind: "local", definition: Listener{ID: "tls", Address: "127.0.0.1:443", TLS: true}}
	var ops []tree.Op
	for _, h := range hosts {
		ops = append(ops, treeOp(t, tree.OpDomainAdd, h, tree.DomainValue{}), treeOp(t, tree.OpSlotAdd, h+":443/", tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: s.Tenant, Name: s.App, Service: s.Services[0].ID}}}}))
	}
	m.tree.Store(&treeRouter{view: tree.Build(treeApply(t, tree.Tree{}, ops...)), appOf: treeTestResolver})
}
