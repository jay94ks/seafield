// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// `network transit-permit` is the administrator's grant to a relay: the node
// carries SFCP transit sessions between the members named in its permit
// (relay-0.2.md 2-1). Without a permit no node relays and no node uses a
// relay.
func networkTransitPermitCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "transit-permit",
		Short: "Let a node relay SFCP sessions between members that cannot reach each other",
		Long: `A relay carries the sessions of every pair among the members in its permit,
and nothing else; it cannot read them. Both ends of a pair check the permit
too, so a permit widens nothing on its own. A node that is removed from the
cluster simply stops counting. Revoking a permit closes the transit sessions
it allowed.`,
		Sub: []*cli.Command{
			networkTransitPermitGrant(g),
			networkTransitPermitRevoke(g),
			networkTransitPermitList(g),
		},
	}
}

func networkTransitPermitGrant(g *globals) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	var rate, flows string
	var control_ bool
	var networks []string
	return &cli.Command{
		Name:  "grant",
		Args:  "RELAY MEMBER MEMBER...",
		Short: "Let RELAY carry traffic between the MEMBERs under a bandwidth cap (replaces its permit)",
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the transit permits are still at this `revision`")
			fs.StringVar(&rate, "rate", "", "required: the most the relay carries under this permit, all sessions together, such as 10Mbit, 500Kbit, 2Gbit or 1MB (bytes per second)")
			fs.StringVar(&flows, "flows", "", "lower the relay's flow table to `N` flows (default: the node's own 65536)")
			fs.BoolVar(&control_, "control", false, "carry SFCP sessions between the members (control traffic)")
			fs.Func("network", "carry the user packets of the network `TENANT/NAME` (repeatable)", func(v string) error { networks = append(networks, v); return nil })
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) < 3 {
				return cli.Usagef("grant needs RELAY and at least two MEMBERs")
			}
			bytesPerSecond, err := parseTransitRate(rate)
			if err != nil {
				return cli.Usagef("%v", err)
			}
			var flowLimit uint32
			if flows != "" {
				n, perr := strconv.ParseUint(flows, 10, 32)
				if perr != nil || n == 0 || n > control.MaxTransitFlowLimit {
					return cli.Usagef("--flows is a number from 1 to %d", control.MaxTransitFlowLimit)
				}
				flowLimit = uint32(n)
			}
			if !control_ && len(networks) == 0 {
				return cli.Usagef("a permit carries nothing: name --control or at least one --network")
			}
			slices.Sort(networks)
			relay, err := g.node(c, s, args[0])
			if err != nil {
				return err
			}
			var members []string
			for _, m := range args[1:] {
				n, err := g.node(c, s, m)
				if err != nil {
					return err
				}
				members = append(members, n)
			}
			slices.Sort(members)
			expected, err := revision.Resolve(func() (uint64, error) {
				page, err := g.transitPage(c, s)
				return page.Revision, err
			})
			if err != nil {
				return err
			}
			impact := fmt.Sprintf("Node %s may carry traffic between %s, at most %d bytes per second in all.", args[0], strings.Join(args[1:], ", "), bytesPerSecond)
			if len(networks) > 0 {
				impact += " The user packets of " + strings.Join(networks, ", ") + " are recorded in the permit but not carried yet: the relay path for user packets is not in this build."
			}
			return g.sendAndPrint(c, s, impact, change{ID: id.Get(), Summary: "network transit-permit grant " + args[0], Action: control.GrantTransitPermitAction, Expected: expected, Payload: control.TransitPermitGrant{Relay: relay, Members: members, Rate: bytesPerSecond, Flows: flowLimit, Control: control_, Networks: networks}})
		}),
	}
}

func networkTransitPermitRevoke(g *globals) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	return &cli.Command{
		Name:  "revoke",
		Args:  "RELAY",
		Short: "Take a relay's permit back (its transit sessions close)",
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the transit permits are still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("revoke needs RELAY")
			}
			relay, err := g.node(c, s, args[0])
			if err != nil {
				return err
			}
			expected, err := revision.Resolve(func() (uint64, error) {
				page, err := g.transitPage(c, s)
				return page.Revision, err
			})
			if err != nil {
				return err
			}
			impact := fmt.Sprintf("Node %s no longer relays; the transit sessions it allowed close.", args[0])
			return g.sendAndPrint(c, s, impact, change{ID: id.Get(), Summary: "network transit-permit revoke " + args[0], Action: control.RevokeTransitPermitAction, Expected: expected, Payload: control.TransitPermitRevoke{Relay: relay}})
		}),
	}
}

func networkTransitPermitList(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "ls",
		Short: "List the relays and the members each carries between",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("ls takes no arguments")
			}
			page, err := g.transitPage(c, s)
			if err != nil {
				return err
			}
			type row struct {
				Relay    string   `json:"relay"`
				Members  []string `json:"members"`
				Gone     []string `json:"gone,omitempty"`
				Rate     uint32   `json:"rate"`
				Flows    uint32   `json:"flows,omitempty"`
				Control  bool     `json:"control,omitempty"`
				Networks []string `json:"networks,omitempty"`
			}
			rows := make([]row, 0, len(page.Permits))
			for _, p := range page.Permits {
				r := row{Relay: g.nodeShown(c, s, p.Relay), Rate: p.Rate, Flows: p.Flows, Control: p.Control, Networks: p.Networks}
				if p.RelayGone {
					r.Relay += " (gone)"
				}
				for _, m := range p.Members {
					r.Members = append(r.Members, g.nodeShown(c, s, m))
				}
				for _, m := range p.Gone {
					r.Gone = append(r.Gone, g.nodeShown(c, s, m))
				}
				rows = append(rows, r)
			}
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				t := cli.Rows{Header: []string{"relay", "members", "gone", "rate", "flows", "carries"}}
				for _, r := range rows {
					carries := append([]string(nil), r.Networks...)
					if r.Control {
						carries = append([]string{"control"}, carries...)
					}
					flows := "default"
					if r.Flows > 0 {
						flows = strconv.FormatUint(uint64(r.Flows), 10)
					}
					t.Add(r.Relay, strings.Join(r.Members, ","), strings.Join(r.Gone, ","), strconv.FormatUint(uint64(r.Rate), 10)+" B/s", flows, strings.Join(carries, ","))
				}
				return t
			})
		}),
	}
}

func (g *globals) transitPage(c *cli.Context, s *session) (control.TransitPermitPage, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	return s.Client.TransitPermits(ctx, s.Target, s.Stored.Session)
}

// parseTransitRate reads a bandwidth such as 10Mbit, 500Kbit, 2Gbit (bits per
// second, decimal prefixes) or 1MB, 64KB (bytes per second) as bytes per
// second. There is no default: the permit's cap is the administrator's.
func parseTransitRate(s string) (uint32, error) {
	if s == "" {
		return 0, fmt.Errorf("--rate is required: the permit's bandwidth cap, such as --rate 10Mbit")
	}
	units := []struct {
		suffix string
		bytes  float64
	}{{"Gbit", 1e9 / 8}, {"Mbit", 1e6 / 8}, {"Kbit", 1e3 / 8}, {"bit", 1.0 / 8}, {"GB", 1e9}, {"MB", 1e6}, {"KB", 1e3}, {"B", 1}}
	for _, u := range units {
		num, ok := strings.CutSuffix(s, u.suffix)
		if !ok {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(num), 64)
		if err != nil || v <= 0 {
			break
		}
		n := v * u.bytes
		if n < 1 || n > control.MaxTransitRate {
			return 0, fmt.Errorf("--rate %s is outside 1 byte per second to %d bytes per second", s, control.MaxTransitRate)
		}
		return uint32(n), nil
	}
	return 0, fmt.Errorf("--rate %q is not a bandwidth such as 10Mbit, 500Kbit, 2Gbit, 1MB", s)
}

// `network transit` is the tenant's choice of how a network's user packets
// use a relay. It only chooses among relays an administrator's transit permit
// already names for the network; without such a permit nothing is relayed
// whatever is set here.
func networkTransitCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	return &cli.Command{
		Name:  "transit",
		Args:  "NETWORK off|auto|exit [EXIT-NODE...]",
		Short: "Set whether a network's user packets may use a relay (off, auto, or only the listed exits)",
		Long: `off: no relay for this network (the default).
auto: any relay whose permit names the network.
exit: only the listed exit nodes, the first live one in the order given; when
all of them are down the network is closed to relayed traffic, and nothing
falls back to another path.

The setting is the network's, the same on every member. It widens nothing:
a relay still needs an administrator's permit that names the network, and
until the relay path for user packets is in this build, a network's user
packets are not carried through a relay whatever is set.`,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the networks are still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) < 2 {
				return cli.Usagef("transit needs NETWORK and off, auto or exit")
			}
			name, mode := args[0], args[1]
			var set *tenancy.NetworkTransit
			switch mode {
			case "off":
				if len(args) != 2 {
					return cli.Usagef("off takes no exit nodes")
				}
			case tenancy.TransitAuto:
				if len(args) != 2 {
					return cli.Usagef("auto takes no exit nodes")
				}
				set = &tenancy.NetworkTransit{Mode: tenancy.TransitAuto}
			case tenancy.TransitExit:
				if len(args) < 3 || len(args) > 2+tenancy.MaxTransitExits {
					return cli.Usagef("exit needs one to %d exit nodes, in priority order", tenancy.MaxTransitExits)
				}
				set = &tenancy.NetworkTransit{Mode: tenancy.TransitExit}
				for _, e := range args[2:] {
					n, err := g.node(c, s, e)
					if err != nil {
						return err
					}
					if slices.Contains(set.Exits, n) {
						return cli.Usagef("exit node %s is named twice", e)
					}
					set.Exits = append(set.Exits, n)
				}
			default:
				return cli.Usagef("the mode is off, auto or exit, not %q", mode)
			}
			tenant, err := g.Tenant(s, true)
			if err != nil {
				return err
			}
			_, networks, err := readResources(c, g, s, tenant)
			if err != nil {
				return err
			}
			expected, err := revision.Resolve(func() (uint64, error) { return networks, nil })
			if err != nil {
				return err
			}
			impact := fmt.Sprintf("Network %s no longer uses a relay.", name)
			if set != nil {
				impact = fmt.Sprintf("Network %s may use a relay (%s%s).", name, mode, exitText(args[2:]))
			}
			return g.sendAndPrint(c, s, impact, change{ID: id.Get(), Summary: "network transit " + name, Action: "set-network-transit", Expected: expected, Payload: control.NetworkTransitSet{Tenant: tenant, Name: name, Transit: set}})
		}),
	}
}

func exitText(exits []string) string {
	if len(exits) == 0 {
		return ""
	}
	return ": " + strings.Join(exits, ", ") + " in this order"
}
