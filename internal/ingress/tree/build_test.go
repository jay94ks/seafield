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
