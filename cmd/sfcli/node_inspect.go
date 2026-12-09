// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/diagnet"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// nodeInspectCommand reads one diagnostics topic of one node
// (devel/design/diagnostics.md C4). -o json and -o yaml print the topic
// result as the node wrote it, fields this sfcli does not know included.
func nodeInspectCommand(g *globals) *cli.Command {
	var after uint64
	var container, name, table, grep string
	var ct diagnet.ConntrackFilter
	return &cli.Command{
		Name:  "inspect",
		Args:  "NODE TOPIC [--name APP]",
		Short: "Read one diagnostics topic of a node (" + strings.Join(control.NodeInspectTopics, ", ") + ")",
		Long:  "Reads what one node sees right now, for investigation. It needs the account's diagnostics-read grant for that node (sfcli diagnostics grant). Topics: status (build, features, clock, leader, Raft index, debug features), refusals (recent refused requests), events (recent event log rows), journal (resource journals: desired, applied and in-flight state, without settings), net (links, routes of every table, rules, neighbors, sysctls), nft (the nftables ruleset), conntrack (tracked connections and table stats), problems (event loop steps failing now: since when, how often, the error) and container (a cluster app's container, --name APP such as web: image, command, entrypoint, user, mounts, networks, ports, state, and environment names without values; a tenant app's container is read with sfcli app inspect); net, nft and conntrack need diagnostics.enabled in the node.yaml of that node.",
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&container, "container", "", "net: read this container's network namespace (its name or ID) instead of the node's")
			fs.StringVar(&name, "name", "", "container: the cluster app (web, or its container name sfc-cluster-app-web)")
			fs.StringVar(&table, "table", "", "nft: only this table")
			fs.StringVar(&grep, "grep", "", "nft: only rules containing this text (a mark such as 0x5fc0e9e5 also matches as the kernel holds it)")
			fs.StringVar(&ct.Src, "src", "", "conntrack: original source address or prefix")
			fs.StringVar(&ct.Dst, "dst", "", "conntrack: original destination address or prefix")
			fs.StringVar(&ct.Proto, "proto", "", "conntrack: protocol (tcp, udp, icmp, ...)")
			fs.StringVar(&ct.Mark, "mark", "", "conntrack: mark, 0xVALUE or 0xVALUE/0xMASK")
			fs.IntVar(&ct.Zone, "zone", 0, "conntrack: zone")
			fs.Uint64Var(&after, "after", 0, "refusals, journal: continue from the Next of an earlier read")
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 2 {
				return cli.Usagef("inspect needs NODE TOPIC")
			}
			if name != "" && container != "" {
				return cli.Usagef("--name is for topic container and --container for topic net; give one")
			}
			if name != "" {
				container = name
			}
			q := control.NodeInspectQuery{Node: args[0], Topic: args[1], After: after, Container: container, Table: table, Grep: grep}
			if ct != (diagnet.ConntrackFilter{}) {
				q.Conntrack = &ct
			}
			if !q.Valid() {
				if q.Topic == control.InspectContainer && container == "" {
					return cli.Usagef("topic container needs --name APP (a cluster app such as web)")
				}
				if container != "" || table != "" || grep != "" || q.Conntrack != nil {
					return cli.Usagef("--name goes only with topic container, --container only with topic net, --table and --grep only with nft, --src/--dst/--proto/--mark/--zone only with conntrack, and each must parse")
				}
				return cli.Usagef("unknown node name or topic %q (topics: %s)", q.Topic, strings.Join(control.NodeInspectTopics, ", "))
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			// People name the node; the query keys it by id (lab
			// 2026-12-07: "node inspect jay4" was refused as identity or
			// purpose denied, the id worked).
			if q.Node, err = s.nodeID(ctx, q.Node); err != nil {
				return err
			}
			reply, err := s.Client.NodeInspect(ctx, s.Target, s.Stored.Session, q)
			if err != nil {
				return olderInspectTopic(q, err)
			}
			return printInspect(c, g.output.Format(), reply, time.Now())
		},
	}
}

// olderInspectTopic explains a refusal of a topic an older sfcd may not
// know yet: it refuses an unknown topic as invalid, or answers unavailable
// when the reading server is newer than the node it asks.
func olderInspectTopic(q control.NodeInspectQuery, err error) error {
	var ue *userauth.Error
	if q.Topic == control.InspectProblems && errors.As(err, &ue) && (ue.Code == "invalid" || ue.Code == "unavailable") {
		return fmt.Errorf("%w (an sfcd older than this sfcli does not know topic %s; upgrade %s or read topic waits)", err, q.Topic, q.Node)
	}
	return err
}

// printInspect prints one topic result. Only the table view decodes it
// into this build's types.
func printInspect(c *cli.Context, f cli.Format, reply control.NodeInspectReply, now time.Time) error {
	if reply.Off {
		return fmt.Errorf("topic %s needs deep diagnostics, which are off on %s: set diagnostics.enabled: true in its node.yaml and run systemctl reload sfcd there", reply.Topic, reply.Node)
	}
	if f == cli.JSON || f == cli.YAML {
		var raw any
		if err := json.Unmarshal(reply.Data, &raw); err != nil {
			return err
		}
		return cli.Print(c.Out, f, raw, nil)
	}
	switch reply.Topic {
	case control.InspectStatus:
		var v api.InspectStatus
		if err := json.Unmarshal(reply.Data, &v); err != nil {
			return err
		}
		return cli.Print(c.Out, f, v, func() cli.Rows { return inspectStatusRows(v, now) })
	case control.InspectRefusals:
		var v api.InspectRefusals
		if err := json.Unmarshal(reply.Data, &v); err != nil {
			return err
		}
		if err := cli.Print(c.Out, f, v, func() cli.Rows { return inspectRefusalRows(v) }); err != nil {
			return err
		}
		if v.Gap {
			fmt.Fprintln(c.Err, "(older refusals after the cursor were already dropped)")
		}
		if v.More {
			fmt.Fprintf(c.Err, "(more: sfcli node inspect %s refusals --after %d)\n", reply.Node, v.Next)
		}
		return nil
	case control.InspectEvents:
		var v api.InspectEvents
		if err := json.Unmarshal(reply.Data, &v); err != nil {
			return err
		}
		if err := cli.Print(c.Out, f, v, func() cli.Rows { return inspectEventRows(v) }); err != nil {
			return err
		}
		if len(v.Omitted) > 0 {
			fmt.Fprintf(c.Err, "(omitted: %s)\n", strings.Join(v.Omitted, ", "))
		}
		return nil
	case control.InspectWaits:
		var v api.InspectWaits
		if err := json.Unmarshal(reply.Data, &v); err != nil {
			return err
		}
		return cli.Print(c.Out, f, v, func() cli.Rows { return inspectWaitRows(v) })
	case control.InspectProblems:
		var v api.InspectProblems
		if err := json.Unmarshal(reply.Data, &v); err != nil {
			return err
		}
		if err := cli.Print(c.Out, f, v, func() cli.Rows { return inspectProblemRows(v) }); err != nil {
			return err
		}
		if len(v.Problems) == 0 && v.Omitted == 0 && f != cli.JSON && f != cli.YAML {
			fmt.Fprintln(c.Err, "(no failing step)")
		}
		if v.Omitted > 0 && f != cli.JSON && f != cli.YAML {
			fmt.Fprintf(c.Err, "(%d more failing steps left off to fit the reply)\n", v.Omitted)
		}
		return nil
	case control.InspectNet:
		var v api.InspectNet
		if err := json.Unmarshal(reply.Data, &v); err != nil {
			return err
		}
		return printInspectNet(c, f, v)
	case control.InspectNft:
		var v api.InspectNft
		if err := json.Unmarshal(reply.Data, &v); err != nil {
			return err
		}
		printInspectNft(c, v)
		return nil
	case control.InspectConntrack:
		var v api.InspectConntrack
		if err := json.Unmarshal(reply.Data, &v); err != nil {
			return err
		}
		if err := cli.Print(c.Out, f, v, func() cli.Rows { return inspectConntrackRows(v) }); err != nil {
			return err
		}
		s := v.Stats
		fmt.Fprintf(c.Err, "(%d matched; table %d of %d; drop %d, early_drop %d, insert_failed %d, invalid %d)\n", v.Matched, s.Count, s.Max, s.Drop, s.EarlyDrop, s.InsertFailed, s.Invalid)
		if v.More {
			fmt.Fprintf(c.Err, "(more: add --after %d)\n", v.Next)
		}
		if v.Error != "" {
			fmt.Fprintf(c.Err, "(%s)\n", v.Error)
		}
		return nil
	case control.InspectContainer:
		var v api.InspectContainer
		if err := json.Unmarshal(reply.Data, &v); err != nil {
			return err
		}
		if v.Detail == nil {
			return errors.New(v.Error)
		}
		return cli.Print(c.Out, f, v, func() cli.Rows { return inspectContainerRows(*v.Detail) })
	case control.InspectJournal:
		var v api.InspectJournal
		if err := json.Unmarshal(reply.Data, &v); err != nil {
			return err
		}
		if err := cli.Print(c.Out, f, v, func() cli.Rows { return inspectJournalRows(v) }); err != nil {
			return err
		}
		if v.More {
			fmt.Fprintf(c.Err, "(more: sfcli node inspect %s journal --after %d)\n", reply.Node, v.Next)
		}
		return nil
	}
	return cli.Print(c.Out, f, json.RawMessage(reply.Data), nil)
}

// inspectContainerRows is one field per row, lists joined by spaces.
func inspectContainerRows(d containerops.ContainerDetail) cli.Rows {
	quote := func(args []string) string {
		out := make([]string, len(args))
		for i, a := range args {
			out[i] = strconv.Quote(a)
		}
		return strings.Join(out, " ")
	}
	state := "exited " + strconv.Itoa(d.ExitCode)
	switch {
	case d.Paused:
		state = "paused"
	case d.Restarting:
		state = "restarting"
	case d.Running:
		state = "running"
	}
	if d.OOMKilled {
		state += " (OOM killed)"
	}
	env := make([]string, 0, len(d.Environment))
	for _, e := range d.Environment {
		env = append(env, e.Name)
	}
	var mounts, networks, ports []string
	for _, m := range d.Mounts {
		ro := ""
		if m.ReadOnly {
			ro = ":ro"
		}
		mounts = append(mounts, m.Kind+":"+m.Target+ro)
	}
	for _, n := range d.Networks {
		networks = append(networks, strings.TrimSpace(n.Name+" "+n.IPv4+" "+n.IPv6))
	}
	for _, p := range d.Ports {
		port := strconv.Itoa(int(p.Port)) + "/" + p.Protocol
		if p.HostPort != "" {
			port = p.HostIP + ":" + p.HostPort + "->" + port
		}
		ports = append(ports, port)
	}
	return cli.Rows{Header: []string{"field", "value"}, Rows: [][]string{
		{"name", d.Name}, {"image", d.NativeImage}, {"image id", d.ImageID}, {"state", state},
		{"started", d.StartedAt}, {"finished", d.FinishedAt},
		{"entrypoint", quote(d.Entrypoint)}, {"command", quote(d.Command)}, {"working dir", d.WorkingDir}, {"user", d.User},
		{"read-only root", strconv.FormatBool(d.ReadOnlyRootFS)}, {"privileged", strconv.FormatBool(d.Privileged)},
		{"cap drop", strings.Join(d.CapabilitiesDropped, " ")}, {"cap add", strings.Join(d.CapabilitiesAdded, " ")}, {"security", strings.Join(d.SecurityOptions, " ")},
		{"memory", strconv.FormatInt(d.MemoryBytes, 10)}, {"nano cpus", strconv.FormatInt(d.NanoCPUs, 10)},
		{"stop", d.StopSignal + " " + strconv.Itoa(d.StopGraceSeconds) + "s"}, {"log driver", d.LogDriver},
		{"environment (names)", strings.Join(env, " ")}, {"mounts", strings.Join(mounts, " ")},
		{"networks", strings.Join(networks, ", ")}, {"dns", strings.Join(d.DNS, " ")}, {"ports", strings.Join(ports, " ")},
	}}
}

// inspectWaitRows shows each loop step, then each subscription: what it
// waits on and why it last ran.
func inspectWaitRows(v api.InspectWaits) cli.Rows {
	t := cli.Rows{Header: []string{"name", "on / why", "runs", "last", "next", "error"}}
	at := func(ms uint64) string {
		if ms == 0 {
			return ""
		}
		return time.UnixMilli(int64(ms)).Local().Format(time.RFC3339)
	}
	for _, l := range v.Loops {
		for _, s := range l.Steps {
			runs := fmt.Sprint(s.Runs)
			if s.Skipped != 0 {
				// Drift-only runs skipped because nothing outside moved (EN1).
				runs += fmt.Sprintf(" (+%d skipped)", s.Skipped)
			}
			t.Add(l.Name+"/"+s.Name, strings.Join(s.Why, ","), runs, at(s.LastRun), at(s.Next), s.Error)
		}
		for _, m := range l.Missed {
			t.Add(l.Name+"/"+m.Step, "missed reason (safety pass)", "", at(m.At), "", "")
		}
	}
	for _, s := range v.Subs {
		pending := ""
		if s.Pending {
			pending = " (pending)"
		}
		t.Add(s.Name, strings.Join(s.On, " ")+pending, s.Wakes, at(s.LastAt), "", "")
	}
	return t
}

// inspectProblemRows is one row per failing step, as topic waits names it.
func inspectProblemRows(v api.InspectProblems) cli.Rows {
	t := cli.Rows{Header: []string{"step", "since", "last", "count", "error"}}
	at := func(ms uint64) string {
		if ms == 0 {
			return ""
		}
		return time.UnixMilli(int64(ms)).Local().Format(time.RFC3339)
	}
	for _, p := range v.Problems {
		t.Add(p.Loop+"/"+p.Step, at(p.First), at(p.Last), p.Count, p.Error)
	}
	return t
}

func inspectJournalRows(v api.InspectJournal) cli.Rows {
	gen := func(r reconcile.JournalResource) string {
		if !r.Present {
			return "absent"
		}
		return "gen " + strconv.FormatUint(r.Generation, 10)
	}
	t := cli.Rows{Header: []string{"journal", "key", "desired", "applied", "pending", "holders", "note"}}
	for _, r := range v.Rows {
		pending := ""
		if p := r.Pending; p != nil {
			pending = fmt.Sprintf("%s gen %d %s (#%d)", p.Kind, p.Generation, p.Phase, p.ID)
		}
		var note []string
		if r.Stopped {
			note = append(note, "stopped")
		}
		if r.Uncertain {
			note = append(note, "uncertain write; reopen")
		}
		if r.Retiring != 0 {
			note = append(note, "retiring gen "+strconv.FormatUint(r.Retiring, 10))
		}
		t.Rows = append(t.Rows, []string{filepath.Base(filepath.Dir(r.Journal)) + "/" + filepath.Base(r.Journal), r.Key, gen(r.Desired), gen(r.Applied), pending, strconv.Itoa(r.Consumers), strings.Join(note, ", ")})
	}
	return t
}

func inspectStatusRows(v api.InspectStatus, now time.Time) cli.Rows {
	clock := v.Now
	if v.NowMillis != 0 {
		d := time.Duration(v.NowMillis-now.UnixMilli()) * time.Millisecond
		switch {
		case d.Abs() < time.Second:
			clock += " (same as this computer within 1s)"
		case d > 0:
			clock += fmt.Sprintf(" (%s ahead of this computer)", d.Round(100*time.Millisecond))
		default:
			clock += fmt.Sprintf(" (%s behind this computer)", (-d).Round(100*time.Millisecond))
		}
	}
	leader := v.Leader
	if leader == "" {
		leader = "(none known)"
	} else if v.IsLeader {
		leader += " (this node)"
	}
	none := func(s []string) string {
		if len(s) == 0 {
			return "(none)"
		}
		return strings.Join(s, ", ")
	}
	var parts []string
	for _, p := range []struct {
		on   bool
		name string
	}{{v.Network, "network"}, {v.Workload, "workload"}, {v.Ingress, "ingress"}} {
		if p.on {
			parts = append(parts, p.name)
		}
	}
	return cli.Rows{Header: []string{"field", "value"}, Rows: [][]string{
		{"node", v.Node}, {"version", v.Version}, {"features", none(v.Features)},
		{"started", v.Started}, {"clock", clock}, {"leader", leader},
		{"raft index", strconv.FormatUint(v.Index, 10)}, {"debug", none(v.Debug)}, {"runs", none(parts)},
	}}
}

func inspectRefusalRows(v api.InspectRefusals) cli.Rows {
	t := cli.Rows{Header: []string{"seq", "at", "method", "actor", "code", "why"}}
	for _, e := range v.Entries {
		why := ""
		if e.Refusal != nil {
			why = e.Refusal.Text()
		}
		t.Rows = append(t.Rows, []string{strconv.FormatUint(e.Seq, 10), e.At, e.Method, e.Actor, e.Code, why})
	}
	return t
}

func inspectEventRows(v api.InspectEvents) cli.Rows {
	t := cli.Rows{Header: []string{"at", "kind", "scope", "target", "code", "state"}}
	for _, e := range v.Events {
		var target []string
		for _, s := range []string{e.Tenant, e.App, e.Service} {
			if s != "" {
				target = append(target, s)
			}
		}
		t.Rows = append(t.Rows, []string{time.UnixMilli(int64(e.At)).Local().Format(time.RFC3339), e.Kind, e.Scope, strings.Join(target, "/"), e.Code, e.State})
	}
	return t
}

// printInspectNet prints each namespace as a few tables, as ip(8) would
// show them.
func printInspectNet(c *cli.Context, f cli.Format, v api.InspectNet) error {
	for _, ns := range v.Namespaces {
		fmt.Fprintf(c.Out, "== %s\n", ns.Name)
		links := cli.Rows{Header: []string{"index", "name", "type", "state", "mtu", "master", "addresses"}}
		for _, l := range ns.Links {
			state := l.State
			if !l.Up {
				state += " (admin down)"
			}
			links.Rows = append(links.Rows, []string{strconv.Itoa(l.Index), l.Name, l.Type, state, strconv.Itoa(l.MTU), l.Master, strings.Join(l.Addrs, " ")})
		}
		routes := cli.Rows{Header: []string{"table", "dst", "via", "dev", "src", "proto", "scope", "type", "metric"}}
		for _, r := range ns.Routes {
			routes.Rows = append(routes.Rows, []string{strconv.Itoa(r.Table), r.Dst, r.Gateway, r.Dev, r.Source, r.Protocol, r.Scope, r.Type, strconv.Itoa(r.Priority)})
		}
		rules := cli.Rows{Header: []string{"family", "priority", "from", "to", "fwmark", "iif", "oif", "table"}}
		for _, r := range ns.Rules {
			table := strconv.Itoa(r.Table)
			if r.Goto != 0 {
				table = "goto " + strconv.Itoa(r.Goto)
			}
			if r.Invert {
				table = "not " + table
			}
			rules.Rows = append(rules.Rows, []string{r.Family, strconv.Itoa(r.Priority), r.Src, r.Dst, r.Mark, r.IifName, r.OifName, table})
		}
		neighbors := cli.Rows{Header: []string{"ip", "mac", "dev", "state"}}
		for _, n := range ns.Neighbors {
			neighbors.Rows = append(neighbors.Rows, []string{n.IP, n.MAC, n.Dev, n.State})
		}
		sysctls := cli.Rows{Header: []string{"sysctl", "value"}}
		keys := make([]string, 0, len(ns.Sysctls))
		for k := range ns.Sysctls {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			sysctls.Rows = append(sysctls.Rows, []string{k, ns.Sysctls[k]})
		}
		for _, t := range []struct {
			name string
			rows cli.Rows
		}{{"links", links}, {"routes", routes}, {"rules", rules}, {"neighbors", neighbors}, {"sysctls", sysctls}} {
			fmt.Fprintf(c.Out, "\n-- %s\n", t.name)
			if err := cli.Print(c.Out, f, nil, func() cli.Rows { return t.rows }); err != nil {
				return err
			}
		}
		for _, e := range ns.Errors {
			fmt.Fprintf(c.Err, "(%s %s)\n", ns.Name, e)
		}
	}
	return nil
}

// printInspectNft prints the ruleset shaped like nft list ruleset, each
// expression as sfcd read it.
func printInspectNft(c *cli.Context, v api.InspectNft) {
	for _, t := range v.Tables {
		fmt.Fprintf(c.Out, "table %s %s {\n", t.Family, t.Name)
		if len(t.Sets) > 0 {
			fmt.Fprintf(c.Out, "\t# sets: %s\n", strings.Join(t.Sets, ", "))
		}
		for _, ch := range t.Chains {
			fmt.Fprintf(c.Out, "\tchain %s {\n", ch.Name)
			if ch.Type != "" || ch.Hook != "" {
				fmt.Fprintf(c.Out, "\t\ttype %s hook %s priority %s; policy %s;\n", ch.Type, ch.Hook, ch.Priority, ch.Policy)
			}
			for _, r := range ch.Rules {
				fmt.Fprintf(c.Out, "\t\t%s # handle %d\n", strings.Join(r.Exprs, " | "), r.Handle)
			}
			fmt.Fprintln(c.Out, "\t}")
		}
		fmt.Fprintln(c.Out, "}")
	}
	if len(v.Tables) == 0 {
		fmt.Fprintln(c.Out, "(none)")
	}
	if v.Legacy {
		fmt.Fprintln(c.Err, "(iptables-legacy tables are loaded on this node; nftables cannot show their rules)")
	}
	if v.Truncated {
		fmt.Fprintln(c.Err, "(rules were left out to fit the reply; narrow it with --table or --grep)")
	}
	if v.Error != "" {
		fmt.Fprintf(c.Err, "(%s)\n", v.Error)
	}
}

func inspectConntrackRows(v api.InspectConntrack) cli.Rows {
	t := cli.Rows{Header: []string{"proto", "src", "dst", "reply src", "reply dst", "state", "mark", "zone", "timeout"}}
	for _, fl := range v.Flows {
		zone := ""
		if fl.Zone != 0 {
			zone = strconv.Itoa(fl.Zone)
		}
		t.Rows = append(t.Rows, []string{fl.Proto, fl.Src, fl.Dst, fl.ReplySrc, fl.ReplyDst, fl.State, fl.Mark, zone, strconv.FormatUint(uint64(fl.TimeoutSeconds), 10) + "s"})
	}
	return t
}

// inspectIndex is DIR/index.json of node diagnostics --dir: when the
// topics were read, from which build, and which could not be read.
type inspectIndex struct {
	Schema  uint8
	Node    string
	At      string
	Version string `json:",omitempty"`
	Bundle  string
	Topics  []inspectIndexTopic
}

type inspectIndexTopic struct {
	Topic string
	File  string `json:",omitempty"`
	// Off says the node's node.yaml has diagnostics.enabled off; Error is
	// why the topic could not be read.
	Off   bool   `json:",omitempty"`
	Error string `json:",omitempty"`
}

// saveInspectTopics reads every inspect topic of node (the first page of
// each) into dir, each as the node wrote it, and writes index.json.
func saveInspectTopics(ctx context.Context, s *session, node, dir string, bundle control.NodeDiagnosticsBundle) error {
	index := inspectIndex{Schema: 1, Node: node, At: time.Now().UTC().Format(time.RFC3339), Bundle: node + "-diagnostics.tar.gz", Topics: []inspectIndexTopic{}}
	for _, topic := range control.NodeInspectTopics {
		if topic == control.InspectContainer {
			continue // needs a name; not part of the bundle
		}
		row := inspectIndexTopic{Topic: topic}
		reply, err := s.Client.NodeInspect(ctx, s.Target, s.Stored.Session, control.NodeInspectQuery{Node: node, Topic: topic})
		switch {
		case err != nil:
			row.Error = err.Error()
		case reply.Off:
			row.Off = true
		default:
			row.File = topic + ".json"
			if err := writeNewFile(filepath.Join(dir, row.File), reply.Data); err != nil {
				return err
			}
			if topic == control.InspectStatus {
				var st api.InspectStatus
				if json.Unmarshal(reply.Data, &st) == nil {
					index.Version = st.Version
				}
			}
		}
		index.Topics = append(index.Topics, row)
	}
	raw, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return err
	}
	return writeNewFile(filepath.Join(dir, "index.json"), append(raw, '\n'))
}

// writeNewFile writes a new 0600 file.
func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
