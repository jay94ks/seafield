// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// `vpn app` declares a tenant's virtual apps and `vpn address` reserves the
// client addresses of VPN keys in them (the books are control/virtual-apps and
// control/vpn-addresses). Both read through the `vpn` method.

func vpnAppCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "app",
		Short: "Declare, list and delete the tenant's virtual apps (the way a VPN client reaches a network)",
		Long: `A virtual app has no task and no image. It names the network a connected
client reaches, the address range its clients draw from, the accounts that may
connect, the nodes that accept connections (gateways) and may carry the
traffic (anchors), and the external addresses the clients may reach through
the tenant. Pass --tenant to name the tenant.`,
		Sub: []*cli.Command{vpnAppPutCommand(g), vpnAppDeleteCommand(g), vpnAppListCommand(g)},
	}
}

func splitList(v string) []string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	var out []string
	for _, e := range strings.Split(v, ",") {
		if e = strings.TrimSpace(e); e != "" {
			out = append(out, e)
		}
	}
	return out
}

func (g *globals) vpnPage(c *cli.Context, s *session, tenant string) (control.VPNPage, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	return s.Client.VPN(ctx, s.Target, s.Stored.Session, control.VPNQuery{Tenant: tenant})
}

func vpnAppPutCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	var network, pool, users, gateways, anchors, egress string
	return &cli.Command{
		Name:  "put",
		Args:  "APP --network NET --pool CIDR --users A,B --gateways N1,N2",
		Short: "Declare a virtual app, or replace its declaration",
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the virtual apps are still at this `revision`")
			fs.StringVar(&network, "network", "", "the tenant's `network` the clients reach")
			fs.StringVar(&pool, "pool", "", "the clients' address `range` (IPv4, /16 to /29, such as 10.8.0.0/24)")
			fs.StringVar(&users, "users", "", "accounts that may connect, comma separated")
			fs.StringVar(&gateways, "gateways", "", "nodes that accept connections, comma separated (at least one)")
			fs.StringVar(&anchors, "anchors", "", "nodes that may carry the traffic, comma separated")
			fs.StringVar(&egress, "egress", "", "external addresses or domains the clients may reach, comma separated")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 || g.tenant == "" || !lifecycle.ValidID(args[0]) || !lifecycle.ValidID(network) || pool == "" || len(splitList(gateways)) == 0 {
				return cli.Usagef("expected --tenant T APP --network NET --pool CIDR --users A,B --gateways N1[,N2] [--anchors ...] [--egress ...]")
			}
			for _, u := range splitList(users) {
				if !cliprofile.ValidUsername(u) {
					return cli.Usagef("%q is not an account name", u)
				}
			}
			put := control.VirtualAppPut{Tenant: g.tenant, App: args[0], Network: network, Pool: pool, Egress: splitList(egress)}
			// The book keeps account ids and node ids, not the names typed here.
			for _, u := range splitList(users) {
				ctx, cancel := g.Deadline(c)
				user, err := s.Client.UserCredentials(ctx, s.Target, s.Stored.Session, u)
				cancel()
				if err != nil {
					return err
				}
				put.Users = append(put.Users, user.ID)
			}
			for _, n := range splitList(gateways) {
				id, err := g.node(c, s, n)
				if err != nil {
					return err
				}
				put.Gateways = append(put.Gateways, id)
			}
			for _, n := range splitList(anchors) {
				id, err := g.node(c, s, n)
				if err != nil {
					return err
				}
				put.Anchors = append(put.Anchors, id)
			}
			expected, err := revision.Resolve(func() (uint64, error) {
				page, err := g.vpnPage(c, s, g.tenant)
				return page.AppRevision, err
			})
			if err != nil {
				return err
			}
			g.warnGateways(c, s, put.Gateways)
			impact := fmt.Sprintf("Virtual app %s/%s lets %d account(s) reach network %s from %s.", g.tenant, args[0], len(put.Users), network, pool)
			return g.sendAndPrint(c, s, impact, change{ID: id.Get(), Summary: "vpn app put " + args[0], Action: control.PutVirtualAppAction, Expected: expected, Payload: put})
		}),
	}
}

func vpnAppDeleteCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	return &cli.Command{
		Name:  "delete",
		Args:  "APP",
		Short: "Delete a virtual app (its reserved addresses must be released first)",
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the virtual apps are still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 || g.tenant == "" || !lifecycle.ValidID(args[0]) {
				return cli.Usagef("expected --tenant T APP")
			}
			expected, err := revision.Resolve(func() (uint64, error) {
				page, err := g.vpnPage(c, s, g.tenant)
				return page.AppRevision, err
			})
			if err != nil {
				return err
			}
			impact := fmt.Sprintf("Virtual app %s/%s is deleted; its clients can no longer connect.", g.tenant, args[0])
			return g.sendAndPrint(c, s, impact, change{ID: id.Get(), Summary: "vpn app delete " + args[0], Action: control.DeleteVirtualAppAction, Expected: expected, Payload: control.VirtualAppSelection{Tenant: g.tenant, App: args[0]}})
		}),
	}
}

func vpnAppListCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "ls",
		Short: "List the virtual apps (--tenant T for one tenant)",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("ls takes no arguments")
			}
			page, err := g.vpnPage(c, s, g.tenant)
			if err != nil {
				return err
			}
			type row struct {
				Tenant   string   `json:"tenant"`
				App      string   `json:"app"`
				Network  string   `json:"network"`
				Pool     string   `json:"pool"`
				Users    []string `json:"users"`
				Gateways []string `json:"gateways"`
				Anchors  []string `json:"anchors,omitempty"`
				Egress   []string `json:"egress,omitempty"`
			}
			rows := make([]row, 0, len(page.Apps))
			shown := func(ids []string) []string {
				var out []string
				for _, n := range ids {
					out = append(out, g.nodeShown(c, s, n))
				}
				return out
			}
			for _, a := range page.Apps {
				rows = append(rows, row{a.Tenant, a.App, a.Network, a.Pool, a.Users, shown(a.Gateways), shown(a.Anchors), a.Egress})
			}
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				t := cli.Rows{Header: []string{"tenant", "app", "network", "pool", "users", "gateways"}}
				for _, r := range rows {
					t.Add(r.Tenant, r.App, r.Network, r.Pool, strings.Join(r.Users, ","), strings.Join(r.Gateways, ","))
				}
				return t
			})
		}),
	}
}

func vpnAddressCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "address",
		Short: "Reserve, release and list the client addresses of VPN keys",
		Long: `A VPN key gets one client address in each virtual app it connects to. The
address is reserved once and stays with the key until it is released, so a
client's configuration does not change when it reconnects. Releasing is
separate from revoking the key; "vpn key revoke" releases the key's addresses
in the tenant named by --tenant. An account that is taken off a virtual app
keeps its addresses (it cannot connect any more); release them to give the
addresses back.`,
		Sub: []*cli.Command{vpnAddressReserveCommand(g, true), vpnAddressReserveCommand(g, false), vpnAddressListCommand(g)},
	}
}

func vpnAddressReserveCommand(g *globals, reserve bool) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	var user string
	name, short := "release", "Give a VPN key's address in a virtual app back"
	if reserve {
		name, short = "reserve", "Reserve a VPN key's address in a virtual app"
	}
	return &cli.Command{
		Name:  name,
		Args:  "APP KEY [--account NAME]",
		Short: short,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the addresses are still at this `revision`")
			fs.StringVar(&user, "account", "", "another `user`'s (system administrator)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 2 || g.tenant == "" || !lifecycle.ValidID(args[0]) || !lifecycle.ValidID(args[1]) || user != "" && !cliprofile.ValidUsername(user) {
				return cli.Usagef("expected --tenant T APP KEY [--account NAME]")
			}
			target, err := readCompatUser(c, g, s, user)
			if err != nil {
				return err
			}
			page, err := g.vpnPage(c, s, g.tenant)
			if err != nil {
				return err
			}
			expected, err := revision.Resolve(func() (uint64, error) { return page.AddressRevision, nil })
			if err != nil {
				return err
			}
			if !reserve {
				impact := fmt.Sprintf("Key %s of %s gives its address in %s/%s back.", args[1], target.Username, g.tenant, args[0])
				return g.sendAndPrint(c, s, impact, change{ID: id.Get(), Summary: "vpn address release " + args[0] + " " + args[1], Action: control.ReleaseVPNAddressAction, Expected: expected, Payload: control.VPNAddressRelease{Tenant: g.tenant, App: args[0], User: target.ID, Credential: args[1]}})
			}
			pool := ""
			for _, a := range page.Apps {
				if a.App == args[0] {
					pool = a.Pool
				}
			}
			if pool == "" {
				return cli.Usagef("the tenant %s has no virtual app %s (see `vpn app ls`)", g.tenant, args[0])
			}
			impact := fmt.Sprintf("Key %s of %s gets the lowest free address of %s in %s/%s.", args[1], target.Username, pool, g.tenant, args[0])
			return g.sendAndPrint(c, s, impact, change{ID: id.Get(), Summary: "vpn address reserve " + args[0] + " " + args[1], Action: control.ReserveVPNAddressAction, Expected: expected, Payload: control.VPNAddressReserve{Tenant: g.tenant, App: args[0], User: target.ID, Credential: args[1], Pool: pool}})
		}),
	}
}

func vpnAddressListCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "ls",
		Short: "List reserved client addresses (yours; every account's for a system administrator)",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("ls takes no arguments")
			}
			page, err := g.vpnPage(c, s, g.tenant)
			if err != nil {
				return err
			}
			rows := page.Addresses
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				t := cli.Rows{Header: []string{"tenant", "app", "account", "key", "address"}}
				for _, r := range rows {
					t.Add(r.Tenant, r.App, r.User, r.Credential, r.Address)
				}
				return t
			})
		}),
	}
}
