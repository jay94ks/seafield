// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"bufio"
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/fdstore"
)

// A node whose gateways come from the cluster's record (node.yaml names
// none) keeps the socket the previous sfcd stored until that record is
// applied, and then serves the connection that waited through the restart.
// Before, ConfigureGateways at Open dropped it as unused: the socket closed
// and the waiting client got a reset (lab 2026-12-06 13:42 KST).
func TestGatewaySocketKeptUntilTheClusterRecordApplies(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	defer func(w time.Duration) { treeReadyWait = w }(treeReadyWait)
	treeReadyWait = 100 * time.Millisecond
	defer fdstore.SetInheritedFDs(map[string][]*os.File{})

	address := netip.MustParseAddrPort(ingressPort(t))
	previous, err := net.Listen("tcp4", address.String())
	if err != nil {
		t.Fatal(err)
	}
	stored, err := previous.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	_ = previous.Close() // the previous sfcd exits; the store's copy listens
	name := fdstore.ListenName(gatewayStorePrefix, "tcp4", address.String())
	fdstore.SetInheritedFDs(map[string][]*os.File{name: {stored}})

	client, err := net.DialTimeout("tcp4", address.String(), time.Second)
	if err != nil {
		t.Fatal("refused while the stored socket listened:", err)
	}
	defer client.Close()

	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err = m.ConfigureGateways(GatewayConfiguration{}, nil); err != nil {
		t.Fatal(err)
	}
	if names := fdstore.FDNames(); len(names) != 1 || names[0] != name {
		t.Fatal("the stored socket was dropped before the cluster's record applied:", names)
	}
	configuration := GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{address.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}
	if err = m.UpdateGateways(ctx, configuration, 1); err != nil {
		t.Fatal(err)
	}
	if names := fdstore.FDNames(); len(names) != 0 {
		t.Fatal("the stored socket was not taken:", names)
	}
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err = client.Write([]byte("GET / HTTP/1.1\r\nHost: unknown.test\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(client).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "HTTP/1.1 ") {
		t.Fatalf("the connection that waited through the restart was not served: %q %v", line, err)
	}
}

// A node the cluster has no gateway record for settles on node.yaml's:
// a socket kept for a listener it no longer has is dropped then.
func TestSettleGatewaysDropsSocketsNodeYAMLDoesNotName(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer fdstore.SetInheritedFDs(map[string][]*os.File{})
	gone, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f, _ := gone.(*net.TCPListener).File()
	_ = gone.Close()
	name := fdstore.ListenName(gatewayStorePrefix, "tcp4", gone.Addr().String())
	fdstore.SetInheritedFDs(map[string][]*os.File{name: {f}})
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err = m.ConfigureGateways(GatewayConfiguration{}, nil); err != nil {
		t.Fatal(err)
	}
	m.SettleGateways()
	if names := fdstore.FDNames(); len(names) != 0 {
		t.Fatal("a socket no listener names was kept:", names)
	}
	if c, err := net.DialTimeout("tcp4", gone.Addr().String(), time.Second); err == nil {
		c.Close()
		t.Fatal("a dropped socket still accepts")
	}
}
