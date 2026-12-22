// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// `ingress port-permit` is the administrator's grant of tcp and udp port
// ranges (ingress-l4.md 1): tcp and udp have no host name to be granted by
// domain ownership, so "tenant T may use ports R of node N" is written to the
// cluster. A tenant's L4 seats are admitted only inside such a range.

// parsePortRange reads `PORT` or `LO-HI` (1..65535, LO <= HI).
func parsePortRange(text string) (lo, hi uint16, err error) {
	a, b, two := strings.Cut(text, "-")
	n, e := strconv.ParseUint(a, 10, 16)
	if e != nil || n == 0 {
		return 0, 0, cli.Usagef("RANGE %q is a port (1-65535) or LO-HI", text)
	}
	lo, hi = uint16(n), uint16(n)
	if two {
		m, e := strconv.ParseUint(b, 10, 16)
		if e != nil || m < n {
			return 0, 0, cli.Usagef("RANGE %q is a port (1-65535) or LO-HI with LO not above HI", text)
		}
		hi = uint16(m)
	}
	return lo, hi, nil
}

func ingressPortPermitCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "port-permit",
		Short: "Grant or revoke the tcp and udp ports a tenant may use on a node",
		Long: `A tenant's tcp and udp ingress has no host name to be granted by, so an
administrator grants it a port range on a node. A range cannot overlap another
grant on the same node, whoever holds it. Revoking a grant stops the service
of the seats in it; the seats and their apps stay, and resume when the port is
granted again.`,
		Sub: []*cli.Command{
			ingressPortPermitChange(g, "grant"),
			ingressPortPermitChange(g, "revoke"),
			ingressPortPermitList(g),
		},
	}
}

func ingressPortPermitChange(g *globals, verb string) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	short := "Let a tenant use a port range on a node"
	if verb == "revoke" {
		short = "Take a port range back from a tenant"
	}
	return &cli.Command{
		Name:  verb,
		Args:  "TENANT NODE RANGE",
		Short: short,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the port permits are still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 3 {
				return cli.Usagef("%s needs TENANT NODE RANGE", verb)
			}
			tenant, node := args[0], args[1]
			if !cliprofile.ValidKeyName(tenant) {
				return cli.Usagef("TENANT %q is not a valid tenant name", tenant)
			}
			lo, hi, err := parsePortRange(args[2])
			if err != nil {
				return err
			}
			shown := node
			if node, err = g.node(c, s, node); err != nil {
				return err
			}
			expected, err := revision.Resolve(func() (uint64, error) {
				ctx, cancel := g.Deadline(c)
				defer cancel()
				page, err := s.Client.Ingresses(ctx, s.Target, s.Stored.Session, control.IngressQuery{Part: "port-permits"})
				return page.PortPermitRevision, err
			})
			if err != nil {
				return err
			}
			action, impact := control.GrantPortPermitAction, fmt.Sprintf("Tenant %s may use ports %s of node %s for tcp and udp ingress.", tenant, args[2], shown)
			if verb == "revoke" {
				action, impact = control.RevokePortPermitAction, fmt.Sprintf("Tenant %s's tcp and udp seats in ports %s of node %s stop serving.", tenant, args[2], shown)
			}
			return g.sendAndPrint(c, s, impact, change{ID: id.Get(), Summary: "ingress port-permit " + verb + " " + tenant + " " + shown + " " + args[2], Action: action, Expected: expected, Payload: control.PortPermitChange{Tenant: tenant, Node: node, Lo: lo, Hi: hi}})
		}),
	}
}

func ingressPortPermitList(g *globals) *cli.Command {
	var node string
	return &cli.Command{
		Name:  "ls",
		Short: "List the port ranges granted to tenants (--tenant T for one tenant)",
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&node, "node", "", "only this `node`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("ls takes no arguments")
			}
			q := control.IngressQuery{Part: "port-permits", Tenant: g.tenant}
			var err error
			if node != "" {
				if q.Node, err = g.node(c, s, node); err != nil {
					return err
				}
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			page, err := s.Client.Ingresses(ctx, s.Target, s.Stored.Session, q)
			if err != nil {
				return err
			}
			type row struct {
				Tenant string `json:"tenant"`
				Node   string `json:"node"`
				Ports  string `json:"ports"`
			}
			rows := make([]row, 0, len(page.PortPermits))
			for _, p := range page.PortPermits {
				ports := strconv.Itoa(int(p.Lo))
				if p.Hi != p.Lo {
					ports += "-" + strconv.Itoa(int(p.Hi))
				}
				rows = append(rows, row{p.Tenant, g.nodeShown(c, s, p.Node), ports})
			}
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				t := cli.Rows{Header: []string{"tenant", "node", "ports"}}
				for _, r := range rows {
					t.Add(r.Tenant, r.Node, r.Ports)
				}
				return t
			})
		}),
	}
}
