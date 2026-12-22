// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"slices"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/vpnd"
)

// gatewayWarnings says why a gateway node cannot serve a WireGuard seat now,
// from what its sfvd reported. Declaring still works: the warning only tells
// the person that clients cannot connect there yet. Empty means no problem
// is known.
func gatewayWarnings(node string, r api.VPNKeyReply) []string {
	switch {
	case !r.Online:
		return []string{fmt.Sprintf("gateway %s: sfvd is not running there (or has not asked that node lately); clients cannot connect through it until it does (install sfc-vpn and 'systemctl enable --now sfvd')", node)}
	case !r.Reported:
		return []string{fmt.Sprintf("gateway %s: sfvd has not reported to that node's sfcd yet; give it a moment and check 'sfcli vpn server-key show %s'", node, node)}
	case !slices.Contains(r.Protocols, vpnd.Protocols[0]):
		return []string{fmt.Sprintf("gateway %s: its sfvd (%s) does not serve %s; it supports %v", node, r.SFVD, vpnd.Protocols[0], r.Protocols)}
	}
	return nil
}

// warnGateways asks each gateway node's sfcd what its sfvd reported and prints
// a warning for every node that cannot serve now. It never blocks the change:
// a declaration may come before the node is ready. A node that cannot be asked
// (the question is for system administrators, or the node is unreachable) is
// left out without a word, since nothing is known about it.
func (g *globals) warnGateways(c *cli.Context, s *session, nodes []string) {
	for _, n := range nodes {
		ctx, cancel := g.Deadline(c)
		r, err := s.Client.VPNKey(ctx, s.Target, s.Stored.Session, api.VPNKeyQuery{Node: n, Op: api.VPNKeyShow})
		cancel()
		if err != nil {
			continue
		}
		for _, w := range gatewayWarnings(g.nodeShown(c, s, n), r) {
			fmt.Fprintln(c.Err, "warning: "+w)
		}
	}
}
