// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/observability"
)

// nodeCommand is `sfcli node`: the servers of the cluster.
func nodeCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "node",
		Short: "List and run the nodes of the cluster",
		Sub: []*cli.Command{
			nodeListCommand(g),
			nodeShowCommand(g),
			nodeLedgerCommand(g),
			nodeLostCommand(g),
			nodeAddCommand(g),
			nodeInviteCommand(g),
			nodeVoteCommand(g, "promote"),
			nodeVoteCommand(g, "demote"),
			nodeCordonCommand(g, "cordon"),
			nodeCordonCommand(g, "uncordon"),
			nodeDrainCommand(g),
			nodeLifecycleCommand(g, "isolate"),
			nodeLifecycleCommand(g, "restore"),
			nodeRemoveCommand(g),
			nodeCleanupCommand(g),
			nodeRenewCommand(g),
			nodeRotateKeyCommand(g),
			nodeSetEndpointCommand(g),
			nodeDiagnosticsCommand(g),
			nodeInspectCommand(g),
			nodeLogsCommand(g),
			nodeDisksCommand(g),
			nodeFirewallCommandTree(g),
			nodeTenantsCommand(g),
			nodeShellCommandTree(g),
			nodeKeyCommandTree(g),
			nodeImagesCommand(g),
			nodeImageMergeCommand(g),
			nodeStorageCommandTree(g),
			nodeQuotaCommandTree(g),
			nodeRootCommandTree(g),
		},
	}
}

func nodeArg(args []string, what string) (string, error) {
	if len(args) != 1 {
		return "", cli.Usagef("%s needs one node name", what)
	}
	if !lifecycle.ValidID(args[0]) {
		return "", cli.Usagef("%q is not a valid node name", args[0])
	}
	return args[0], nil
}

// nodeDirectory is one consistent read of the member directory: every page
// came from the same committed revisions.
type nodeDirectory struct {
	Revision           uint64                `json:"revision"`
	RuntimeRevision    uint64                `json:"runtime_revision"`
	OperationEpoch     uint64                `json:"operation_epoch"`
	ConfigurationIndex uint64                `json:"configuration_index"`
	Voters             int                   `json:"voters"`
	Quorum             int                   `json:"quorum"`
	Members            []membership.Entry    `json:"members"`
	Nodes              []membership.NodeView `json:"nodes"`
}

// nodeLabel is how a node is shown: its name, or its id when it has none.
func nodeLabel(name, id string) string {
	if name == "" {
		return id
	}
	return name
}

// id is the server a person's ref names: the live server of that name,
// else a server with that id, else the latest server of that name that
// left (membership.Directory.Resolve). The ref itself when none matches.
func (d nodeDirectory) id(ref string) string {
	for _, e := range d.Members {
		if _, gone := d.goneID(e.Peer.ID); string(e.Peer.Name) == ref && !gone {
			return e.Peer.ID
		}
	}
	for _, e := range d.Members {
		if e.Peer.ID == ref {
			return ref
		}
	}
	id, latest := ref, uint64(0)
	for _, e := range d.Members {
		if string(e.Peer.Name) == ref && e.Revision >= latest {
			id, latest = e.Peer.ID, e.Revision
		}
	}
	return id
}

func (d nodeDirectory) entry(node string) (membership.Entry, bool) {
	node = d.id(node)
	for _, e := range d.Members {
		if e.Peer.ID == node {
			return e, true
		}
	}
	return membership.Entry{}, false
}

// gone reports a server removed from the cluster: its lifecycle is
// removing, removed, retiring or retired. Its member record stays (0.1.0
// never frees the name), but it is no longer a member or voter.
func (d nodeDirectory) gone(node string) (lifecycle.Phase, bool) {
	return d.goneID(d.id(node))
}

func (d nodeDirectory) goneID(id string) (lifecycle.Phase, bool) {
	v, ok := d.viewID(id)
	if !ok {
		return "", false
	}
	switch v.Node.Phase {
	case lifecycle.Removing, lifecycle.Removed, lifecycle.Retiring, lifecycle.Retired:
		return v.Node.Phase, true
	}
	return "", false
}

func (d nodeDirectory) view(node string) (membership.NodeView, bool) {
	return d.viewID(d.id(node))
}

func (d nodeDirectory) viewID(id string) (membership.NodeView, bool) {
	for _, v := range d.Nodes {
		if v.Node.Member.ID == id {
			return v, true
		}
	}
	return membership.NodeView{}, false
}

// readNodes reads every member page. A directory that changes between pages
// is an error, never a mixed view.
func readNodes(ctx context.Context, s *session) (nodeDirectory, error) {
	var d nodeDirectory
	after := ""
	var first *api.MembersReply
	for {
		reply, err := s.Client.MemberPage(ctx, s.Target, s.Stored.Session, after)
		if err != nil {
			return d, err
		}
		if first == nil {
			snapshot := reply
			first = &snapshot
		} else if first.RootRevision != reply.RootRevision || first.RuntimeRevision != reply.RuntimeRevision || first.OperationEpoch != reply.OperationEpoch {
			return d, errors.New("the node list changed while it was read; try again")
		}
		if len(reply.Members) > 8 || len(reply.Nodes) > len(reply.Members) || len(d.Members)+len(reply.Members) > 1024 {
			return d, errors.New("server sent an invalid node page")
		}
		last := after
		for _, entry := range reply.Members {
			if !lifecycle.ValidID(entry.Peer.ID) || entry.Peer.ID <= last {
				return d, errors.New("server sent node pages out of order")
			}
			last = entry.Peer.ID
		}
		d.Members = append(d.Members, reply.Members...)
		d.Nodes = append(d.Nodes, reply.Nodes...)
		if reply.Next == "" {
			break
		}
		if reply.Next != last {
			return d, errors.New("server sent an invalid node page cursor")
		}
		after = reply.Next
	}
	d.Revision, d.RuntimeRevision, d.OperationEpoch = first.RootRevision, first.RuntimeRevision, first.OperationEpoch
	d.ConfigurationIndex, d.Voters, d.Quorum = first.ConfigurationIndex, first.Voters, first.Quorum
	return d, nil
}

func scheduling(c membership.CordonView) string {
	if c.Enabled && c.Reason != "" {
		return "cordoned: " + c.Reason
	}
	if c.Enabled {
		return "cordoned"
	}
	return "open"
}

func voterText(voter bool) string {
	if voter {
		return "yes"
	}
	return "no"
}

func nodeListCommand(g *globals) *cli.Command {
	var all bool
	return &cli.Command{
		Name:  "list",
		Short: "List nodes",
		Long: `Lists the nodes the current tenant may use. With --all, or when no
tenant is set, a system administrator sees every node with its membership
and lifecycle state.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&all, "all", false, "every node in the cluster (system administrator); the default when no tenant is set")
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("list takes no arguments")
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			tenant := ""
			if !all {
				if tenant, err = g.Tenant(s, false); err != nil {
					return err
				}
				// With no tenant to look from, list the whole cluster. The
				// server allows that only for a system administrator.
				all = tenant == ""
			}
			if !all {
				nodes, err := nodeSummaries(ctx, s, tenant, "")
				if err != nil {
					return err
				}
				for _, n := range nodes {
					if n.Admin != nil && n.Admin.Host != nil && len(n.Admin.Host.ForwardBlocks) > 0 {
						fmt.Fprintf(c.Err, "warning: %s: another firewall can block container and TUN traffic (sfcli node firewall show %s)\n", n.Node, n.Node)
					}
				}
				return cli.Print(c.Out, g.output.Format(), nodes, func() cli.Rows {
					t := cli.Rows{Header: []string{"node", "state", "ready", "scheduling", "stale", "build"}}
					for _, n := range nodes {
						state := n.State
						if n.Waiting {
							// The server did not answer in time; the
							// row is what was stored before.
							state = "waiting"
						} else if n.Reason == observability.CodeStorageRootUnavailable {
							var roots []string
							for _, c := range n.FailureCauses {
								if c.Code == observability.CodeStorageRootUnavailable {
									roots = append(roots, c.Task)
								}
							}
							state += " (storage root unavailable: " + strings.Join(roots, ",") + ")"
						} else if n.Reason == control.ReasonAppStepFailed && len(n.FailedSteps) > 0 {
							state += " (app step failed: " + strings.Join(n.FailedSteps, ",") + ")"
						} else if n.State == "unready" && n.Reason != "" {
							// Fixed codes only; the error text is in that
							// server's log.
							state = "unready (" + n.Reason
							if len(n.FailedSteps) > 0 {
								state += ": " + strings.Join(n.FailedSteps, ",")
							}
							state += ")"
						}
						t.Add(nodeLabel("", n.Node), state, n.Ready, scheduling(n.Scheduling), n.Stale, buildText(n.Build))
					}
					return t
				})
			}
			d, err := readNodes(ctx, s)
			if err != nil {
				return err
			}
			return cli.Print(c.Out, g.output.Format(), d, func() cli.Rows {
				t := cli.Rows{Header: []string{"node", "member", "voter", "lifecycle", "scheduling", "pending", "endpoint"}}
				for _, e := range d.Members {
					v, _ := d.view(e.Peer.ID)
					pending := ""
					if v.Node.Pending != nil {
						pending = string(v.Node.Pending.Action) + " " + v.Node.Pending.ID
					}
					member, voter := string(e.Phase), voterText(e.Peer.Voter)
					if phase, gone := d.gone(e.Peer.ID); gone {
						// Removed: its member record is kept, not its membership.
						member, voter = string(phase), "-"
					}
					t.Add(nodeLabel(string(e.Peer.Name), e.Peer.ID), member, voter, v.Node.Phase, scheduling(v.Scheduling), pending, e.Peer.Endpoint)
				}
				return t
			})
		},
	}
}

// nodeSummaries reads every node-summary page for the tenant ("" = system).
func nodeSummaries(ctx context.Context, s *session, tenant, node string) ([]control.NodeSummaryView, error) {
	out := []control.NodeSummaryView{}
	after := ""
	for pages := 0; pages < 256; pages++ {
		page, err := s.Client.NodeSummary(ctx, s.Target, s.Stored.Session, api.NodeObservationQuery{Tenant: tenant, Node: node, After: after})
		if err != nil {
			return nil, err
		}
		out = append(out, page.Nodes...)
		if page.Next == "" {
			return out, nil
		}
		after = page.Next
	}
	return nil, errors.New("too many node pages")
}

// nodeDetail is `node show`: the directory row, the lifecycle view and the
// last observation of one server.
type nodeDetail struct {
	// State is set for a removed server, first, so its kept member record
	// is not read as a member: "retired: removed from the cluster ...".
	State     string                   `json:"state,omitempty"`
	Member    membership.Entry         `json:"member"`
	Lifecycle *membership.NodeView     `json:"lifecycle,omitempty"`
	Summary   *control.NodeSummaryView `json:"summary,omitempty"`
}

// nodeLedgerCommand is `sfcli node ledger`: how full the actor table is.
func nodeLedgerCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "ledger",
		Short: "Show how many logins the request ledger holds (system administrator)",
		Long: `Every login that signs one change stays in the cluster's request ledger until
the ledger epoch rotates. At the limit no change of a new login is admitted.`,
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("ledger takes no arguments")
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			page, err := s.Client.NodeSummary(ctx, s.Target, s.Stored.Session, api.NodeObservationQuery{})
			if err != nil {
				return err
			}
			if page.Ledger == nil {
				return errors.New("only a system administrator can read the ledger use")
			}
			return cli.Print(c.Out, g.output.Format(), page.Ledger, func() cli.Rows {
				t := cli.Rows{Header: []string{"logins held", "limit"}}
				t.Add(page.Ledger.Principals, page.Ledger.Limit)
				return t
			})
		},
	}
}

func nodeShowCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "show",
		Args:  "NODE",
		Short: "Show one node (system administrator)",
		Run: func(c *cli.Context, args []string) error {
			node, err := nodeArg(args, "show")
			if err != nil {
				return err
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			if node, err = g.node(c, s, node); err != nil {
				return err
			}
			shown := g.nodeShown(c, s, node)
			ctx, cancel := g.Deadline(c)
			defer cancel()
			d, err := readNodes(ctx, s)
			if err != nil {
				return err
			}
			e, ok := d.entry(node)
			if !ok {
				return fmt.Errorf("no node %s", shown)
			}
			out := nodeDetail{Member: e}
			if v, ok := d.view(node); ok {
				out.Lifecycle = &v
			}
			if phase, gone := d.gone(node); gone {
				out.State = string(phase) + ": removed from the cluster; not a member or voter any more (the record is kept; the name can be used again after 'sfcli node cleanup')"
				out.Member.Peer.Voter = false
			}
			if nodes, err := nodeSummaries(ctx, s, "", node); err == nil && len(nodes) == 1 {
				out.Summary = &nodes[0]
			}
			return cli.Print(c.Out, g.output.Format(), out, func() cli.Rows { return nodeDetailRows(out) })
		},
	}
}

func nodeDiagnosticsCommand(g *globals) *cli.Command {
	var file, dir string
	var cpuProfile time.Duration
	return &cli.Command{
		Name:  "diagnostics",
		Args:  "NODE",
		Short: "Save a diagnostics bundle (tar.gz, no secrets) of a node",
		Long: `The bundle holds a config summary, the node status, the newest events and
Go pprof profiles: heap and goroutine always, CPU with --cpu-profile. A profile
that does not fit the 64KiB limit is left out (goroutine first, then heap) and
named in Omitted. Open them with go tool pprof.

--cpu-profile is at most 20s: the whole read must answer inside the 30s
handler deadline of the server. For a longer sample run it again (the newest
three CPU profiles also stay on the node, in its profiles directory) and open
them together: go tool pprof a.pb.gz b.pb.gz c.pb.gz merges them.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&file, "out", "", "write the bundle to this new `file` (default NODE-diagnostics.tar.gz)")
			fs.StringVar(&dir, "dir", "", "save the bundle and every inspect topic the node answers into this new `directory` (DIR/<topic>.json, DIR/index.json)")
			fs.DurationVar(&cpuProfile, "cpu-profile", 0, "also record a CPU profile of the node's sfcd for this `duration` (up to 20s; adds it to the request deadline)")
		},
		Run: func(c *cli.Context, args []string) error {
			node, err := nodeArg(args, "diagnostics")
			if err != nil {
				return err
			}
			if cpuProfile < 0 || cpuProfile > control.NodeDiagnosticsMaxCPUProfileSeconds*time.Second {
				return cli.Usagef("--cpu-profile must be between 0 and 20s")
			}
			if file != "" && dir != "" {
				return cli.Usagef("give --out or --dir, not both")
			}
			if dir != "" {
				dir = filepath.Clean(dir)
				if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
					return err
				}
				if err := os.Mkdir(dir, 0o700); err != nil { // a new directory: never mix two collections
					return err
				}
				file = filepath.Join(dir, node+"-diagnostics.tar.gz")
			}
			if file == "" {
				file = node + "-diagnostics.tar.gz"
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			if node, err = g.node(c, s, node); err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(c.Ctx, g.timeout+cpuProfile)
			defer cancel()
			bundle, err := s.Client.NodeDiagnostics(ctx, s.Target, s.Stored.Session, node, cpuProfile)
			if err != nil {
				return err
			}
			f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			_, err = f.Write(bundle.Data)
			if err == nil {
				err = f.Sync()
			}
			if err = errors.Join(err, f.Close()); err != nil {
				return err
			}
			bundle.Data = nil
			fmt.Fprintf(c.Err, "saved %s\n", file)
			if dir != "" {
				if err := saveInspectTopics(ctx, s, node, dir, bundle); err != nil {
					return err
				}
				fmt.Fprintf(c.Err, "saved %s\n", filepath.Join(dir, "index.json"))
			}
			return cli.Print(c.Out, g.output.Format(), diagnosticsView(bundle), nil)
		},
	}
}

// diagnosticsBundleView is what diagnostics prints: the bundle facts with the
// digest as hex (the wire form is a 32-byte array, which prints as 32
// numbers) and without the bytes, which were saved to the file.
type diagnosticsBundleView struct {
	Schema             uint8
	Node, Format       string
	CreatedAt          string
	Bytes, LimitBytes  uint64
	ExpandedLimitBytes uint64
	Digest             string
	Truncated          bool
	Omitted            []string `json:",omitempty"`
}

func diagnosticsView(b control.NodeDiagnosticsBundle) diagnosticsBundleView {
	return diagnosticsBundleView{Schema: b.Schema, Node: b.Node, Format: b.Format, CreatedAt: b.CreatedAt, Bytes: b.Bytes, LimitBytes: b.LimitBytes, ExpandedLimitBytes: b.ExpandedLimitBytes, Digest: hex.EncodeToString(b.Digest[:]), Truncated: b.Truncated, Omitted: b.Omitted}
}

func nodeDisksCommand(g *globals) *cli.Command {
	var all bool
	return &cli.Command{
		Name:  "disks",
		Args:  "[NODE]",
		Short: "Show the disks of nodes",
		Long:  "Shows the disks of the nodes the tenant may use, with --all every disk (system administrator).",
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&all, "all", false, "every node, not only the tenant's (system administrator)")
		},
		Run: func(c *cli.Context, args []string) error {
			node := ""
			if len(args) > 0 {
				var err error
				if node, err = nodeArg(args, "disks"); err != nil {
					return err
				}
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			if node, err = g.node(c, s, node); err != nil {
				return err
			}
			tenant := ""
			if !all {
				if tenant, err = g.Tenant(s, true); err != nil {
					return err
				}
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			disks := []control.NodeDiskView{}
			after := ""
			for pages := 0; ; pages++ {
				if pages == 256 {
					return errors.New("too many disk pages")
				}
				page, err := s.Client.NodeDisks(ctx, s.Target, s.Stored.Session, api.NodeObservationQuery{Tenant: tenant, Node: node, After: after})
				if err != nil {
					return err
				}
				disks = append(disks, page.Disks...)
				if after = page.Next; after == "" {
					break
				}
			}
			return cli.Print(c.Out, g.output.Format(), disks, func() cli.Rows {
				t := cli.Rows{Header: []string{"node", "disk", "mount", "state", "size", "free", "purposes"}}
				for _, d := range disks {
					t.Add(d.Node, d.ID, d.Mount, d.State, sizeText(d.Total), sizeText(d.Available), strings.Join(d.Purposes, ","))
				}
				return t
			})
		},
	}
}

func sizeText(v *uint64) string {
	if v == nil {
		return ""
	}
	return cli.Size(*v).String()
}

func nodeTenantsCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "tenants",
		Args:  "NODE",
		Short: "Show how much of a node each tenant uses (system administrator)",
		Run: func(c *cli.Context, args []string) error {
			node, err := nodeArg(args, "tenants")
			if err != nil {
				return err
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			if node, err = g.node(c, s, node); err != nil {
				return err
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			usage := []control.NodeUsageView{}
			after := ""
			for pages := 0; ; pages++ {
				if pages == 256 {
					return errors.New("too many usage pages")
				}
				page, err := s.Client.NodeTenantUsage(ctx, s.Target, s.Stored.Session, api.NodeTenantUsageQuery{Node: node, After: after})
				if err != nil {
					return err
				}
				usage = append(usage, page.Usage...)
				if after = page.Next; after == "" {
					break
				}
			}
			return cli.Print(c.Out, g.output.Format(), usage, func() cli.Rows {
				t := cli.Rows{Header: []string{"tenant", "cpu used", "memory used", "containers", "cpu quota", "memory quota", "stale"}}
				for _, u := range usage {
					t.Add(u.Tenant, countText(u.CPUUsed), sizeText(u.MemoryUsed), countText(u.Containers), u.QuotaCPU, cli.Size(u.QuotaMemory), u.Stale)
				}
				return t
			})
		},
	}
}

func countText(v *uint64) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(*v)
}

// buildText is the build column: "yes", or why the server does not build.
func buildText(b control.NodeBuildView) string {
	if b.Enabled {
		return "yes"
	}
	return "no (" + b.Reason + ")"
}

// nodeLostCommand is `node lost`: the secrets a force removal accepted losing,
// by kind and id, so they can be set again.
func nodeLostCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "lost",
		Short: "List the secrets lost in a force removal",
		Long: `Lists the secrets that no live node held when a force removal accepted
losing them (--accept-loss), by kind and id; the values are never shown. A
lost value cannot be opened by any node: set it again (a vault value or a
password), and the entry goes away at the next change of the node list.
A system administrator only.`,
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("lost takes no arguments")
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			return printLost(ctx, c, g, s)
		},
	}
}

// printLost reads the lost secrets from the first node-summary page (every
// page carries the list) and prints their names.
func printLost(ctx context.Context, c *cli.Context, g *globals, s *session) error {
	page, err := s.Client.NodeSummary(ctx, s.Target, s.Stored.Session, api.NodeObservationQuery{})
	if err != nil {
		return err
	}
	lost := page.Lost
	if lost == nil {
		lost = []control.LostName{}
	}
	return cli.Print(c.Out, g.output.Format(), lost, func() cli.Rows {
		t := cli.Rows{Header: []string{"kind", "id", "count"}}
		for _, l := range lost {
			id, count := l.ID, ""
			if id == "" {
				id, count = "(every item of this kind)", fmt.Sprint(l.Count)
			}
			t.Add(l.Kind, id, count)
		}
		return t
	})
}
