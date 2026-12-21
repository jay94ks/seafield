// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// sfcli domain: the cluster's registered domains (system administrators).
// Certificates link only to hosts inside one. Usage: docs/cli/domain.md.

func domainCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "domain",
		Short: "Manage the cluster's registered domains",
		Long: `A registered domain is a domain point of the ingress tree: it covers its
name and every name below it, and certificates are linked only to hosts
inside one. A domain is owned by one tenant or is cluster-level (no owner).
System administrators add and remove domains with sfcli ingress domain; a
tenant user can list the tenant's own domains with --tenant.`,
		Sub: []*cli.Command{
			domainListCommand(g),
			domainRequestsCommand(g),
			domainCertificatesCommand(g),
			domainResponderCommand(g),
		},
	}
}

type domainRow struct {
	Name    string `json:"name"`
	Unicode string `json:"unicode,omitempty"`
	Tenant  string `json:"tenant,omitempty"`
}

func domainListCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "list",
		Short: "List registered domains (--tenant T: only the domains T owns)",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			// Only an explicit --tenant narrows the list; the context's
			// default tenant does not.
			tenant := g.tenant
			if len(args) != 0 {
				return cli.Usagef("list takes no arguments")
			}
			rows := []domainRow{}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			if tenant != "" {
				if !cli.ValidID(tenant) {
					return cli.Usagef("invalid tenant %q", tenant)
				}
				reply, err := s.Client.QueryTenantDomains(ctx, s.Target, s.Stored.Session, tenant)
				if err != nil {
					return err
				}
				for _, d := range reply.Domains {
					rows = append(rows, domainRow{Name: d, Tenant: tenant})
				}
			} else {
				reply, err := s.Client.IngressTree(ctx, s.Target, s.Stored.Session, control.IngressClusterScope)
				if err != nil {
					return err
				}
				for _, pt := range reply.View.Tree.Points {
					if !pt.Domain {
						continue
					}
					r := domainRow{Name: pt.Address.Host}
					if pt.Owner.Kind == tree.OwnerTenant {
						r.Tenant = pt.Owner.Tenant
					}
					rows = append(rows, r)
				}
				slices.SortFunc(rows, func(a, b domainRow) int { return strings.Compare(a.Name, b.Name) })
			}
			for i := range rows {
				if u := certstore.DisplayDomain(rows[i].Name); u != rows[i].Name {
					rows[i].Unicode = u
				}
			}
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				t := cli.Rows{Header: []string{"domain", "unicode", "owner"}}
				for _, r := range rows {
					owner := r.Tenant
					if owner == "" {
						owner = "(cluster)"
					}
					t.Add(r.Name, r.Unicode, owner)
				}
				return t
			})
		}),
	}
}

func domainResponderCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "acme-responder",
		Short: "Show or set where ingress forwards ACME HTTP-01 challenges",
		Long: `Ingress forwards /.well-known/acme-challenge/ of registered-domain hosts on
its plain HTTP listeners to this IP:port (the web app's ACME responder).
Without one that path answers 404. sfc-web sets it itself when it starts.`,
		Sub: []*cli.Command{
			{
				Name:  "show",
				Short: "Show the responder address",
				Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
					if len(args) != 0 {
						return cli.Usagef("show takes no arguments")
					}
					ctx, cancel := g.Deadline(c)
					defer cancel()
					page, err := s.Client.QueryCertificates(ctx, s.Target, s.Stored.Session, control.CertificateQuery{})
					if err != nil {
						return err
					}
					type row struct {
						Address string `json:"address,omitempty"`
						SetBy   string `json:"set_by,omitempty"`
						SetAt   string `json:"set_at,omitempty"`
					}
					var out row
					if r := page.ACMEResponder; r != nil {
						out = row{r.Address, r.SetBy, time.Unix(r.SetAt, 0).UTC().Format(time.RFC3339)}
					}
					return cli.Print(c.Out, g.output.Format(), out, func() cli.Rows {
						t := cli.Rows{Header: []string{"address", "set by", "set"}}
						if out.Address == "" {
							t.Add("(none)", "", "")
						} else {
							t.Add(out.Address, out.SetBy, out.SetAt)
						}
						return t
					})
				}),
			},
			domainResponderChange(g, "set", "Set the responder IP:port"),
			domainResponderChange(g, "clear", "Clear the responder; the challenge path answers 404"),
		},
	}
}

func domainResponderChange(g *globals, verb, short string) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	args := ""
	if verb == "set" {
		args = "IP:PORT"
	}
	return &cli.Command{
		Name:  verb,
		Args:  args,
		Short: short,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the certificate store is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, a []string) error {
			address := ""
			if verb == "set" {
				if len(a) != 1 {
					return cli.Usagef("set needs one IP:PORT")
				}
				n, ok := certstore.NormalizeResponder(a[0])
				if !ok {
					return cli.Usagef("%q is not an IP:PORT the responder can use (no host name, port 0, zone, 0.0.0.0 or multicast)", a[0])
				}
				address = n
			} else if len(a) != 0 {
				return cli.Usagef("clear takes no arguments")
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			page, err := s.Client.QueryCertificates(ctx, s.Target, s.Stored.Session, control.CertificateQuery{})
			if err != nil {
				return err
			}
			expected, _ := revision.Resolve(func() (uint64, error) { return page.ResponderRevision, nil })
			impact := fmt.Sprintf("Ingress will forward ACME HTTP-01 challenges of registered domains to %s.", address)
			if address == "" {
				impact = "Ingress will stop forwarding ACME HTTP-01 challenges; that path answers 404."
			}
			return g.sendAndPrint(c, s, impact, change{ID: id.Get(), Summary: "acme-responder " + verb + " " + address, Action: "set-acme-responder", Expected: expected, Payload: control.ACMEResponderChange{Address: address}})
		}),
	}
}

// domainRequestsCommand: tenant route hosts under cluster-level domains,
// waiting for (or decided by) a system administrator.
func domainRequestsCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "requests",
		Short: "Tenant route hosts under cluster-level domains, and their approval",
		Long: `A tenant may ask for a host under a cluster-level domain; it is a Pending
host point of the ingress tree until a cluster manager approves it
(domain-approve) or rejects it (domain-reject).`,
		Sub: []*cli.Command{
			domainRequestsListCommand(g),
		},
	}
}

type hostRequestRow struct {
	Tenant    string   `json:"tenant"`
	Host      string   `json:"host"`
	State     string   `json:"state"`
	Apps      []string `json:"apps,omitempty"`
	DecidedBy string   `json:"decided_by,omitempty"`
	DecidedAt string   `json:"decided_at,omitempty"`
}

func domainRequestsListCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "list",
		Short: "List host requests (--tenant T: that tenant's only)",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("list takes no arguments")
			}
			tenant := g.tenant // explicit --tenant only
			if tenant != "" && !cli.ValidID(tenant) {
				return cli.Usagef("invalid tenant %q", tenant)
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			reply, err := s.Client.QueryHostRequests(ctx, s.Target, s.Stored.Session, tenant)
			if err != nil {
				return err
			}
			rows := []hostRequestRow{}
			for _, r := range reply.Requests {
				row := hostRequestRow{Tenant: r.Tenant, Host: r.Host, State: r.State, Apps: r.Apps, DecidedBy: r.DecidedBy}
				if r.DecidedAt > 0 {
					row.DecidedAt = time.Unix(r.DecidedAt, 0).UTC().Format(time.RFC3339)
				}
				rows = append(rows, row)
			}
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				t := cli.Rows{Header: []string{"tenant", "host", "state", "apps", "decided by"}}
				for _, r := range rows {
					t.Add(r.Tenant, r.Host, r.State, strings.Join(r.Apps, ","), r.DecidedBy)
				}
				return t
			})
		}),
	}
}

// domainCertificatesCommand: what a tenant user sees of the certificates
// serving its domains and approved hosts (no chain, no key).
func domainCertificatesCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "certificates",
		Short: "Certificates linked to a tenant's hosts (--tenant T)",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			tenant := g.tenant // explicit --tenant only
			if len(args) != 0 {
				return cli.Usagef("certificates takes no arguments")
			}
			if !cli.ValidID(tenant) {
				return cli.Usagef("certificates needs --tenant")
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			reply, err := s.Client.QueryTenantCertificates(ctx, s.Target, s.Stored.Session, tenant)
			if err != nil {
				return err
			}
			rows := reply.Certificates
			if rows == nil {
				rows = []control.TenantCertificate{}
			}
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				t := cli.Rows{Header: []string{"id", "hosts", "issuer", "expires", "state", "links"}}
				for _, r := range rows {
					t.Add(shortID(r.ID), hostsLabel(r.Hosts), r.Issuer, expiresLabel(r.NotAfter), r.State, len(r.Links))
				}
				return t
			})
		}),
	}
}
