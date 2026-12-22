// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/permit"
)

func TestL4AddressParsesAndRoundTrips(t *testing.T) {
	for _, in := range []string{"tcp://node-b:5432", "udp://node-b:51820"} {
		a, err := ParseAddress(in)
		if err != nil || !a.L4() || a.String() != in || a.Endpoint() != in || len(a.Ports) != 1 || a.Path != "/" || a.Host != "" {
			t.Fatal(in, a, err)
		}
		if n, err := a.Normal(); err != nil || n.String() != in {
			t.Fatal("not normal", in, n, err)
		}
	}
	for _, bad := range []string{"tcp://node-b", "tcp://node-b:0", "tcp://node-b:70000", "tcp://:5432", "tcp://Node B:5432", "udp://node-b:x", "tcp://node-b:80,443"} {
		if _, err := ParseAddress(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestL4AddressRules(t *testing.T) {
	ok := Address{Node: "node-b", Proto: ProtoTCP, Ports: []uint16{5432}, Path: "/"}
	if _, err := ok.Normal(); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]Address{
		"host with a node":          {Node: "node-b", Proto: ProtoTCP, Host: "db.example.com", Ports: []uint16{5432}},
		"two ports":                 {Node: "node-b", Proto: ProtoTCP, Ports: []uint16{5432, 5433}},
		"no port":                   {Node: "node-b", Proto: ProtoTCP},
		"a path":                    {Node: "node-b", Proto: ProtoUDP, Ports: []uint16{1}, Path: "/x"},
		"a node without a protocol": {Node: "node-b", Ports: []uint16{5432}},
		"a protocol without a node": {Proto: ProtoUDP, Ports: []uint16{5432}},
		"an unknown protocol":       {Node: "node-b", Proto: "sctp", Ports: []uint16{5432}},
		"a bad node":                {Node: "Node B", Proto: ProtoTCP, Ports: []uint16{5432}},
	} {
		if _, err := a.Normal(); err == nil || CodeOf(err) != CodeInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// tcp/443 and udp/443 of one node are two seats, and so are two nodes.
func TestL4SeatsDifferByNodeProtocolAndPort(t *testing.T) {
	seat := func(node, proto string, port uint16) Address {
		return Address{Node: node, Proto: proto, Ports: []uint16{port}, Path: "/"}
	}
	ids := map[string]string{}
	for _, a := range []Address{seat("n1", ProtoTCP, 443), seat("n1", ProtoUDP, 443), seat("n2", ProtoTCP, 443), seat("n1", ProtoTCP, 444)} {
		for kind, id := range map[string]string{"slot": SlotID(a, false, ""), "point": PointID(PointTCP, a)} {
			key := kind + id
			if prior, dup := ids[key]; dup {
				t.Fatal(a, "has the id of", prior)
			}
			ids[key] = a.String()
		}
	}
}

// An HTTP address stores exactly as before: the new fields add no bytes.
func TestHTTPAddressJSONIsUnchanged(t *testing.T) {
	raw, err := json.Marshal(Address{Host: "a.example.com", Path: "/"})
	if err != nil || string(raw) != `{"Host":"a.example.com","Path":"/"}` {
		t.Fatal(string(raw), err)
	}
}

func TestValidateKeepsL4SeatsApart(t *testing.T) {
	seat := Address{Node: "node-b", Proto: ProtoTCP, Ports: []uint16{5432}, Path: "/"}
	good := Tree{Points: map[string]Point{PointID(PointTCP, seat): {ID: PointID(PointTCP, seat), Kind: PointTCP, Address: seat, Routable: &RoutableRef{Kind: "ingress/tcp:v1", Resolved: "ingress/tcp:v1"}}}}
	if err := Validate(good); err != nil {
		t.Fatal(err)
	}
	// A tcp point at an HTTP address, a udp point at a tcp seat and an HTTP
	// point at a seat are refused.
	web := Address{Host: "a.example.com", Path: "/"}
	for name, p := range map[string]Point{
		"tcp point at a host":   {ID: PointID(PointTCP, web), Kind: PointTCP, Address: web},
		"udp point at tcp seat": {ID: PointID(PointUDP, seat), Kind: PointUDP, Address: seat},
		"host point at a seat":  {ID: PointID(PointHost, seat), Kind: PointHost, Address: seat},
	} {
		if err := Validate(Tree{Points: map[string]Point{p.ID: p}}); err == nil {
			t.Errorf("%s was valid", name)
		}
	}
}

func TestAdmitL4ChecksThePortGrant(t *testing.T) {
	book := permit.NewPortBook([32]byte{1})
	book, err := book.Grant(permit.PortPermit{Tenant: "lab", Node: "node-b", Lo: 5400, Hi: 5500}, book.Revision)
	if err != nil {
		t.Fatal(err)
	}
	seat := func(node string, port uint16) Address {
		return Address{Node: node, Proto: ProtoTCP, Ports: []uint16{port}, Path: "/"}
	}
	if detail, err := AdmitL4("lab", seat("node-b", 5432), book); err != nil || detail != "" {
		t.Fatal(detail, err)
	}
	for name, c := range map[string]struct {
		tenant string
		a      Address
	}{
		"port outside the range": {"lab", seat("node-b", 5501)},
		"another node":           {"lab", seat("node-c", 5432)},
		"another tenant":         {"shop", seat("node-b", 5432)},
	} {
		detail, err := AdmitL4(c.tenant, c.a, book)
		if CodeOf(err) != CodePortNotPermitted || strings.Contains(err.Error(), "lab") && c.tenant != "lab" {
			t.Fatalf("%s: %v", name, err)
		}
		// The refusal is fixed; the log line carries the tenant, node, port
		// and what was checked.
		if !strings.Contains(detail, c.tenant) || !strings.Contains(detail, c.a.Node) || !strings.Contains(detail, "port") {
			t.Fatalf("%s: detail %q", name, detail)
		}
	}
	if _, err := AdmitL4("lab", Address{Host: "a.example.com", Path: "/"}, book); CodeOf(err) != CodeInvalid {
		t.Fatal("an HTTP address is not admitted here:", err)
	}
	if _, err := AdmitL4("lab", seat("node-b", 5432), nil); CodeOf(err) != CodePortNotPermitted {
		t.Fatal("no book, no grant:", err)
	}
}

// The protocol of a seat and the Routable kind it serves say one thing: tcp
// with ingress/tcp, udp with ingress/udp, and no L4 kind on an HTTP address.
func TestL4SeatProtocolMatchesTheRoutableKind(t *testing.T) {
	seat := func(proto string) (Address, string) {
		a := Address{Node: "node-b", Proto: proto, Ports: []uint16{5432}, Path: "/"}
		return a, PointID(proto, a)
	}
	point := func(a Address, kind, resolved string) Tree {
		id := PointID(kind, a)
		p := Point{ID: id, Kind: kind, Address: a}
		if resolved != "" {
			p.Routable = &RoutableRef{Kind: resolved, Resolved: resolved}
		}
		return Tree{Points: map[string]Point{id: p}}
	}
	tcp, _ := seat(ProtoTCP)
	udp, _ := seat(ProtoUDP)
	web := Address{Host: "a.example.com", Path: "/"}
	for name, tr := range map[string]Tree{
		"tcp seat with ingress/tcp": point(tcp, PointTCP, "ingress/tcp:v1"),
		"udp seat with ingress/udp": point(udp, PointUDP, "ingress/udp:v1"),
		"an HTTP point, other kind": point(web, PointHost, "registry/forward:v1"),
		"an HTTP point, no kind":    point(web, PointHost, ""),
	} {
		if err := Validate(tr); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, tr := range map[string]Tree{
		"tcp seat with ingress/udp": point(tcp, PointTCP, "ingress/udp:v1"),
		"udp seat with ingress/tcp": point(udp, PointUDP, "ingress/tcp:v1"),
		"tcp seat with a host kind": point(tcp, PointTCP, "registry/forward:v1"),
		"tcp seat with no kind":     point(tcp, PointTCP, ""),
		"udp seat with no kind":     point(udp, PointUDP, ""),
		"a host with ingress/tcp":   point(web, PointHost, "ingress/tcp:v1"),
		"a host with ingress/udp":   point(web, PointHost, "ingress/udp:v1"),
	} {
		err := Validate(tr)
		if err == nil || CodeOf(err) != CodeInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
}
