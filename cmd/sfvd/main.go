// SPDX-License-Identifier: Apache-2.0

// Command sfvd is the VPN daemon of a node: it serves the udp seats of
// virtual apps with wireguard-go and asks sfcd who may enter
// (next-version/sfvd-state-model.md). It holds the operating private key and
// nothing else of the cluster's state.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os/signal"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/conn"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/vpnd"
	"github.com/jay94ks/seafield/internal/vpnd/daemon"
	"github.com/jay94ks/seafield/internal/vpnd/packets"
)

func main() {
	socket := flag.String("socket", "/run/sfc/vpnd.sock", "the unix socket sfcd answers sfvd on")
	state := flag.String("state", "/var/lib/sfvd", "the directory of the operating key (mode 0700)")
	lease := flag.Duration("lease", 2*vpnd.MaxWait, "peers are dropped when no Keys answer arrives within this time (2x the long wait)")
	flag.Parse()
	log.SetFlags(log.LstdFlags)
	if err := run(*socket, *state, *lease); err != nil {
		log.Fatalf("sfvd: %v", err)
	}
}

func run(socket, state string, lease time.Duration) error {
	km := &daemon.KeyManager{Dir: state, Logf: log.Printf, Version: buildinfo.Version()}
	priv, has, err := km.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	client := vpnd.Client{Dial: func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}}
	m := &daemon.Manager{
		Client: client,
		Open: func(port uint16, key [32]byte, on func(string, string)) (daemon.Device, error) {
			// No kernel interface: the packets of the seat cross one stream to
			// sfcd, which decides where each goes (next-version/vpn-step2.md).
			name := fmt.Sprintf("sfv%d", port)
			t, err := packets.NewRedialing(func() (net.Conn, error) {
				return client.Packets(ctx, port)
			}, name, 1420, log.Printf)
			if err != nil {
				return nil, fmt.Errorf("the packet stream of %s: %w", name, err)
			}
			return daemon.OpenWG(t, conn.NewDefaultBind(), name)(port, key, on)
		},
		Private: priv,
		Guard:   vpnd.NewGuard(lease, time.Now, log.Printf),
		Logf:    log.Printf,
		Now:     time.Now,
	}
	if !has {
		_ = m.Drop() // destroyed: no seat opens until a create command
		log.Printf("sfvd: the server key was destroyed; serving nothing until a create command")
	}
	km.Client, km.Apply, km.Drop = client, m.SetPrivate, m.Drop
	go km.Run(ctx)
	log.Printf("sfvd: asking sfcd on %s (lease %s)", socket, lease)
	return m.Run(ctx)
}
