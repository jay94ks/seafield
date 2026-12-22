// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

func vpnConfigCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "config",
		Args:  "APP KEY --tenant T",
		Short: "Print the WireGuard settings of a virtual app for one of your keys",
		Long: "One block per entrance (gateway node) that is ready: its operating public key, its announced\n" +
			"external address with the seat's UDP port as Endpoint, and the ranges the VPN reaches.\n" +
			"The private key never reaches the cluster: put it in at PrivateKey yourself.\n" +
			"An entrance that cannot be used yet is left out and the reason is printed after the blocks.",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 2 || g.tenant == "" || !lifecycle.ValidID(args[0]) || !lifecycle.ValidID(args[1]) {
				return cli.Usagef("expected --tenant T APP KEY")
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			page, err := s.Client.VPN(ctx, s.Target, s.Stored.Session, control.VPNQuery{Tenant: g.tenant, App: args[0]})
			if err != nil {
				return err
			}
			return printVPNConfig(c.Out, page, args[0], args[1])
		}),
	}
}

// printVPNConfig writes the settings of key in app: a block per ready
// entrance, then the entrances left out and why. It errors when the key has no
// reserved address or nothing is ready (nothing is printed then).
func printVPNConfig(out io.Writer, page control.VPNPage, app, key string) error {
	address := ""
	for _, a := range page.Addresses {
		if a.App == app && a.Credential == key {
			address = a.Address
		}
	}
	if address == "" {
		return cli.Usagef("the key %s has no address in %s (reserve one: `vpn address reserve %s %s`)", key, app, app, key)
	}
	if page.Config == nil {
		return fmt.Errorf("the cluster did not return the settings of %s (does the virtual app exist, and may you read it?)", app)
	}
	var blocks, left []string
	for _, e := range page.Config.Entrances {
		if len(e.Reasons) > 0 || e.PublicKey == "" || e.Port == 0 || len(e.Addresses) == 0 {
			left = append(left, fmt.Sprintf("# left out: %s: %s", e.Node, strings.Join(e.Reasons, "; ")))
			continue
		}
		host := e.Addresses[0]
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# entrance %s (operating key %s)\n[Interface]\nAddress = %s\nPrivateKey = <your private key>\n\n", e.Node, e.KeyID, address)
		fmt.Fprintf(&b, "[Peer]\nPublicKey = %s\nEndpoint = %s\nAllowedIPs = %s\nPersistentKeepalive = 25\n", e.PublicKey, net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(int(e.Port))), strings.Join(page.Config.Routes, ", "))
		blocks = append(blocks, b.String())
	}
	if len(blocks) == 0 {
		return fmt.Errorf("no entrance of %s is ready:\n%s", app, strings.Join(left, "\n"))
	}
	fmt.Fprintln(out, strings.Join(blocks, "\n"))
	for _, l := range left {
		fmt.Fprintln(out, l)
	}
	return nil
}
