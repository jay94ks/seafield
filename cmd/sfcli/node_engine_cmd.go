// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/nodeengine"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// diskReadTimeout is how long `node engine --disk` waits for an answer.
const diskReadTimeout = 30 * time.Second

func nodeEngineCommand(g *globals) *cli.Command {
	var disk bool
	return &cli.Command{
		Name:  "engine",
		Args:  "NODE [--disk]",
		Short: "Show a node's container engine (system administrator)",
		Long:  "Reads the engine of one node now: name and versions, node.yaml settings against the ones it started with, the event feed, and each running container's OOM kills and pressure. --disk also measures the engine's data directory, which reads all of it.",
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&disk, "disk", false, "also measure the size of the engine's data directory")
		},
		Run: func(c *cli.Context, args []string) error {
			node, err := nodeArg(args, "engine")
			if err != nil {
				return err
			}
			s, err := openSession(g, c)
			if err != nil {
				return err
			}
			defer s.Close()
			if node, err = g.node(c, s, node); err != nil {
				return err
			}
			ctx, cancel := g.Deadline(c)
			if disk && g.timeout < diskReadTimeout {
				// The node asks its engine what it stores before it answers.
				cancel()
				ctx, cancel = context.WithTimeout(c.Ctx, diskReadTimeout)
			}
			defer cancel()
			reply, err := s.Client.NodeEngine(ctx, s.Target, s.Stored.Session, api.NodeEngineQuery{Node: node, Disk: disk})
			if err != nil {
				return err
			}
			shown := g.nodeShown(c, s, node)
			if reply.Code != "" {
				return fmt.Errorf("the engine of %s did not answer; its sfcd log says why", shown)
			}
			return cli.Print(c.Out, g.output.Format(), reply.Report, func() cli.Rows { return nodeEngineRows(reply.Report) })
		},
	}
}

func nodeEngineRows(r nodeengine.Report) cli.Rows {
	t := cli.Rows{Header: []string{"item", "value"}}
	t.Add("engine", strings.TrimSpace(r.Name+" "+r.Version))
	t.Add("api", r.API)
	if r.RestartUnknown != "" {
		t.Add("restart needed", "unknown: "+r.RestartUnknown)
	} else {
		t.Add("restart needed", r.RestartNeeded)
	}
	setting := func(name string, want, applied any) {
		if fmt.Sprint(want) == fmt.Sprint(applied) {
			t.Add(name, want)
		} else {
			t.Add(name, fmt.Sprintf("%v (running with %v)", want, applied))
		}
	}
	setting("build", r.Settings.Build, r.Applied.Build)
	setting("logs quiet", r.Settings.Quiet, r.Applied.Quiet)
	setting("logs wait", r.Settings.Wait, r.Applied.Wait)
	setting("logs size", cli.Size(r.Settings.LogSize), cli.Size(r.Applied.LogSize))
	t.Add("events", fmt.Sprintf("%d received, %d waiting, %d gaps", r.Event, r.Behind, r.Gaps))
	t.Add("images", r.Images)
	t.Add("volumes", r.Volumes)
	t.Add("networks", r.Networks)
	if r.DiskFailed {
		t.Add("disk", "the engine did not finish in time")
	} else if d := r.Disk; d != nil {
		t.Add("disk images", cli.Size(d.Images))
		t.Add("disk containers", cli.Size(d.Containers))
		t.Add("disk volumes", cli.Size(d.Volumes))
		t.Add("disk build cache", cli.Size(d.BuildCache))
	}
	if r.FileUnread {
		t.Add("node.yaml", "cannot be read now; the settings are those sfcd started with")
	}
	pressure := func(v float64) string {
		if v < 0 {
			return "?"
		}
		return fmt.Sprintf("%.1f%%", v)
	}
	for _, c := range r.Containers {
		line := fmt.Sprintf("cpu %s, memory %s, io %s, oom kills %d", pressure(c.CPU), pressure(c.Memory), pressure(c.IO), c.OOMKills)
		if c.LastOOM > 0 {
			line += ", last " + time.Unix(c.LastOOM, 0).Format(time.RFC3339)
		}
		if q := c.Log; q != nil && q.Busy {
			line += fmt.Sprintf(", log queue busy (limit %s)", cli.Size(uint64(q.Limit)))
		} else if q != nil {
			line += fmt.Sprintf(", log %s of %s", cli.Size(uint64(q.Bytes)), cli.Size(uint64(q.Limit)))
			if q.Dropped > 0 {
				line += fmt.Sprintf(", %d lines dropped unread", q.Dropped)
			}
		}
		t.Add(c.Name, line)
	}
	switch {
	case r.LogsUnknown:
		t.Add("log queues", "this engine does not report them")
	case r.LogsFailed:
		t.Add("log queues", "the engine did not answer")
	case r.LogSince > 0:
		t.Add("log queues", "drops are counted since the engine started, "+time.Unix(r.LogSince, 0).Format(time.RFC3339))
	}
	if r.Truncated {
		t.Add("containers", fmt.Sprintf("only the first %d are shown", nodeengine.MaxContainers))
	}
	return t
}

// engineChange opens the session and names the node for a change.
func engineChange(g *globals, c *cli.Context, args []string, what string, run func(s *session, node, shown string) error) error {
	node, err := nodeArg(args, what)
	if err != nil {
		return err
	}
	s, err := openSession(g, c)
	if err != nil {
		return err
	}
	defer s.Close()
	if node, err = g.node(c, s, node); err != nil {
		return err
	}
	return run(s, node, g.nodeShown(c, s, node))
}

func sendEngineChange(g *globals, c *cli.Context, s *session, change nodeengine.Change) (nodeengine.ChangeResult, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	return s.Client.NodeEngineChange(ctx, s.Target, s.Stored.Session, change)
}

// engineRefusal says why a node did not make a change.
func engineRefusal(shown string, r nodeengine.ChangeResult) error {
	text := map[string]string{
		nodeengine.CodeFileChanged:    "node.yaml changed while this was made; run it again",
		nodeengine.CodeFileLink:       "node.yaml is a symbolic link, which is not edited",
		nodeengine.CodeFileUnwritable: "node.yaml cannot be read or written",
		nodeengine.CodeFileLayout:     "node.yaml is laid out in a way that cannot be edited; change it by hand",
		nodeengine.CodeFileInvalid:    "node.yaml does not pass the check `sfcd check` makes",
		nodeengine.CodeValue:          "the engine does not take this value",
		nodeengine.CodeBusy:           "a restart of the engine is under way",
		nodeengine.CodeRestartFailed:  "the engine did not come back",
		nodeengine.CodeFailed:         "the engine did not answer",
		nodeengine.CodeClock:          "the clock of this computer and the node differ by more than a minute",
		nodeengine.CodeUsed:           "this restart request was already used; run it again",
	}[r.Code]
	if text == "" {
		text = "refused (" + r.Code + ")"
	}
	if r.Reason != "" {
		text += ": " + r.Reason
	}
	return fmt.Errorf("%s: %s", shown, text)
}

func nodeEngineSetCommand(g *globals) *cli.Command {
	var build, quiet, wait, size string
	return &cli.Command{
		Name:  "engine-set",
		Args:  "NODE [--build on|off] [--quiet D] [--wait D] [--size N]",
		Short: "Change a node's engine settings in its node.yaml (system administrator)",
		Long:  "Writes engine.build and engine.logs of one node's node.yaml; other lines and comments stay. The engine uses them after `sfcli node engine-restart`, and log settings reach containers made after that.",
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&build, "build", "", "image builds on this server: on or off")
			fs.StringVar(&quiet, "quiet", "", "engine.logs.quiet, such as 500ms")
			fs.StringVar(&wait, "wait", "", "engine.logs.wait, such as 5s")
			fs.StringVar(&size, "size", "", "engine.logs.size, such as 64MiB")
		},
		Run: func(c *cli.Context, args []string) error {
			change := nodeengine.Change{Action: nodeengine.ActionSave}
			switch build {
			case "":
			case "on", "off":
				on := build == "on"
				change.Build = &on
			default:
				return cli.Usagef("--build is on or off")
			}
			for _, f := range []struct {
				value string
				to    **string
			}{{quiet, &change.Quiet}, {wait, &change.Wait}, {size, &change.Size}} {
				if value := f.value; value != "" {
					*f.to = &value
				}
			}
			if change.Build == nil && change.Quiet == nil && change.Wait == nil && change.Size == nil {
				return cli.Usagef("engine-set needs at least one of --build, --quiet, --wait, --size")
			}
			return engineChange(g, c, args, "engine-set", func(s *session, node, shown string) error {
				ctx, cancel := g.Deadline(c)
				defer cancel()
				read, err := s.Client.NodeEngine(ctx, s.Target, s.Stored.Session, api.NodeEngineQuery{Node: node})
				if err != nil {
					return err
				}
				if read.Code != "" || read.Report.FileDigest == "" {
					return fmt.Errorf("%s does not say what its node.yaml holds: not every server takes engine changes yet, or its file cannot be read", shown)
				}
				change.Node, change.Digest = node, read.Report.FileDigest
				result, err := sendEngineChange(g, c, s, change)
				if err != nil {
					return err
				}
				if result.Code != "" {
					return engineRefusal(shown, result)
				}
				fmt.Fprintf(c.Err, "Saved on %s. Restart its engine to use the settings: sfcli node engine-restart %s\n", shown, shown)
				return nil
			})
		},
	}
}

func nodeEngineRestartCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "engine-restart",
		Args:  "NODE",
		Short: "Restart a node's container engine (system administrator)",
		Long:  "Restarts sfed on one node and waits until it answers. Containers keep running; image builds and exec sessions under way are ended.",
		Run: func(c *cli.Context, args []string) error {
			return engineChange(g, c, args, "engine-restart", func(s *session, node, shown string) error {
				plan, err := sendEngineChange(g, c, s, nodeengine.Change{Node: node, Action: nodeengine.ActionPlan})
				if err != nil {
					return err
				}
				if plan.Code != "" {
					return engineRefusal(shown, plan)
				}
				fmt.Fprintf(c.Err, "Restarting the engine of %s ends %d image builds and %d exec sessions. Containers keep running.\n", shown, plan.Builds, plan.Sessions)
				if err := g.Prompter(c).Confirm("Go ahead?"); err != nil {
					return err
				}
				result, err := sendEngineChange(g, c, s, nodeengine.Change{Node: node, Action: nodeengine.ActionRestart, Time: time.Now().UnixMilli()})
				for err == nil && result.Code == "" && result.Restarting {
					select {
					case <-c.Ctx.Done():
						return c.Ctx.Err()
					case <-time.After(2 * time.Second):
					}
					result, err = sendEngineChange(g, c, s, nodeengine.Change{Node: node, Action: nodeengine.ActionStatus})
				}
				if err != nil {
					return err
				}
				if result.Code != "" {
					return engineRefusal(shown, result)
				}
				fmt.Fprintf(c.Err, "The engine of %s restarted.\n", shown)
				return nil
			})
		},
	}
}
