// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"maps"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// Open node shell activity stays out of Raft once the cluster has
// buildinfo.MemberNodeShellActivityMemoryV1: the owner tells the leader over
// Management (a leader read, no commit) and the leader keeps the last value in
// memory. The web page shows it over the committed row, never below it.

const (
	shellLiveEvery = 10 * time.Second
	shellLiveMax   = 256
)

type shellLiveSent struct {
	at      time.Time
	in, out uint64
}

func (r *Runtime) nodeShellActivityInMemory() bool {
	return r.Engine().ClusterFeatures().Has(buildinfo.MemberNodeShellActivityMemoryV1)
}

// sendNodeShellLive is the owner side. It sends at most every
// shellLiveEvery and only when the counters moved.
func (r *Runtime) sendNodeShellLive(ctx context.Context, id string, lastActivity int64, in, out uint64) error {
	r.shellLiveMu.Lock()
	sent := r.shellLiveSent[id]
	r.shellLiveMu.Unlock()
	if time.Since(sent.at) < shellLiveEvery || sent.in == in && sent.out == out {
		return nil
	}
	now := time.Now()
	l := control.NodeShellLive{Schema: 1, Cluster: r.controlPolicy.Cluster, Reporter: r.commandIdentity().Public, Node: r.nodeShell.node,
		SessionID: id, At: now.Unix(), LastActivity: lastActivity, BytesIn: in, BytesOut: out, Sequence: uint64(now.UnixMilli())}
	l.Signature = r.sign(control.NodeShellLiveBytes(l))
	raw, _ := json.Marshal(l)
	if _, err := r.appCall(ctx, "node-shell-live", raw); err != nil {
		return err
	}
	r.shellLiveMu.Lock()
	if r.shellLiveSent == nil || len(r.shellLiveSent) >= shellLiveMax {
		r.shellLiveSent = map[string]shellLiveSent{}
	}
	r.shellLiveSent[id] = shellLiveSent{at: now, in: in, out: out}
	r.shellLiveMu.Unlock()
	return nil
}

func (r *Runtime) nodeReadNodeShellLive(_ context.Context, _, _ string, input []byte, v cluster.View) (json.RawMessage, error) {
	if !r.Engine().IsLeader() {
		return nil, sfcp.ErrAdmission
	}
	var l control.NodeShellLive
	if json.Unmarshal(input, &l) != nil {
		return nil, sfcp.ErrAdmission
	}
	if err := r.controlPolicy.CheckNodeShellLive(v.State, l); err != nil {
		return nil, err
	}
	r.shellLiveMu.Lock()
	defer r.shellLiveMu.Unlock()
	if r.shellLive == nil || len(r.shellLive) >= shellLiveMax {
		r.shellLive = map[string]control.NodeShellLive{}
	}
	if old, ok := r.shellLive[l.SessionID]; !ok || old.Sequence < l.Sequence {
		r.shellLive[l.SessionID] = l
	}
	return json.Marshal(struct{}{})
}

func (r *Runtime) nodeReadNodeShellLiveRead(context.Context, string, string, []byte, cluster.View) (json.RawMessage, error) {
	if !r.Engine().IsLeader() {
		return nil, sfcp.ErrAdmission
	}
	r.shellLiveMu.Lock()
	out := maps.Clone(r.shellLive)
	r.shellLiveMu.Unlock()
	return json.Marshal(out)
}

// readNodeShellLive is the web-side read: the leader's live values, or none
// (the page then shows the committed rows) when they cannot be had.
func (r *Runtime) readNodeShellLive(ctx context.Context) (map[string]control.NodeShellLive, error) {
	if !r.nodeShellActivityInMemory() {
		return nil, nil
	}
	reply, err := r.appCall(ctx, "node-shell-live-read", nil)
	if err != nil {
		return nil, err
	}
	var out map[string]control.NodeShellLive
	if reply.Code != "ok" || json.Unmarshal(reply.Data, &out) != nil {
		return nil, errNoAppLeader
	}
	return out, nil
}

func init() {
	defineNodeRead((*Runtime).nodeReadNodeShellLive, false, "node-shell-live")
	defineNodeRead((*Runtime).nodeReadNodeShellLiveRead, false, "node-shell-live-read")
}
