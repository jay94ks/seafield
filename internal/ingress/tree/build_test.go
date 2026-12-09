// SPDX-License-Identifier: Apache-2.0

package tree

import "testing"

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
	tr.Slots[id] = Slot{ID: id, Address: a, Kind: SlotBalance, Entries: []Entry{{ID: name, Target: Target{Kind: TargetApp, Name: name}}}}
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
		{"shop.example.com", 443, "/api", ""},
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
