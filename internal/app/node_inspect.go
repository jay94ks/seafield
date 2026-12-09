// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/clusterapp"
	"github.com/jay94ks/seafield/internal/diagnet"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/workload"
)

// processStarted is when this sfcd process started (topic status).
var processStarted = time.Now()

// nodeInspect answers a node-inspect read here when the topic is this
// server's, else asks that server over Management. A relay checks only
// the envelope and passes Data on undecoded (devel/design/diagnostics.md
// C5).
func (r *Runtime) nodeInspect(ctx context.Context, read control.NodeInspectRead) (control.NodeInspectReply, error) {
	if !read.Valid() {
		return control.NodeInspectReply{}, sfcp.ErrAdmission
	}
	if read.Read.Owner == r.Identity.Public {
		return r.nodeInspectLocal(ctx, read)
	}
	peer, ok := r.Mesh.Peer(sfcp.Identity(read.Read.Owner))
	if !ok || !peer.Member || peer.ID != read.Read.Node {
		return control.NodeInspectReply{}, sfcp.ErrAdmission
	}
	raw, _ := json.Marshal(read)
	reply, err := cluster.CallManagement(ctx, r.Mesh, r.Identity, r.controlPolicy.Cluster, peer, cluster.ManagementRequest{Method: "node-inspect-owner", Input: raw})
	if err != nil {
		return control.NodeInspectReply{}, err
	}
	out, err := schema.DecodeLenient[control.NodeInspectReply](reply.Data)
	if err != nil || !out.Valid(read.Query) {
		return control.NodeInspectReply{}, sfcp.ErrAdmission
	}
	return out, nil
}

// nodeInspectLocal answers one topic of this server after the owner check.
func (r *Runtime) nodeInspectLocal(ctx context.Context, read control.NodeInspectRead) (control.NodeInspectReply, error) {
	current, _, err := r.currentNodeRead(ctx, read.Read)
	if err != nil {
		return control.NodeInspectReply{}, err
	}
	q := read.Query
	var result any
	switch q.Topic {
	case control.InspectStatus:
		result = r.inspectStatus(q.Node, current.Index)
	case control.InspectRefusals:
		page := userauth.RecentRefusals().Page(q.After, control.NodeInspectMaxBytes-1024)
		page.Node = q.Node
		result = page
	case control.InspectWaits:
		result = r.inspectWaits(q.Node)
	case control.InspectProblems:
		result = r.inspectProblems(q.Node, control.NodeInspectMaxBytes-1024)
	case control.InspectEvents:
		logs, omitted, err := r.nodeDiagnosticEvents(q.Node, time.Now().UTC())
		if err != nil {
			return control.NodeInspectReply{}, err
		}
		out := api.InspectEvents{Schema: 1, Node: q.Node, Events: make([]api.InspectEvent, 0, len(logs)), Omitted: omitted}
		for _, e := range logs {
			out.Events = append(out.Events, api.InspectEvent(e))
		}
		if len(out.Omitted) == 0 {
			out.Omitted = nil
		}
		result = out
	case control.InspectJournal:
		result = inspectJournal(q, control.NodeInspectMaxBytes-1024)
	case control.InspectNet:
		if !deepDiagnostics() {
			return offReply(q), nil
		}
		ns, err := r.inspectNamespace(ctx, q.Container)
		if err != nil {
			return control.NodeInspectReply{}, err
		}
		result = fitNet(api.InspectNet{Schema: 1, Node: q.Node, Namespaces: []diagnet.Namespace{ns}}, control.NodeInspectMaxBytes-1024)
	case control.InspectNft:
		if !deepDiagnostics() {
			return offReply(q), nil
		}
		result = inspectNft(q, control.NodeInspectMaxBytes-1024)
	case control.InspectContainer:
		result = r.inspectClusterAppContainer(ctx, q)
	case control.InspectConntrack:
		if !deepDiagnostics() {
			return offReply(q), nil
		}
		result = inspectConntrack(q, control.NodeInspectMaxBytes-1024)
	default:
		return control.NodeInspectReply{}, sfcp.ErrAdmission
	}
	data, err := json.Marshal(result)
	if err != nil {
		return control.NodeInspectReply{}, err
	}
	if len(data) > control.NodeInspectMaxBytes {
		return control.NodeInspectReply{}, sfcp.ErrBudget
	}
	logsub.Infof(logsub.Diag, "node inspect %s read by %q", q.Topic, current.Session.User)
	return control.NodeInspectReplyOf(q, 1, data), nil
}

// inspectStatus is topic status of this server.
func (r *Runtime) inspectStatus(node string, index uint64) api.InspectStatus {
	now := time.Now().UTC()
	out := api.InspectStatus{Schema: 1, Node: node, Version: buildinfo.Version(), Features: []string{}, Started: processStarted.UTC().Format(time.RFC3339Nano), Now: now.Format(time.RFC3339Nano), NowMillis: now.UnixMilli(), Index: index, Debug: []string{}, Network: r.networkEnabled, Workload: r.workload != nil, Ingress: r.ingress != nil}
	for _, f := range buildinfo.Own.List() {
		out.Features = append(out.Features, f.String())
	}
	if e := r.Engine(); e != nil {
		_, id := e.Leader()
		out.Leader, out.IsLeader = string(id), e.IsLeader()
	}
	if g := logsub.Default(); g != nil && g.Levels != nil {
		for _, s := range g.Levels.On() {
			out.Debug = append(out.Debug, string(s))
		}
	}
	return out
}

func (r *Runtime) nodeReadNodeInspect(ctx context.Context, method, key string, input []byte, v cluster.View) (json.RawMessage, error) {
	caller, err := identity.ParseKey(key)
	read, decodeErr := schema.Decode[control.NodeInspectRead](input)
	d, memberErr := r.controlPolicy.Members(v.State)
	if err != nil || decodeErr != nil || memberErr != nil || !d.MemberKey(caller) || !read.Valid() {
		return nil, sfcp.ErrAdmission
	}
	reply, err := r.nodeInspectLocal(ctx, read)
	if err != nil {
		return nil, err
	}
	return json.Marshal(reply)
}

func init() {
	defineNodeRead((*Runtime).nodeReadNodeInspect, true, "node-inspect-owner")
}

// inspectJournal is one page of topic journal: rows from q.After while
// their JSON fits maxBytes (at least one).
func inspectJournal(q control.NodeInspectQuery, maxBytes int) api.InspectJournal {
	rows := reconcile.InspectJournals()
	out := api.InspectJournal{Schema: 1, Node: q.Node, Rows: []api.JournalRow{}, Next: q.After}
	size := 0
	for i := q.After; i < uint64(len(rows)); i++ {
		raw, _ := json.Marshal(rows[i])
		if len(out.Rows) > 0 && size+len(raw)+1 > maxBytes {
			out.More = true
			break
		}
		size += len(raw) + 1
		out.Rows = append(out.Rows, rows[i])
		out.Next = i + 1
	}
	return out
}

// deepDiagnostics is node.yaml diagnostics.enabled of this sfcd.
func deepDiagnostics() bool {
	g := logsub.Default()
	return g != nil && g.Levels != nil && g.Levels.Deep()
}

// offReply answers a deep topic on a server whose node.yaml has
// diagnostics.enabled off.
func offReply(q control.NodeInspectQuery) control.NodeInspectReply {
	r := control.NodeInspectReplyOf(q, 1, []byte("{}"))
	r.Off = true
	return r
}

// fitNet drops neighbors, then routes, from the end until v fits
// maxBytes, and says so in the namespace's Errors.
func fitNet(v api.InspectNet, maxBytes int) api.InspectNet {
	size := func() int { raw, _ := json.Marshal(v); return len(raw) }
	for i := range v.Namespaces {
		ns := &v.Namespaces[i]
		for _, part := range []struct {
			name string
			n    func() int
			cut  func(int)
		}{
			{"neighbors", func() int { return len(ns.Neighbors) }, func(k int) { ns.Neighbors = ns.Neighbors[:k] }},
			{"routes", func() int { return len(ns.Routes) }, func(k int) { ns.Routes = ns.Routes[:k] }},
		} {
			total := part.n()
			for size() > maxBytes && part.n() > 0 {
				part.cut(part.n() / 2)
			}
			if kept := part.n(); kept < total {
				ns.Errors = append(ns.Errors, fmt.Sprintf("%s: cut to %d of %d to fit the reply", part.name, kept, total))
				v.Truncated = true
			}
		}
	}
	return v
}

// inspectNamespace reads the host namespace, or the named container's.
func (r *Runtime) inspectNamespace(ctx context.Context, container string) (diagnet.Namespace, error) {
	if container == "" {
		return diagnet.Host(), nil
	}
	if r.docker == nil {
		return diagnet.Namespace{}, sfcp.ErrAdmission
	}
	got, err := r.docker.ContainerInspect(ctx, container)
	if err != nil {
		return diagnet.Namespace{}, err
	}
	c := got.Container
	if c.State == nil || !c.State.Running || c.NetworkSettings == nil {
		return diagnet.Namespace{Name: strings.TrimPrefix(c.Name, "/"), Errors: []string{"container is not running"}}, nil
	}
	return diagnet.Container(strings.TrimPrefix(c.Name, "/"), c.NetworkSettings.SandboxKey, c.State.Pid)
}

// inspectClusterAppContainer is topic container: the cluster app's own
// container (its fixed name and the org.sfc.cluster-app label), never a
// tenant app's, which sfcli app inspect reads.
func (r *Runtime) inspectClusterAppContainer(ctx context.Context, q control.NodeInspectQuery) api.InspectContainer {
	app := strings.TrimPrefix(q.Container, clusterapp.ContainerName(""))
	out := api.InspectContainer{Schema: 1, Node: q.Node, App: app}
	if _, known := clusterapp.Lookup(app); !known {
		out.Error = fmt.Sprintf("%q is not a cluster app; a tenant app's container is read with sfcli app inspect", q.Container)
		return out
	}
	if r.docker == nil {
		out.Error = "this node has no engine connection"
		return out
	}
	got, err := r.docker.ContainerInspect(ctx, clusterapp.ContainerName(app))
	c := got.Container
	switch {
	case err != nil:
		out.Error = fmt.Sprintf("cluster app %s has no container on this node: %v", app, err)
		return out
	case c.Config == nil || c.Config.Labels["org.sfc.cluster-app"] != app:
		out.Error = fmt.Sprintf("container %s is not the cluster app's own (no org.sfc.cluster-app label)", clusterapp.ContainerName(app))
		return out
	}
	d, err := workload.NativeDetail(c)
	if err != nil {
		out.Error = "the engine's answer was incomplete"
		return out
	}
	out.Detail = &d
	return out
}

// inspectNft reads the nftables ruleset, cutting rules from the end of
// the last chains until it fits maxBytes.
func inspectNft(q control.NodeInspectQuery, maxBytes int) api.InspectNft {
	out := api.InspectNft{Schema: 1, Node: q.Node, Tables: []diagnet.NftTable{}, Legacy: diagnet.LegacyIptables()}
	tables, err := diagnet.Nft(q.Table, q.Grep)
	if err != nil {
		out.Error = "nftables: " + err.Error()
		return out
	}
	out.Tables = tables
	size := func() int { raw, _ := json.Marshal(out); return len(raw) }
	for size() > maxBytes {
		cut := false
		for i := len(out.Tables) - 1; i >= 0 && !cut; i-- {
			t := &out.Tables[i]
			for j := len(t.Chains) - 1; j >= 0 && !cut; j-- {
				if n := len(t.Chains[j].Rules); n > 0 {
					t.Chains[j].Rules = t.Chains[j].Rules[:n/2]
					cut = true
				}
			}
		}
		if !cut {
			break
		}
		out.Truncated = true
	}
	return out
}

// inspectConntrack reads one page of matching flows that fits maxBytes.
func inspectConntrack(q control.NodeInspectQuery, maxBytes int) api.InspectConntrack {
	var f diagnet.ConntrackFilter
	if q.Conntrack != nil {
		f = *q.Conntrack
	}
	out := api.InspectConntrack{Schema: 1, Node: q.Node, Flows: []diagnet.Flow{}, Next: q.After}
	flows, matched, stats, err := diagnet.Conntrack(f, int(min(q.After, 1<<30)), diagnet.ConntrackMax)
	out.Matched, out.Stats = matched, stats
	if err != nil {
		out.Error = "conntrack: " + err.Error()
		return out
	}
	size := 0
	for _, fl := range flows {
		raw, _ := json.Marshal(fl)
		if len(out.Flows) > 0 && size+len(raw)+1 > maxBytes-512 {
			break
		}
		size += len(raw) + 1
		out.Flows = append(out.Flows, fl)
	}
	out.Next = q.After + uint64(len(out.Flows))
	out.More = out.Next < uint64(matched)
	return out
}
