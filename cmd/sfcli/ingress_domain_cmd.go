// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"sort"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// ingressDomainCommand puts domains into the ingress tree. A host is
// served from the tree only under a domain point there; the older
// 'sfcli domain' list (certificates) stays until the tree takes it over.
func ingressDomainCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "domain",
		Short: "Add or remove domains of the ingress tree (system administrators)",
		Long: `An app's x-sfc.ingress lines become slots of the ingress tree only under
a domain of the tree. 'add DOMAIN --owner TENANT' gives the domain to a
tenant (its apps use it right away); without --owner it is a cluster
domain, where a tenant asks for a host ('request') and a system
administrator approves or rejects it. 'assign' changes a domain's owner.
'sfcli ingress tree --cluster' lists the domains.`,
		Sub: []*cli.Command{
			ingressDomainAddCommand(g), ingressDomainRemoveCommand(g), ingressDomainAssignCommand(g),
			ingressDomainRequestCommand(g),
			ingressDomainDecisionCommand(g, "approve", "Approve a tenant's waiting host (system administrators)"),
			ingressDomainDecisionCommand(g, "reject", "Reject a tenant's waiting host; the request is dropped"),
		},
	}
}

func ingressDomainAddCommand(g *globals) *cli.Command {
	var (
		owner    string
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "add",
		Args:  "DOMAIN",
		Short: "Add a domain to the ingress tree",
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&owner, "owner", "", "the `tenant` the domain belongs to (default: the cluster)")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the cluster's tree is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("add takes one DOMAIN")
			}
			if g.tenant != "" {
				return cli.Usagef("a domain is added to the cluster's tree; give its tenant with --owner")
			}
			v := tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerCluster}}
			impact := fmt.Sprintf("Add the cluster domain %s; tenants' hosts under it wait for approval.", args[0])
			if owner != "" {
				v.Owner = tree.Owner{Kind: tree.OwnerTenant, Tenant: owner}
				impact = fmt.Sprintf("Add the domain %s for tenant %s; its apps can use hosts under it.", args[0], owner)
			}
			raw, err := json.Marshal(v)
			if err != nil {
				return err
			}
			return g.sendIngressDomain(c, s, id, revision, tree.Op{Op: tree.OpDomainAdd, Address: args[0], Value: raw}, impact)
		}),
	}
}

func ingressDomainRemoveCommand(g *globals) *cli.Command {
	var (
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "remove",
		Args:  "DOMAIN",
		Short: "Remove a domain from the ingress tree",
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the cluster's tree is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("remove takes one DOMAIN")
			}
			if g.tenant != "" {
				return cli.Usagef("a domain is removed from the cluster's tree; leave out --tenant")
			}
			return g.sendIngressDomain(c, s, id, revision, tree.Op{Op: tree.OpDomainRemove, Address: args[0]}, fmt.Sprintf("Remove the domain %s; hosts under it stop being served from the tree.", args[0]))
		}),
	}
}

// ingressDomainAssignCommand changes a domain's owner: a delegate op on
// its host point.
func ingressDomainAssignCommand(g *globals) *cli.Command {
	var (
		owner    string
		cluster  bool
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "assign",
		Args:  "DOMAIN (--owner TENANT | --cluster)",
		Short: "Give a domain to a tenant, or make it a cluster domain",
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&owner, "owner", "", "the `tenant` the domain now belongs to")
			fs.BoolVar(&cluster, "cluster", false, "make it a cluster domain (no owner)")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the cluster's tree is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("assign takes one DOMAIN")
			}
			if (owner == "") == !cluster {
				return cli.Usagef("assign needs exactly one of --owner TENANT or --cluster")
			}
			if owner != "" && !cli.ValidID(owner) {
				return cli.Usagef("invalid tenant %q", owner)
			}
			if g.tenant != "" {
				return cli.Usagef("a domain's owner changes in the cluster's tree; give the tenant with --owner")
			}
			v := tree.DelegateValue{Kind: tree.PointHost, Owner: tree.Owner{Kind: tree.OwnerCluster}}
			impact := fmt.Sprintf("Make %s a cluster domain; tenants' new hosts under it wait for approval.", args[0])
			if owner != "" {
				v.Owner = tree.Owner{Kind: tree.OwnerTenant, Tenant: owner}
				impact = fmt.Sprintf("Give the domain %s to tenant %s; its apps can use hosts under it.", args[0], owner)
			}
			raw, err := json.Marshal(v)
			if err != nil {
				return err
			}
			op := tree.Op{Op: tree.OpDelegate, Address: args[0], Value: raw}
			cur, err := g.readIngressTree(c, s, control.IngressClusterScope)
			if err != nil {
				return err
			}
			impact += stoppingSlotsNote(cur.View.Tree, op)
			return g.sendIngressDomain(c, s, id, revision, op, impact)
		}),
	}
}

// ingressDomainRequestCommand asks, as a tenant, for a host under a
// cluster domain. It waits as a Pending host point.
func ingressDomainRequestCommand(g *globals) *cli.Command {
	var (
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "request",
		Args:  "HOST",
		Short: "Ask for a host under a cluster domain (tenant)",
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tenant's tree is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("request takes one HOST")
			}
			host, err := domainHost(args[0])
			if err != nil {
				return err
			}
			tenant, err := g.Tenant(s, true)
			if err != nil {
				return err
			}
			r, err := g.readIngressTree(c, s, tenant)
			if err != nil {
				return err
			}
			// Asking again for a host the tenant already asked for or holds
			// is said so, not refused as taken (lab 2026-12-03).
			if p, ok := r.View.Tree.Points[tree.PointID(tree.PointHost, tree.Address{Host: host})]; ok && p.Owner.Kind == tree.OwnerTenant && p.Owner.Tenant == tenant {
				if p.Pending {
					fmt.Fprintf(c.Out, "tenant %s already asked for %s; it waits for a system administrator\n", tenant, host)
				} else {
					fmt.Fprintf(c.Out, "tenant %s already holds %s\n", tenant, host)
				}
				return nil
			}
			expected, err := revision.Resolve(func() (uint64, error) { return r.View.Roots[tenant], nil })
			if err != nil {
				return err
			}
			impact := fmt.Sprintf("Ask for the host %s for tenant %s; nothing under it is served until a system administrator approves it.", host, tenant)
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: tenant, Ops: []tree.Op{{Op: tree.OpDomainRequest, Address: host}}}, expected, impact)
		}),
	}
}

// ingressDomainDecisionCommand approves or rejects a waiting host.
func ingressDomainDecisionCommand(g *globals, verb, short string) *cli.Command {
	var (
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  verb,
		Args:  "HOST",
		Short: short,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the cluster's tree is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("%s takes one HOST", verb)
			}
			if g.tenant != "" {
				return cli.Usagef("a waiting host is decided in the cluster's tree; leave out --tenant")
			}
			host, err := domainHost(args[0])
			if err != nil {
				return err
			}
			r, err := g.readIngressTree(c, s, control.IngressClusterScope)
			if err != nil {
				return err
			}
			p, ok := r.View.Tree.Points[tree.PointID(tree.PointHost, tree.Address{Host: host})]
			if !ok || !p.Pending {
				return fmt.Errorf("no waiting request for %s", host)
			}
			op, impact := tree.OpDomainApprove, fmt.Sprintf("Approve the host %s for tenant %s; its slots under the host start taking traffic.", host, p.Owner.Tenant)
			if verb == "reject" {
				op, impact = tree.OpDomainReject, fmt.Sprintf("Reject the host %s for tenant %s; the request is dropped.", host, p.Owner.Tenant)
			}
			return g.sendIngressDomain(c, s, id, revision, tree.Op{Op: op, Address: host}, impact)
		}),
	}
}

// domainHost reads HOST: a bare host name, no path or ports.
func domainHost(arg string) (string, error) {
	a, err := tree.ParseAddress(arg)
	if err != nil || a.Path != "/" || a.Ports != nil {
		return "", cli.Usagef("%q is not a host name", arg)
	}
	return a.Host, nil
}

func (g *globals) sendIngressDomain(c *cli.Context, s *session, id cli.IDFlag, revision cli.RevisionFlag, op tree.Op, impact string) error {
	scope := control.IngressClusterScope
	r, err := g.readIngressTree(c, s, scope)
	if err != nil {
		return err
	}
	expected, err := revision.Resolve(func() (uint64, error) { return r.View.Roots[scope], nil })
	if err != nil {
		return err
	}
	return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: []tree.Op{op}}, expected, impact)
}

// stoppingSlotsNote lists the slots that lose their permit when op is
// applied to the tree (a domain handed to another owner takes the place
// from the slots under it); the apps keep running, only the slot stops.
// Empty when none stops or the tree cannot take the op (the plan reports it).
func stoppingSlotsNote(t tree.Tree, op tree.Op) string {
	r, err := tree.Apply(t, tree.Actor{Owner: tree.Owner{Kind: tree.OwnerCluster}, Admin: true}, []tree.Op{op}, 0)
	if err != nil {
		return ""
	}
	before, after := tree.Build(t).Unpermitted(), tree.Build(r.Tree).Unpermitted()
	var stop []string
	for id := range after {
		if _, was := before[id]; !was {
			stop = append(stop, ingressSlotLabel(t.Slots[id]))
		}
	}
	if len(stop) == 0 {
		return ""
	}
	sort.Strings(stop)
	return fmt.Sprintf(" %d slot(s) lose their permit and stop serving (the apps keep running): %s.", len(stop), strings.Join(stop, ", "))
}
