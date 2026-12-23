// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"strings"
	"testing"
)

func addr(t *testing.T, s string) Address {
	t.Helper()
	a, err := ParseAddress(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func put(t *testing.T, tr Tree, s string, name string) string {
	t.Helper()
	a := addr(t, s)
	id := SlotID(a, false, "")
	tr.Slots[id] = Slot{ID: id, Address: a, Owner: Owner{Kind: OwnerCluster}, Kind: SlotBalance, Entries: []Entry{{ID: name, Target: Target{Kind: TargetApp, Name: name}}}}
	return id
}

// The nine requests of the design's example diagram.
func TestMatchExample(t *testing.T) {
	tr := Tree{Points: map[string]Point{}, Slots: map[string]Slot{}}
	d := Address{Host: "shop.example.com"}
	tr.Points[PointID(PointHost, d)] = Point{ID: PointID(PointHost, d), Kind: PointHost, Address: d, Domain: true, Aliases: []string{"www"}}
	slots := map[string]string{
		"admin":  put(t, tr, "shop.example.com:8443/", "admin"),
		"acme":   put(t, tr, "shop.example.com/.well-known/acme-challenge", "acme"),
		"web":    put(t, tr, "shop.example.com/*", "web"),
		"api-v1": put(t, tr, "shop.example.com/api/v1", "api-v1"),
		"api-v2": put(t, tr, "shop.example.com/api/v2", "api-v2"),
		"redir":  put(t, tr, "shop.example.com/api/v?", "redir"),
	}
	v := Build(tr)
	cases := []struct {
		host string
		port uint16
		path string
		want string
	}{
		{"shop.example.com", 443, "/", "web"},
		{"www.shop.example.com", 443, "/cart", "web"},
		{"shop.example.com", 8443, "/users", "admin"},
		{"shop.example.com", 443, "/api/v2/items", "api-v2"},
		{"shop.example.com", 443, "/api/v3", "redir"},
		{"shop.example.com", 443, "/api/v1/x", "api-v1"},
		{"shop.example.com", 80, "/.well-known/acme-challenge/tok", "acme"},
		{"shop.example.com", 443, "/apix", "web"},
		{"shop.example.com", 443, "/api", "web"},
		{"other.example.com", 443, "/", ""},
	}
	for _, c := range cases {
		m := v.Match(c.host, c.port, c.path)
		want := slots[c.want]
		if m.Slot != want {
			t.Errorf("%s:%d%s = %q, want %s (%q) chain %v", c.host, c.port, c.path, m.Slot, c.want, want, m.Chain)
		}
	}
	if m := v.Match("shop.example.com", 443, "/api/v2/items"); m.Rest != "/items" {
		t.Errorf("rest %q", m.Rest)
	}
}

// A lone path is one slot; a second path splits at the common prefix and
// the slots keep their IDs.
func TestSplitAndMerge(t *testing.T) {
	tr := Tree{Points: map[string]Point{}, Slots: map[string]Slot{}}
	d := Address{Host: "my-domain.com"}
	tr.Points[PointID(PointHost, d)] = Point{ID: PointID(PointHost, d), Kind: PointHost, Address: d, Domain: true}
	v1 := put(t, tr, "api.shop.my-domain.com/api/v1", "v1")
	v := Build(tr)
	root := v.Nodes[v.Domains["my-domain.com"]]
	if _, ok := root.Named["api.shop"]; !ok || len(root.Named) != 1 {
		t.Fatalf("host not compressed: %v", root.Named)
	}
	host := v.Nodes[root.Named["api.shop"]]
	pathRoot := v.Nodes[v.Nodes[host.Ports[""]].Path]
	if pathRoot.Named["api/v1"] != v1 {
		t.Fatalf("lone path: %v", pathRoot.Named)
	}
	v2 := put(t, tr, "api.shop.my-domain.com/api/v2", "v2")
	put(t, tr, "www.shop.my-domain.com/", "www")
	v = Build(tr)
	root = v.Nodes[v.Domains["my-domain.com"]]
	shop := v.Nodes[root.Named["shop"]]
	if shop == nil || len(shop.Named) != 2 {
		t.Fatalf("host split at shop: %v", root.Named)
	}
	host = v.Nodes[shop.Named["api"]]
	pathRoot = v.Nodes[v.Nodes[host.Ports[""]].Path]
	api := v.Nodes[pathRoot.Named["api"]]
	if api == nil || api.Named["v1"] != v1 || api.Named["v2"] != v2 {
		t.Fatalf("split at /api: %v", pathRoot.Named)
	}
	// a target slot at a split point becomes the branch's fallback
	self := put(t, tr, "api.shop.my-domain.com/api", "self")
	v = Build(tr)
	if m := v.Match("api.shop.my-domain.com", 443, "/api/zz"); m.Slot != self {
		t.Fatalf("self fallback: %q", m.Slot)
	}
}

// A certificate key goes only to a node that serves the host on a
// secured port: with no Placement, a committed gateway listening on 443 of
// the default group; with a Placement, a node it names (even a node.yaml
// gateway the cluster has no record of). The runtime answers by the same
// Placed judgment.
func TestCertificateHolderAndPlacement(t *testing.T) {
	tr := Tree{Points: map[string]Point{}, Slots: map[string]Slot{}}
	for _, h := range []string{"shop.example.com", "plain.example.com", "placed.example.com"} {
		d := Address{Host: h}
		tr.Points[PointID(PointHost, d)] = Point{ID: PointID(PointHost, d), Kind: PointHost, Address: d, Domain: true}
	}
	placed := Address{Host: "placed.example.com"}
	p := tr.Points[PointID(PointHost, placed)]
	p.Placement = []Place{{Node: "jay2", Gateway: "external"}}
	tr.Points[p.ID] = p
	put(t, tr, "shop.example.com/", "web")
	put(t, tr, "plain.example.com:8080/", "web")
	put(t, tr, "placed.example.com/", "web")
	v := Build(tr)
	tls := map[string][]uint16{"external": {80, 443}}
	for _, c := range []struct {
		host, node string
		gateways   map[string][]uint16
		want       bool
	}{
		{"shop.example.com", "vps1", tls, true},
		{"shop.example.com", "vps1", nil, false},                                   // no gateway
		{"shop.example.com", "vps1", map[string][]uint16{"external": {80}}, false}, // port mismatch
		{"plain.example.com", "vps1", map[string][]uint16{"local": {8080}}, false}, // not secured
		{"other.example.com", "vps1", tls, false},
		{"placed.example.com", "vps1", tls, false}, // outside the Placement
		{"placed.example.com", "jay2", nil, true},  // named node, node.yaml gateway
	} {
		if v.CertificateHolder(c.host, c.node, c.gateways) != c.want {
			t.Error(c)
		}
	}
	m := v.Match("placed.example.com", 443, "/")
	if !v.Placed(m, "jay2", "external") || v.Placed(m, "jay2", "local") || v.Placed(m, "vps1", "external") || !v.Placed(v.Match("shop.example.com", 443, "/"), "vps1", "local") {
		t.Fatal("runtime placement judgment")
	}
}

// /.seafield is Seafield's own static path: Apply refuses an op at or
// under it for an actor with ReserveSeafield (every entry, 0.1.0
// baseline), while addresses and stored trees with it stay valid
// (older builds accepted them).
func TestSeafieldPathReserved(t *testing.T) {
	admin := Actor{Owner: Owner{Kind: OwnerCluster}, Admin: true}
	base, err := Apply(Tree{}, admin, []Op{{Op: OpDomainAdd, Address: "a.test", Value: []byte(`{}`)}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	slot := func(addr string) []Op {
		return []Op{{Op: OpSlotAdd, Address: addr, Value: []byte(`{"Kind":"static","Static":{"Status":200,"ContentType":"text/plain","Body":"eA=="}}`)}}
	}
	reserve := admin
	reserve.ReserveSeafield = true
	for _, s := range []string{"a.test/.seafield", "a.test/.seafield/", "a.test/.seafield/img", "a.test:443/.seafield/x/y"} {
		if _, err := ParseAddress(s); err != nil {
			t.Fatal("address no longer parses", s, err)
		}
		if _, err := Apply(base.Tree, reserve, slot(s), 2); CodeOf(err) != CodeMappableReserved {
			t.Fatal("slot under /.seafield accepted", s, err)
		}
		r, err := Apply(base.Tree, admin, slot(s), 2)
		if err != nil {
			t.Fatal("older entry no longer applies", s, err)
		}
		if err = Validate(r.Tree); err != nil {
			t.Fatal("stored tree no longer valid", s, err)
		}
	}
	for _, s := range []string{"a.test/.seafieldx", "a.test/x/.seafield"} {
		if _, err := Apply(base.Tree, reserve, slot(s), 2); err != nil {
			t.Fatal(s, err)
		}
	}
}

// The key of a certificate goes to a node that serves ANY host the
// certificate covers, not only the host of the handshake: a wildcard used by
// two hosts on different nodes, and a registry host on its own port next to a
// host on 443 (the registry host's handshake on 443 used to be refused with
// TLS alert 80 on a node serving only the other host).
func TestCertificateHolderForAnyCoveredHost(t *testing.T) {
	tr := Tree{Points: map[string]Point{}, Slots: map[string]Slot{}}
	for _, h := range []string{"a.example.com", "b.example.com", "reg.example.com", "other.test"} {
		d := Address{Host: h}
		tr.Points[PointID(PointHost, d)] = Point{ID: PointID(PointHost, d), Kind: PointHost, Address: d, Domain: true}
	}
	for host, node := range map[string]string{"a.example.com": "node-a", "b.example.com": "node-b"} {
		id := PointID(PointHost, Address{Host: host})
		p := tr.Points[id]
		p.Placement = []Place{{Node: node}}
		tr.Points[id] = p
		put(t, tr, host+"/", "web")
	}
	put(t, tr, "other.test/", "web")
	// the registry host lives on 5443 only; node-r runs it
	reg := Address{Host: "reg.example.com", Ports: []uint16{5443}, Path: "/"}
	tr.Points[PointID(PointPort, reg)] = Point{ID: PointID(PointPort, reg), Kind: PointPort, Address: reg, Ports: []Port{{Number: 5443, Secured: true}}}
	rid := PointID(PointHost, Address{Host: "reg.example.com"})
	p := tr.Points[rid]
	p.Placement = []Place{{Node: "node-r"}}
	tr.Points[rid] = p
	put(t, tr, "reg.example.com:5443/", "registry")
	v := Build(tr)
	wildcard := func(h string) bool { return strings.HasSuffix(h, ".example.com") }
	for _, c := range []struct {
		covers     func(string) bool
		node, host string
		want       bool
	}{
		{wildcard, "node-a", "b.example.com", true}, // holds it for a.example.com
		{wildcard, "node-b", "a.example.com", true},
		{wildcard, "node-r", "a.example.com", true}, // the registry node serves reg on 5443
		{wildcard, "node-c", "a.example.com", false},
		{func(h string) bool { return h == "nothing.test" }, "node-a", "nothing.test", false},
	} {
		if v.CertificateHolderFor(c.covers, c.node, map[string][]uint16{}) != c.want {
			t.Error(c.node, c.host, c.want)
		}
	}
	// an unplaced host is served by the node's committed 443 gateway
	if !v.CertificateHolderFor(func(h string) bool { return h == "other.test" }, "node-a", map[string][]uint16{"external": {443}}) {
		t.Fatal("gateway node lost the key")
	}
	// the handshake host alone still decides nothing for another node
	if v.CertificateHolder("a.example.com", "node-b", nil) {
		t.Fatal("per-host judgment changed")
	}
}

// SlotPlacement is Placement by slot id: the nearest Placement on the slot's
// point or above it, child to parent, nil without one.
func TestSlotPlacementFollowsTheNearestPointAboveTheSlot(t *testing.T) {
	tr := Tree{Points: map[string]Point{}, Slots: map[string]Slot{}}
	for _, h := range []string{"placed.example.com", "free.example.com"} {
		d := Address{Host: h}
		tr.Points[PointID(PointHost, d)] = Point{ID: PointID(PointHost, d), Kind: PointHost, Address: d, Domain: true}
	}
	id := PointID(PointHost, Address{Host: "placed.example.com"})
	p := tr.Points[id]
	p.Placement = []Place{{Node: "vps-1"}}
	tr.Points[id] = p
	placed := put(t, tr, "placed.example.com/api", "web")
	free := put(t, tr, "free.example.com/api", "web")
	v := Build(tr)
	if got := v.SlotPlacement(placed); len(got) != 1 || got[0].Node != "vps-1" {
		t.Fatalf("placed slot: %v", got)
	}
	if got := v.SlotPlacement(free); got != nil {
		t.Fatalf("free slot: %v", got)
	}
	if got := v.SlotPlacement("nope"); got != nil {
		t.Fatalf("unknown slot: %v", got)
	}
}

// A registered domain's apex that no route names (novelnote.zip): the node's
// committed secured gateway may hold its key; a name under it, an unregistered
// name and a node outside the domain's Placement may not.
func TestCertificateHolderDomainApexWithoutRoute(t *testing.T) {
	tr := Tree{Points: map[string]Point{}, Slots: map[string]Slot{}}
	for _, h := range []string{"novelnote.zip", "placed.zip"} {
		d := Address{Host: h}
		tr.Points[PointID(PointHost, d)] = Point{ID: PointID(PointHost, d), Kind: PointHost, Address: d, Domain: true}
	}
	placed := tr.Points[PointID(PointHost, Address{Host: "placed.zip"})]
	placed.Placement = []Place{{Node: "jay2"}}
	tr.Points[placed.ID] = placed
	v := Build(tr)
	tls := map[string][]uint16{"external": {80, 443}}
	for _, c := range []struct {
		host, node string
		gateways   map[string][]uint16
		want       bool
	}{
		{"novelnote.zip", "vps1", tls, true},
		{"NovelNote.zip.", "vps1", tls, true},
		{"novelnote.zip", "vps1", nil, false},                                   // no gateway
		{"novelnote.zip", "vps1", map[string][]uint16{"external": {80}}, false}, // not a secured port
		{"www.novelnote.zip", "vps1", tls, true},                                // one label under it
		{"a.www.novelnote.zip", "vps1", tls, true},                              // any depth
		{"8bt.xyz", "vps1", tls, false},                                         // not registered
		{"placed.zip", "vps1", tls, false},                                      // outside the Placement
		{"placed.zip", "jay2", tls, true},
	} {
		if v.CertificateHolderDomain(c.host, c.node, c.gateways) != c.want {
			t.Error(c)
		}
	}
	// The cert is for the apex and the wildcard: it covers the apex.
	covers := func(h string) bool { return h == "novelnote.zip" || strings.HasSuffix(h, ".novelnote.zip") }
	if !v.CertificateHolderForDomains(covers, "vps1", tls) || v.CertificateHolderForDomains(covers, "vps1", nil) {
		t.Fatal("a certificate covering a registered apex")
	}
	if v.CertificateHolder("novelnote.zip", "vps1", tls) {
		t.Fatal("the route-bound judgment must stay as it was")
	}
	if !v.RegisteredHost("novelnote.zip") || !v.RegisteredHost("www.novelnote.zip") || !v.RegisteredHost("a.www.novelnote.zip") || v.RegisteredHost("8bt.xyz") || v.RegisteredHost("zip") {
		t.Fatal("a registered domain or any name under it, nothing else")
	}
}

// A name deep under a registered domain (my.stg.novelnote.zip) is judged by the
// nearest host point at or above it: a delegated host's own Placement limits
// who holds the key; a requested (Pending) or disabled point limits nothing.
func TestCertificateHolderDomainDeepNames(t *testing.T) {
	tr := Tree{Points: map[string]Point{}, Slots: map[string]Slot{}}
	host := func(h string, f func(*Point)) {
		a := Address{Host: h}
		p := Point{ID: PointID(PointHost, a), Kind: PointHost, Address: a, Domain: h == "novelnote.zip"}
		if f != nil {
			f(&p)
		}
		tr.Points[p.ID] = p
	}
	host("novelnote.zip", nil)
	host("stg.novelnote.zip", func(p *Point) { p.Placement = []Place{{Node: "jay2"}} })
	host("api.stg.novelnote.zip", func(p *Point) { p.Pending, p.Placement = true, []Place{{Node: "vps1"}} })
	host("files.stg.novelnote.zip", func(p *Point) { p.Disabled, p.Placement = &Disabled{Hold: 1}, []Place{{Node: "vps1"}} })
	host("free.novelnote.zip", nil)
	host("off.novelnote.zip", func(p *Point) { p.Disabled, p.Placement = &Disabled{Hold: 1}, []Place{{Node: "jay2"}} })
	host("stg2.novelnote.zip", func(p *Point) { p.Placement = []Place{{Node: "jay2"}} })
	host("files.stg2.novelnote.zip", func(p *Point) { p.Disabled, p.Placement = &Disabled{Hold: 1}, []Place{{Node: "vps1"}} })
	v := Build(tr)
	tls := map[string][]uint16{"external": {443}}
	for _, c := range []struct {
		host, node string
		gateways   map[string][]uint16
		want       bool
	}{
		{"my.stg.novelnote.zip", "jay2", tls, true},  // the delegated host's Placement names it
		{"my.stg.novelnote.zip", "vps1", tls, false}, // a node outside that Placement
		{"my.stg.novelnote.zip", "jay2", nil, false}, // not a gateway
		{"a.b.my.stg.novelnote.zip", "jay2", tls, true},
		{"api.stg.novelnote.zip", "vps1", tls, false},    // Pending widens nothing
		{"api.stg.novelnote.zip", "jay2", tls, true},     // the enclosing Placement still holds
		{"files.stg.novelnote.zip", "vps1", tls, false},  // disabled widens nothing
		{"files.stg.novelnote.zip", "jay2", tls, false},  // outside the disabled point's own Placement too
		{"files.stg2.novelnote.zip", "vps1", tls, false}, // disabled on vps1 under stg2 on jay2: neither
		{"files.stg2.novelnote.zip", "jay2", tls, false},
		{"x.off.novelnote.zip", "jay2", tls, true}, // disabled on jay2 with an unplaced domain: only jay2
		{"x.off.novelnote.zip", "vps1", tls, false},
		{"x.free.novelnote.zip", "vps1", tls, true}, // no Placement anywhere: any gateway node
		{"x.free.novelnote.zip", "vps1", nil, false},
		{"x.other.zip", "vps1", tls, false}, // unregistered
	} {
		if v.CertificateHolderDomain(c.host, c.node, c.gateways) != c.want {
			t.Error(c)
		}
	}
}
