// SPDX-License-Identifier: Apache-2.0

package netpolicy

import (
	"errors"
	"net/netip"
	"slices"
	"testing"
)

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestParseCanonicalForms(t *testing.T) {
	for _, c := range []struct {
		g     Grammar
		level Level
		list  List
		in    string
		want  string
	}{
		{DNS, App, Allow, "1.1.1.1", "1.1.1.1:53"},
		{DNS, App, Allow, "1.1.1.1:5353", "1.1.1.1:5353"},
		{DNS, App, Allow, "2606:4700:4700::1111", "[2606:4700:4700::1111]:53"},
		{DNS, App, Deny, "1.1.1.1", "1.1.1.1"},
		{DNS, App, Deny, "8.8.0.0/16", "8.8.0.0/16"},
		{DNS, Tenant, Deny, "server", "server"},
		{DNS, Cluster, Allow, "server", "server"},
		{Egress, App, Allow, "API.Example.COM.", "api.example.com"},
		{Egress, Tenant, Allow, "*.example.com", "*.example.com"},
		{Egress, Tenant, Allow, "bücher.example", "xn--bcher-kva.example"},
		{Egress, Cluster, Allow, "0.0.0.0/0", "0.0.0.0/0"},
		{Egress, Cluster, Allow, "192.168.1.0/24", "192.168.1.0/24"},
	} {
		e, err := c.g.Parse(c.level, c.list, c.in)
		if err != nil || e.String() != c.want {
			t.Errorf("Parse(%v %v %q) = %q, %v; want %q", c.level, c.list, c.in, e.String(), err, c.want)
			continue
		}
		back, err := c.g.Parse(c.level, c.list, e.String())
		if err != nil || back != e {
			t.Errorf("Parse(%q) does not read back: %v %v", e.String(), back, err)
		}
	}
}

func TestParseRefusals(t *testing.T) {
	for _, c := range []struct {
		g     Grammar
		level Level
		list  List
		in    string
		want  string
	}{
		{DNS, App, Allow, "dns.google", CodeInvalid},
		{DNS, Tenant, Allow, "server", CodeInvalid},
		{DNS, App, Allow, "127.0.0.53", CodeReserved},
		{DNS, App, Allow, "10.254.0.1", CodeReserved},
		{DNS, Tenant, Allow, "192.168.1.1", CodePrivate},
		{DNS, Network, Allow, "10.0.0.1", CodePrivate},
		{DNS, Cluster, Allow, "192.168.1.1", ""},
		{DNS, Cluster, Allow, "10.254.0.1", CodeReserved},
		{Egress, App, Allow, "198.51.100.0/24", CodeInvalid},
		{Egress, App, Allow, "203.0.113.10", CodeReserved},
		{Egress, App, Allow, "api.example.com:443", CodeInvalid},
		{Egress, App, Allow, "2001:4860::1", CodeInvalid},
		{Egress, App, Deny, "1.1.1.1", CodeInvalid},
		{Egress, Tenant, Allow, "10.0.0.0/8", CodePrivate},
		{Egress, Tenant, Allow, "10.0.0.1/8", CodeInvalid},
		{Egress, Tenant, Allow, "*.*.example.com", CodeInvalid},
		{Egress, Tenant, Allow, "localhost", CodeInvalid},
		{Egress, Network, Allow, "1.1.1.1", CodeInvalid},
		{Egress, Tenant, Deny, "10.0.0.0/8", ""},
	} {
		_, err := c.g.Parse(c.level, c.list, c.in)
		if code(err) != c.want {
			t.Errorf("Parse(%v %v %q) = %v; want %q", c.level, c.list, c.in, err, c.want)
		}
	}
}

func TestClassify(t *testing.T) {
	for in, want := range map[string]Class{
		"1.1.1.1": Public, "10.1.2.3": Private, "10.254.0.2": Reserved, "100.64.0.1": Private,
		"127.0.0.53": Reserved, "169.254.1.1": Reserved, "224.0.0.1": Reserved, "fd00::1": Private,
		"2001:db8::1": Reserved, "::ffff:10.0.0.1": Private, "2606:4700::1111": Public,
	} {
		if got := Classify(netip.MustParseAddr(in)); got != want {
			t.Errorf("Classify(%s) = %v, want %v", in, got, want)
		}
	}
	if got := ClassifyPrefix(netip.MustParsePrefix("0.0.0.0/0")); got != Public {
		t.Errorf("0.0.0.0/0 = %v", got)
	}
}

func TestNonPublicIPv4KeepsTheEgressList(t *testing.T) {
	want := prefixes("0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.0.2.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3")
	if got := NonPublicIPv4(); !slices.Equal(got, want) {
		t.Fatalf("NonPublicIPv4 = %v", got)
	}
}

func TestApplyDelta(t *testing.T) {
	rec := DefaultDNSCluster()
	rec, err := DNS.Apply(Cluster, rec, Change{Allow: &ListDelta{Add: []string{"1.1.1.1", "9.9.9.9:53"}}}, nil)
	if err != nil || !slices.Equal(rec.Allow, []string{"server", "1.1.1.1:53", "9.9.9.9:53"}) {
		t.Fatalf("add = %v %v", rec, err)
	}
	rec, err = DNS.Apply(Cluster, rec, Change{Allow: &ListDelta{Order: []string{"9.9.9.9", "server", "1.1.1.1:53"}}}, nil)
	if err != nil || !slices.Equal(rec.Allow, []string{"9.9.9.9:53", "server", "1.1.1.1:53"}) {
		t.Fatalf("order = %v %v", rec, err)
	}
	if _, err := DNS.Apply(Cluster, rec, Change{Allow: &ListDelta{Order: []string{"server"}}}, nil); code(err) != CodeInvalid {
		t.Fatalf("partial order = %v", err)
	}
	if _, err := DNS.Apply(Cluster, rec, Change{Allow: &ListDelta{Add: []string{"1.1.1.1"}}}, nil); code(err) != CodeInvalid {
		t.Fatalf("duplicate add = %v", err)
	}
	if _, err := DNS.Apply(Cluster, rec, Change{Allow: &ListDelta{Remove: []string{"8.8.8.8"}}}, nil); code(err) != CodeInvalid {
		t.Fatalf("stale remove = %v", err)
	}
	if _, err := DNS.Apply(Cluster, rec, Change{Allow: &ListDelta{Add: []string{"8.8.8.8", "8.8.4.4"}}}, nil); code(err) != CodeLimit {
		t.Fatalf("over limit = %v", err)
	}
	// A deny added in the same change refuses the add; an entry already in
	// the list stays when its deny is added later.
	if _, err := DNS.Apply(Cluster, rec, Change{Allow: &ListDelta{Add: []string{"8.8.8.8"}}, Deny: &ListDelta{Add: []string{"8.8.0.0/16"}}}, nil); code(err) != CodeDenied {
		t.Fatalf("add under own deny = %v", err)
	}
	rec, err = DNS.Apply(Cluster, rec, Change{Deny: &ListDelta{Add: []string{"1.1.1.1"}}}, nil)
	if err != nil || !slices.Contains(rec.Allow, "1.1.1.1:53") {
		t.Fatalf("later deny = %v %v", rec, err)
	}
	if _, err := Egress.Apply(Tenant, LevelRecord{}, Change{Allow: &ListDelta{Order: []string{"1.1.1.1"}}}, nil); code(err) != CodeInvalid {
		t.Fatalf("egress order = %v", err)
	}
}

func TestApplyRefusesWhatAnUpperLevelDenies(t *testing.T) {
	cluster := Layer{From: Origin{Level: Cluster}, Record: LevelRecord{Deny: []string{"1.1.1.1"}}}
	app := Layer{From: Origin{Level: App, Tenant: "t", App: "a"}, Record: LevelRecord{Deny: []string{"9.9.9.9"}}}
	_, err := DNS.Apply(Tenant, LevelRecord{}, Change{Allow: &ListDelta{Add: []string{"1.1.1.1:53"}}}, Denies(cluster))
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeDenied || e.DeniedBy == nil || e.DeniedBy.Level != Cluster {
		t.Fatalf("tenant add under cluster deny = %v", err)
	}
	// A lower level's deny does not refuse an upper level's add.
	if _, err := DNS.Apply(Tenant, LevelRecord{}, Change{Allow: &ListDelta{Add: []string{"9.9.9.9"}}}, Denies(cluster)); err != nil {
		t.Fatalf("tenant add denied only below = %v", err)
	}
	_ = app
}

func TestCombineOrdered(t *testing.T) {
	tenant := Origin{Level: Tenant, Tenant: "t"}
	app := Origin{Level: App, Tenant: "t", App: "a"}
	eff := Combine(Ordered,
		Layer{From: Origin{Level: Cluster}, Record: LevelRecord{Allow: []string{"server", "1.1.1.1:53"}}},
		Layer{From: tenant, Record: LevelRecord{Allow: []string{"9.9.9.9:53", "1.1.1.1:53"}, Deny: []string{"server"}}},
		Layer{From: app, Record: LevelRecord{Allow: []string{"8.8.8.8:53"}, Deny: []string{"9.9.0.0/16"}}},
	)
	var got []string
	for _, e := range eff.Entries {
		got = append(got, e.Entry.String()+"@"+e.From.Level.String())
	}
	if !slices.Equal(got, []string{"1.1.1.1:53@cluster", "8.8.8.8:53@app"}) {
		t.Fatalf("entries = %v", got)
	}
	if len(eff.Removed) != 2 || eff.Removed[0].Entry.Kind != Server || eff.Removed[0].DeniedBy != tenant || eff.Removed[1].DeniedBy != app {
		t.Fatalf("removed = %+v", eff.Removed)
	}
}

func TestCombineNetworkReplaceAndServer(t *testing.T) {
	cluster := Layer{From: Origin{Level: Cluster}, Record: LevelRecord{Allow: []string{"server"}, Deny: []string{"192.168.0.9"}}}
	eff := Combine(Ordered, cluster).ExpandServer([]netip.AddrPort{
		netip.MustParseAddrPort("192.168.0.1:53"), netip.MustParseAddrPort("192.168.0.9:53"),
	})
	if len(eff.Entries) != 1 || eff.Entries[0].Entry.String() != "192.168.0.1:53" || len(eff.Removed) != 1 {
		t.Fatalf("expand = %+v", eff)
	}
	own := Layer{From: Origin{Level: Network, Tenant: "t", Network: "n"}, Record: LevelRecord{Allow: []string{"9.9.9.9:53"}}, Replace: true}
	app := Layer{From: Origin{Level: App, Tenant: "t", App: "a"}, Record: LevelRecord{Allow: []string{"8.8.8.8:53"}}}
	eff = Combine(Ordered, cluster, own, app)
	if len(eff.Entries) != 2 || eff.Entries[0].Entry.String() != "9.9.9.9:53" || eff.Entries[1].Entry.String() != "8.8.8.8:53" {
		t.Fatalf("replace = %+v", eff.Entries)
	}
}

func TestCombineUnionAndDomainDeny(t *testing.T) {
	eff := Combine(Union,
		Layer{From: Origin{Level: Cluster}, Record: LevelRecord{Allow: []string{"0.0.0.0/0"}, Deny: []string{"*.bad.example"}}},
		Layer{From: Origin{Level: Tenant, Tenant: "t"}, Record: LevelRecord{Allow: []string{"api.example.com", "0.0.0.0/0"}, Deny: []string{"1.2.3.0/24"}}},
		Layer{From: Origin{Level: App, Tenant: "t", App: "a"}, Record: LevelRecord{Allow: []string{"x.bad.example", "1.2.3.4"}}},
	)
	var got []string
	for _, e := range eff.Entries {
		got = append(got, e.Entry.String())
	}
	if !slices.Equal(got, []string{"0.0.0.0/0", "api.example.com"}) || len(eff.Removed) != 2 {
		t.Fatalf("entries = %v removed = %+v", got, eff.Removed)
	}
	// 0.0.0.0/0 stays; the partial deny is applied per address.
	if _, ok := eff.Deny.Match(netip.MustParseAddrPort("1.2.3.9:0")); !ok {
		t.Fatal("range deny does not match an address")
	}
	if _, ok := eff.Deny.MatchName("a.b.bad.example"); !ok {
		t.Fatal("wildcard deny does not match a deeper name")
	}
}

func TestNormalizeApp(t *testing.T) {
	rec, err := DNS.Normalize(App, []string{"9.9.9.9", "1.1.1.1:53"}, []string{"8.8.8.8", "1.0.0.0/8"})
	if err != nil || !slices.Equal(rec.Allow, []string{"9.9.9.9:53", "1.1.1.1:53"}) || !slices.Equal(rec.Deny, []string{"1.0.0.0/8", "8.8.8.8"}) {
		t.Fatalf("normalize = %v %v", rec, err)
	}
	if _, err := DNS.Normalize(App, []string{"1.1.1.1", "1.1.1.1:53"}, nil); code(err) != CodeInvalid {
		t.Fatalf("duplicate = %v", err)
	}
	if _, err := Egress.Normalize(App, []string{"b.example.com", "a.example.com"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestHostResolvers(t *testing.T) {
	got := HostResolvers([]byte("nameserver 127.0.0.53\nnameserver 192.168.0.1\nnameserver ::ffff:192.168.0.1\nsearch lan\n"))
	if !slices.Equal(got, []netip.AddrPort{netip.MustParseAddrPort("192.168.0.1:53")}) {
		t.Fatalf("got %v", got)
	}
}

func TestCanonicalSkipsClasses(t *testing.T) {
	if !DNS.Canonical(App, Allow, "203.0.113.1:53") || DNS.Canonical(App, Allow, "1.1.1.1") || DNS.Canonical(Tenant, Allow, "server") || !DNS.Canonical(Tenant, Deny, "server") {
		t.Fatal("canonical")
	}
	if Egress.Canonical(App, Allow, "2001:4860::1") || !Egress.Canonical(App, Allow, "api.example.com") {
		t.Fatal("egress canonical")
	}
}

func TestStoredAndLenient(t *testing.T) {
	if err := DNS.Stored(Cluster, LevelRecord{Allow: []string{"server", "1.1.1.1:53"}, Deny: []string{"8.8.0.0/16", "9.9.9.9"}}); err != nil {
		t.Fatal(err)
	}
	// A stored private entry at the tenant level is a class question, not a
	// shape one: it stays readable.
	if err := DNS.Stored(Tenant, LevelRecord{Allow: []string{"10.0.0.1:53"}}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []LevelRecord{
		{Allow: []string{"1.1.1.1"}},
		{Allow: []string{"1.1.1.1:53", "1.1.1.1:53"}},
		{Deny: []string{"9.9.9.9", "8.8.8.8"}},
		{Allow: []string{"server"}, Deny: []string{"bad name!"}},
	} {
		if DNS.Stored(Cluster, bad) == nil {
			t.Fatal("accepted", bad)
		}
	}
	r := DNS.Lenient(App, []string{"10.0.0.1", "1.1.1.1"}, []string{"9.9.9.9", "nope!"})
	if !slices.Equal(r.Allow, []string{"1.1.1.1:53"}) || !slices.Equal(r.Deny, []string{"9.9.9.9"}) {
		t.Fatal(r)
	}
}

// Ubuntu with systemd-resolved names only the local stub in
// /etc/resolv.conf; the real upstreams come from resolved's own file.
func TestReadHostResolversFallsBackToResolved(t *testing.T) {
	files := map[string]string{
		"/etc/resolv.conf":                 "nameserver 127.0.0.53\noptions edns0 trust-ad\n",
		"/run/systemd/resolve/resolv.conf": "nameserver 192.168.1.1\nnameserver 1.1.1.1\n",
	}
	read := func(path string) ([]byte, error) {
		if v, ok := files[path]; ok {
			return []byte(v), nil
		}
		return nil, errors.New("missing")
	}
	got := ReadHostResolvers(read)
	if len(got) != 2 || got[0].String() != "192.168.1.1:53" || got[1].String() != "1.1.1.1:53" {
		t.Fatal(got)
	}
	// A system file with a real server wins, and nothing readable is empty.
	files["/etc/resolv.conf"] = "nameserver 9.9.9.9\n"
	if got := ReadHostResolvers(read); len(got) != 1 || got[0].String() != "9.9.9.9:53" {
		t.Fatal(got)
	}
	if got := ReadHostResolvers(func(string) ([]byte, error) { return nil, errors.New("missing") }); got != nil {
		t.Fatal(got)
	}
}
