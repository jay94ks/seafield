// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"flag"
	"fmt"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// sfcli ingress health: the backends an ingress holds down (each answers 503
// until its recheck) and the check that does not wait for the recheck. The
// same two actions as the web's top bar; nothing goes through Raft, the node
// checks the signed request against its own committed state.

type ingressHealthRow struct {
	Node      string `json:"node"`
	Key       string `json:"key"`
	Tenant    string `json:"tenant,omitempty"`
	App       string `json:"app,omitempty"`
	Service   string `json:"service"`
	Backend   string `json:"backend"`
	At        int64  `json:"at,omitempty"`
	RecheckAt int64  `json:"recheckAt,omitempty"`
	LateAt    int64  `json:"lateAt,omitempty"`
}

// ingressHealthNode is one node's answer: how many targets a check
// rescheduled, or why the node did not answer.
type ingressHealthNode struct {
	Node    string `json:"node"`
	Down    int    `json:"down"`
	Checked int    `json:"checked,omitempty"`
	Note    string `json:"note,omitempty"`
}

type ingressHealthOutput struct {
	Down  []ingressHealthRow  `json:"down"`
	Nodes []ingressHealthNode `json:"nodes"`
}

func ingressHealthCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "health",
		Short: "List the backends an ingress holds down, or check them now",
		Long: `A backend the ingress found down answers 503 until its recheck (3 minutes
unless the route says otherwise). 'health list' shows what each node holds
down and when its recheck is; 'health check' cancels those waits and
checks them at the next round, which is what to run after the cause (a
restarted server, a path that came back) is gone.`,
		Sub: []*cli.Command{
			ingressHealthAction(g, "list", "List the backends each node holds down", "list"),
			ingressHealthAction(g, "check", "Check the backends that are down now, without waiting for their recheck", "check"),
		},
	}
}

func ingressHealthAction(g *globals, verb, short, action string) *cli.Command {
	var node string
	return &cli.Command{
		Name:  verb,
		Short: short,
		Long: short + `. Without --node every node the tenant may use is asked; a system
administrator sees every tenant's backends, a tenant user the tenant's own
(a check needs the right to manage the tenant's routes).`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&node, "node", "", "only this `node` (default: every node)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("%s takes no arguments", verb)
			}
			if node != "" && !lifecycle.ValidID(node) {
				return cli.Usagef("--node %q is not a valid node name", node)
			}
			tenant, err := g.Tenant(s, false)
			if err != nil {
				return err
			}
			var ids []string
			if node != "" {
				id, err := g.node(c, s, node)
				if err != nil {
					return err
				}
				ids = []string{id}
			} else {
				ctx, cancel := g.Deadline(c)
				summaries, err := nodeSummaries(ctx, s, tenant, "")
				cancel()
				if err != nil {
					return err
				}
				for _, n := range summaries {
					ids = append(ids, n.Node)
				}
				slices.Sort(ids)
			}
			out := ingressHealthOutput{Down: []ingressHealthRow{}, Nodes: []ingressHealthNode{}}
			failed := 0
			for _, id := range ids {
				ctx, cancel := g.Deadline(c)
				res, err := s.Client.IngressHealth(ctx, s.Target, s.Stored.Session, control.IngressHealth{Node: id, Action: action})
				cancel()
				shown := g.nodeShown(c, s, id)
				n := ingressHealthNode{Node: shown}
				switch {
				case err != nil:
					n.Note = err.Error()
					failed++
				case res.Code == "INGRESS_HEALTH_UNAVAILABLE":
					n.Note = "runs no ingress"
				default:
					n.Down, n.Checked = len(res.Down), res.Checked
					for _, d := range res.Down {
						out.Down = append(out.Down, ingressHealthRow{shown, d.Key, d.Tenant, d.App, d.Service, d.Backend, d.At, d.RecheckAt, d.LateAt})
					}
				}
				out.Nodes = append(out.Nodes, n)
			}
			if err := cli.Print(c.Out, g.output.Format(), out, func() cli.Rows {
				t := cli.Rows{Header: []string{"node", "ingress", "app", "service", "backend", "down since", "recheck"}}
				for _, d := range out.Down {
					app := d.App
					if d.Tenant != "" {
						app = d.Tenant + "/" + d.App
					}
					t.Add(d.Node, d.Key, app, d.Service, d.Backend, healthTime(d.At), healthRecheck(d))
				}
				return t
			}); err != nil {
				return err
			}
			if g.output.Format() == cli.Table {
				for _, n := range out.Nodes {
					switch {
					case n.Note != "":
						fmt.Fprintf(c.Err, "%s: %s\n", n.Node, n.Note)
					case action == "check":
						fmt.Fprintf(c.Err, "%s: %d backend(s) rescheduled for an immediate check\n", n.Node, n.Checked)
					}
				}
			}
			return healthAnswered(failed, len(ids))
		}),
	}
}

// healthAnswered is the command's end: it fails whenever a node that was
// asked gave an error, after what the others answered was printed. A node
// that runs no ingress is not an error.
func healthAnswered(failed, asked int) error {
	switch {
	case failed == 0:
		return nil
	case failed == asked:
		return errors.New("no node answered")
	}
	return fmt.Errorf("%d of %d nodes did not answer", failed, asked)
}

func healthTime(ms int64) string {
	if ms == 0 {
		return "-"
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

// healthRecheck is when the backend is looked at again: its scheduled
// recheck, or the later check it falls back to when no request comes.
func healthRecheck(d ingressHealthRow) string {
	switch {
	case d.RecheckAt != 0:
		return healthTime(d.RecheckAt)
	case d.LateAt != 0:
		return "on the next request, else " + healthTime(d.LateAt)
	}
	return "on the next request"
}
