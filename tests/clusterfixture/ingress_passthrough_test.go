// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// clientHello is the first flight of a TLS client that names serverName.
func clientHello(t *testing.T, serverName string) []byte {
	t.Helper()
	a, b := net.Pipe()
	defer b.Close()
	go func() {
		_ = tls.Client(a, &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}).Handshake()
		a.Close()
	}()
	buf := make([]byte, 16<<10)
	_ = b.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := b.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	return buf[:n]
}

// flight sends hello to address and returns what comes back until the
// connection ends or goes quiet.
func flight(address string, hello []byte) string {
	c, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		return ""
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = c.Write(hello); err != nil {
		return ""
	}
	b, _ := io.ReadAll(c)
	return string(b)
}

// A TLS passthrough seat on a real gateway: the host's ClientHello reaches
// the app's container untouched (its plain HTTP responder answers the TLS
// bytes with its own 400, which a terminating gateway could never send),
// while another host on the same port is still answered by the gateway.
func TestGatewayPassesATLSHostThroughToTheAppsContainer(t *testing.T) {
	c, host := startGatewayAppWith(t, 150*time.Second, ingress.Listener{ID: "tls", Address: "8443", TLS: true})
	serves(c, host)
	book, err := c.Policy.IngressTree(c.State())
	if err != nil {
		t.Fatal(err)
	}
	domain, _ := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
	c.Change(0, "domain-db.example", control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: "db.example", Value: domain}}})
	slot, _ := json.Marshal(tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "shop", Name: "web", Service: "web", Port: 8080}}}})
	point, _ := json.Marshal(tree.RoutableValue{Kind: tree.PointPort, Routable: &tree.RoutableRef{Kind: "ingress/tls-passthrough:v1", Resolved: "ingress/tls-passthrough:v1"}})
	book, err = c.Policy.IngressTree(c.State())
	if err != nil {
		t.Fatal(err)
	}
	c.Change(0, "seat-db.example", control.IngressTreeChangeAction, book.Roots["shop"], control.IngressTreeChange{Scope: "shop", Ops: []tree.Op{
		{Op: tree.OpSlotAdd, Address: "db.example:8443", Value: slot},
		{Op: tree.OpRoutableSet, Address: "db.example:8443", Value: point},
	}})
	address := host + ":8443"
	c.Wait("the gateway passes db.example through", func() bool {
		return strings.HasPrefix(flight(address, clientHello(t, "db.example")), "HTTP/1.1 400")
	})
	// Another host on the same port is not passed on: the gateway answers
	// it (a TLS alert or a closed connection), never the container.
	if got := flight(address, clientHello(t, "other.example")); strings.Contains(got, "HTTP/1.1 400") {
		t.Fatalf("a host that is not the seat's reached the container: %q", got)
	}
	// And the plain HTTP route of the app is unaffected.
	serves(c, host)
}
