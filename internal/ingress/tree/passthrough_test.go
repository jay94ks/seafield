// SPDX-License-Identifier: Apache-2.0

package tree

import "testing"

func passOp(address string) Op {
	return Op{Op: OpRoutableSet, Address: address, Value: mustJSON(RoutableValue{Kind: PointPort, Routable: &RoutableRef{Kind: "ingress/tls-passthrough:v1", Resolved: "ingress/tls-passthrough:v1"}})}
}

// A host's one port is passed through with a point and the slot at it, under
// the same domain ownership as any host.
func TestPassthroughIsAHostOnOnePort(t *testing.T) {
	tr := base(t)
	tr = must(t, tr, team, Op{Op: OpSlotAdd, Address: "db.example.com:443", Value: val(t, lb("db"))}, passOp("db.example.com:443"))
	if len(tr.Slots) != 1 || len(tr.Points) == 0 {
		t.Fatal(tr)
	}
	// Another tenant cannot take a host it does not own.
	rival := Actor{Owner: Owner{Kind: OwnerTenant, Tenant: "rival"}}
	if _, err := Apply(base(t), rival, []Op{passOp("db.example.com:443")}, 1); err == nil {
		t.Fatal("a tenant took a host it does not own")
	}
	// The same host on another port may still terminate TLS here.
	tr = must(t, tr, team, Op{Op: OpSlotAdd, Address: "db.example.com:8443/api", Value: val(t, lb("web"))})
	if len(tr.Slots) != 2 {
		t.Fatal(tr.Slots)
	}
}

// A host on a port is either passed through or terminated here.
func TestPassthroughRefusesWhatWouldBeTerminatedOnTheSamePort(t *testing.T) {
	pass := must(t, base(t), team, Op{Op: OpSlotAdd, Address: "db.example.com:443", Value: val(t, lb("db"))}, passOp("db.example.com:443"))
	for name, op := range map[string]Op{
		"a path under it":             {Op: OpSlotAdd, Address: "db.example.com:443/api", Value: val(t, lb("web"))},
		"a slot on the default ports": {Op: OpSlotAdd, Address: "db.example.com", Value: val(t, lb("web"))},
	} {
		if _, err := Apply(pass, team, []Op{op}, 2); CodeOf(err) != CodeHostConflict {
			t.Errorf("%s: %v", name, err)
		}
	}
	// And the other way round: a passthrough point where TLS is terminated.
	term := must(t, base(t), team, Op{Op: OpSlotAdd, Address: "db.example.com:443/api", Value: val(t, lb("web"))})
	if _, err := Apply(term, team, []Op{passOp("db.example.com:443")}, 2); CodeOf(err) != CodeHostConflict {
		t.Errorf("a terminated host was passed through: %v", err)
	}
	defaults := must(t, base(t), team, Op{Op: OpSlotAdd, Address: "db.example.com", Value: val(t, lb("web"))})
	if _, err := Apply(defaults, team, []Op{passOp("db.example.com:443")}, 2); CodeOf(err) != CodeHostConflict {
		t.Errorf("a host on the default ports was passed through: %v", err)
	}
}

func TestPassthroughSitsOnAPortPointOnly(t *testing.T) {
	tr := base(t)
	for name, op := range map[string]Op{
		"a host point":    {Op: OpRoutableSet, Address: "db.example.com", Value: mustJSON(RoutableValue{Kind: PointHost, Routable: &RoutableRef{Kind: "ingress/tls-passthrough:v1", Resolved: "ingress/tls-passthrough:v1"}})},
		"a path point":    {Op: OpRoutableSet, Address: "db.example.com:443/x", Value: mustJSON(RoutableValue{Kind: PointPath, Routable: &RoutableRef{Kind: "ingress/tls-passthrough:v1", Resolved: "ingress/tls-passthrough:v1"}})},
		"two ports":       passOp("db.example.com:443,8443"),
		"an L4 seat":      {Op: OpRoutableSet, Address: "tcp://node-b:5432", Value: mustJSON(RoutableValue{Kind: PointTCP, Routable: &RoutableRef{Kind: "ingress/tls-passthrough:v1", Resolved: "ingress/tls-passthrough:v1"}})},
		"a tcp kind here": {Op: OpRoutableSet, Address: "db.example.com:443", Value: mustJSON(RoutableValue{Kind: PointPort, Routable: &RoutableRef{Kind: "ingress/tcp:v1", Resolved: "ingress/tcp:v1"}})},
	} {
		if _, err := Apply(tr, team, []Op{op}, 2); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A match of the seat's host on its port is passed through; the same host's
// other ports, and hosts without a seat, are not.
func TestViewPassthroughNamesTheSeatOfAMatch(t *testing.T) {
	tr := must(t, base(t), team,
		Op{Op: OpSlotAdd, Address: "db.example.com:443", Value: val(t, lb("db"))}, passOp("db.example.com:443"),
		Op{Op: OpSlotAdd, Address: "web.example.com", Value: val(t, lb("web"))},
		Op{Op: OpSlotAdd, Address: "db.example.com:8443/api", Value: val(t, lb("web"))})
	v := Build(tr)
	if addr, ok := v.Passthrough(v.Match("db.example.com", 443, "/")); !ok || addr != "db.example.com:443" {
		t.Fatalf("the seat: %q %v", addr, ok)
	}
	if addr, ok := v.Passthrough(v.Match("DB.example.com.", 443, "/")); !ok || addr != "db.example.com:443" {
		t.Fatalf("the seat by another spelling: %q %v", addr, ok)
	}
	for name, m := range map[string]Match{
		"another port of the host": v.Match("db.example.com", 8443, "/api"),
		"a terminated host":        v.Match("web.example.com", 443, "/"),
		"an unknown host":          v.Match("nobody.example.com", 443, "/"),
	} {
		if addr, ok := v.Passthrough(m); ok {
			t.Errorf("%s: passed through as %q", name, addr)
		}
	}
}
