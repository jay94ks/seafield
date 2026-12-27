// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/upstreamlog"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// dnsCommandTree is `sfcli dns`: how the upstream DNS servers the apps'
// containers ask are doing (devel/design/upstream-dns-levels.md). Each node
// keeps the status in memory and the failures in its own store; nothing
// here changes them.
func dnsCommandTree(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "dns",
		Short: "Show how the upstream DNS servers answer the apps' containers",
		Sub: []*cli.Command{
			dnsStatusCommand(g),
			dnsFailuresCommand(g),
			dnsRecordsCommand(g),
		},
	}
}

// dnsTenant is the explicit --tenant (the context's tenant does not pick
// one, as for egress): "" is the cluster view, for a cluster reader.
func dnsTenant(g *globals) (string, error) {
	if g.tenant != "" && !cliprofile.ValidKeyName(g.tenant) {
		return "", cli.Usagef("--tenant %q is not a valid tenant name", g.tenant)
	}
	return g.tenant, nil
}

func dnsSource(tenant, app string) string {
	if tenant == "" {
		return "cluster app " + app
	}
	return tenant + "/" + app
}

// dnsTime is a Unix ms time in local time; 0 is never.
func dnsTime(ms int64) string {
	if ms == 0 {
		return "-"
	}
	return time.UnixMilli(ms).Local().Format("2006-01-02 15:04:05")
}

// dnsState is one status row's state: ok, failing (with the failed queries
// since the last answer) or not used yet.
func dnsState(s upstreamlog.Status) string {
	switch {
	case s.Failing > 0:
		return "failing " + strconv.FormatUint(s.Failing, 10)
	case s.LastOK > 0:
		return "ok"
	}
	return "not used yet"
}

func dnsMissing(c *cli.Context, missing []string) {
	if len(missing) != 0 {
		fmt.Fprintf(c.Err, "note: no answer from %s; their rows are not shown\n", strings.Join(missing, ", "))
	}
}

func dnsStatusCommand(g *globals) *cli.Command {
	var node string
	return &cli.Command{
		Name:  "status",
		Short: "Show each upstream DNS server's state per node",
		Long: `Shows, per node, each upstream DNS server the containers there asked:
ok, failing (failed queries since its last answer) or not used yet, with the
last answer and failure and the latest answer time. Without --tenant it is
the cluster view (every tenant and the cluster apps; a cluster reader);
--tenant T shows that tenant's apps.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&node, "node", "", "only this `node`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("status takes no arguments")
			}
			tenant, err := dnsTenant(g)
			if err != nil {
				return err
			}
			q := api.DNSUpstreamStatusQuery{Node: node, Tenant: tenant}
			if !q.Valid() {
				return cli.Usagef("--node or --tenant is too long")
			}
			if id, err := g.node(c, s, node); err != nil {
				return err
			} else {
				node = id
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			v, err := s.Client.DNSUpstreamStatus(ctx, s.Target, s.Stored.Session, q)
			if err != nil {
				return err
			}
			dnsMissing(c, v.Missing)
			return cli.Print(c.Out, g.output.Format(), v, func() cli.Rows {
				rows := cli.Rows{Header: []string{"node", "source", "upstream", "state", "last answer", "last failure", "kind", "rtt"}}
				for _, n := range v.Nodes {
					for _, st := range n.Items {
						rtt := "-"
						if st.RTTms > 0 {
							rtt = strconv.Itoa(st.RTTms) + "ms"
						}
						kind := st.LastKind
						if kind == "" {
							kind = "-"
						}
						rows.Add(n.Node, dnsSource(st.Tenant, st.App), st.Upstream, dnsState(st), dnsTime(st.LastOK), dnsTime(st.LastFailure), kind, rtt)
					}
				}
				return rows
			})
		}),
	}
}

// dnsWhen reads --since/--until: an RFC3339 time, or a duration back from
// now (24h). "" is open.
func dnsWhen(flagName, v string, now time.Time) (int64, error) {
	if v == "" {
		return 0, nil
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return now.Add(-d).UnixMilli(), nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil || t.UnixMilli() <= 0 {
		return 0, cli.Usagef("--%s takes an RFC3339 time or a duration back from now such as 24h", flagName)
	}
	return t.UnixMilli(), nil
}

func dnsFailuresCommand(g *globals) *cli.Command {
	var q api.DNSUpstreamFailuresQuery
	var since, until string
	return &cli.Command{
		Name:  "failures",
		Short: "List upstream DNS failures, newest first",
		Long: `Lists the failures the nodes recorded, newest first. A run of the same
failure counts as one row with its count. The queried names are never kept.
Without --tenant it is the cluster view (a cluster reader); --tenant T shows
that tenant's apps, and --app needs it. A page holds --limit rows; the next
page is --after CURSOR (printed at the end, or 'Next' with -o json). The
counts per kind cover every matching row, not only the page.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&q.Node, "node", "", "only this `node`")
			fs.StringVar(&q.App, "app", "", "only this `app` of --tenant")
			fs.StringVar(&q.Upstream, "upstream", "", "only this upstream `address:port`")
			fs.StringVar(&q.Kind, "kind", "", "only this `kind`: "+strings.Join(upstreamlog.Kinds, ", "))
			fs.StringVar(&since, "since", "", "from this RFC3339 `time`, or a duration back from now such as 24h")
			fs.StringVar(&until, "until", "", "up to this RFC3339 `time`, or a duration back from now")
			fs.StringVar(&q.After, "after", "", "the page after this `cursor`")
			fs.IntVar(&q.Limit, "limit", 50, fmt.Sprintf("rows per page (1..%d)", upstreamlog.MaxPage))
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("failures takes no arguments")
			}
			tenant, err := dnsTenant(g)
			if err != nil {
				return err
			}
			q.Tenant = tenant
			if q.App != "" && q.Tenant == "" {
				return cli.Usagef("--app needs --tenant")
			}
			if q.Kind != "" && !slices.Contains(upstreamlog.Kinds, q.Kind) {
				return cli.Usagef("--kind is one of %s", strings.Join(upstreamlog.Kinds, ", "))
			}
			now := time.Now()
			if q.Since, err = dnsWhen("since", since, now); err != nil {
				return err
			}
			if q.Until, err = dnsWhen("until", until, now); err != nil {
				return err
			}
			if !q.Valid() {
				return cli.Usagef("invalid query: --limit 1..%d, --since not after --until, and --after must be a cursor from an earlier page", upstreamlog.MaxPage)
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			page, err := s.Client.DNSUpstreamFailures(ctx, s.Target, s.Stored.Session, q)
			if err != nil {
				return err
			}
			dnsMissing(c, page.Missing)
			if err = cli.Print(c.Out, g.output.Format(), page, func() cli.Rows {
				rows := cli.Rows{Header: []string{"time", "node", "upstream", "source", "kind", "count", "last"}}
				for _, r := range page.Items {
					last := "-"
					if r.Count > 1 {
						last = dnsTime(r.LastAt)
					}
					rows.Add(dnsTime(r.At), r.Node, r.Upstream, dnsSource(r.Tenant, r.App), r.Kind, strconv.FormatUint(r.Count, 10), last)
				}
				return rows
			}); err != nil {
				return err
			}
			if g.output.Format() == cli.Table {
				var counts []string
				for _, k := range upstreamlog.Kinds {
					if n := page.Counts[k]; n > 0 {
						counts = append(counts, fmt.Sprintf("%s %d", k, n))
					}
				}
				if len(counts) != 0 {
					fmt.Fprintf(c.Out, "\nFailed queries by kind: %s\n", strings.Join(counts, ", "))
				}
				if page.Next != "" {
					fmt.Fprintf(c.Out, "More: sfcli dns failures --after %s\n", page.Next)
				}
			}
			return nil
		}),
	}
}
