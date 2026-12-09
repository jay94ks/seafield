// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"sort"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

// tenantQuotaUse is one server row of `sfcli tenant quota show`: the
// tenant's limit there, what its reservations hold, and what is left.
type tenantQuotaUse struct {
	Node  string            `json:"node"`
	Limit tenancy.NodeLimit `json:"limit"`
	// Used is the sum of the tenant's reservations on the server (running
	// and draining Tasks, managed registries); Free is Limit minus Used.
	Used         workload.Resources `json:"used"`
	Free         workload.Resources `json:"free"`
	Reservations int                `json:"reservations"`
	Networks     int                `json:"networks"`
}

// tenantQuotaUses builds the rows from a tenant's resource page.
func tenantQuotaUses(tenant string, rows []control.ResourceEntry) []tenantQuotaUse {
	by := map[string]*tenantQuotaUse{}
	at := func(node string) *tenantQuotaUse {
		if by[node] == nil {
			by[node] = &tenantQuotaUse{Node: node}
		}
		return by[node]
	}
	for _, e := range rows {
		switch {
		case e.Limit != nil && e.Limit.Tenant == tenant:
			at(e.Limit.Node).Limit = *e.Limit
		case e.Reservation != nil && e.Reservation.Tenant == tenant:
			u := at(e.Reservation.Node)
			u.Used.CPU += e.Reservation.Need.CPU
			u.Used.Memory += e.Reservation.Need.Memory
			u.Reservations++
		case e.Network != nil && e.Network.Tenant == tenant && !e.Network.System:
			at(e.Network.Node).Networks++
		}
	}
	out := make([]tenantQuotaUse, 0, len(by))
	for _, u := range by {
		if u.Used.CPU < u.Limit.Capacity.CPU {
			u.Free.CPU = u.Limit.Capacity.CPU - u.Used.CPU
		}
		if u.Used.Memory < u.Limit.Capacity.Memory {
			u.Free.Memory = u.Limit.Capacity.Memory - u.Used.Memory
		}
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Node < out[j].Node })
	return out
}

func tenantQuotaShowCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "show",
		Args:  "[TENANT]",
		Short: "Show a tenant's limit, reserved use and what is left on each node",
		Run: guard(func(c *cli.Context, args []string) error {
			if len(args) > 1 {
				return cli.Usagef("expected [TENANT]")
			}
			s, err := openSession(g, c)
			if err != nil {
				return err
			}
			defer s.Close()
			var tenant string
			if len(args) == 1 {
				tenant, err = tenantArg(args, "TENANT")
			} else {
				tenant, err = g.Tenant(s, true)
			}
			if err != nil {
				return err
			}
			rows, _, err := readResources(c, g, s, tenant)
			if err != nil {
				return err
			}
			uses := tenantQuotaUses(tenant, rows)
			return cli.Print(c.Out, g.output.Format(), map[string]any{"tenant": tenant, "nodes": uses}, func() cli.Rows {
				t := cli.Rows{Header: []string{"node", "cpu used/limit", "cpu free", "memory used/limit", "memory free", "networks used/limit", "reservations"}}
				for _, u := range uses {
					if u.Limit.Node == "" {
						// no limit of its own: the tenant shares the node-wide one
						t.Add(u.Node, cores(u.Used.CPU)+"/shared", "-", cli.Size(u.Used.Memory).String()+"/shared", "-", fmt.Sprintf("%d/shared", u.Networks), u.Reservations)
						continue
					}
					t.Add(u.Node, cores(u.Used.CPU)+"/"+cores(u.Limit.Capacity.CPU), cores(u.Free.CPU), cli.Size(u.Used.Memory).String()+"/"+cli.Size(u.Limit.Capacity.Memory).String(), cli.Size(u.Free.Memory), fmt.Sprintf("%d/%d", u.Networks, u.Limit.Networks), u.Reservations)
				}
				return t
			})
		}),
	}
}
