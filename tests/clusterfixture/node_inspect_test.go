// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/diagnet"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// node inspect reads one topic of a server through another server, only
// with that server's diagnostics-read grant (devel/design/diagnostics.md
// C4), and the relay passes the result on in its envelope (C5).
func TestNodeInspectTopics(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	c := New(t, ctx, 2)
	client, session := c.AdminSession()
	status := control.NodeInspectQuery{Node: c.Nodes[1].ID, Topic: control.InspectStatus}
	if _, err := client.NodeInspect(ctx, c.Peer(0), session, status); err == nil || !strings.Contains(err.Error(), "NO_GRANT") {
		t.Fatalf("inspect without a grant: %v", err)
	}
	c.Change(0, "diag-grant", control.DiagnosticsReadAction, 0, control.DiagnosticsReadDelta{Grant: []control.DiagnosticsReadGrant{{User: "u-admin", Nodes: []string{c.Nodes[1].ID}}}})

	reply, err := client.NodeInspect(ctx, c.Peer(0), session, status)
	if err != nil || !reply.Valid(status) {
		t.Fatalf("status = %+v, %v", reply, err)
	}
	var s api.InspectStatus
	if err := json.Unmarshal(reply.Data, &s); err != nil || s.Schema != 1 || s.Node != c.Nodes[1].ID || s.Version == "" || s.Index == 0 || s.Leader == "" {
		t.Fatalf("status = %s (%v)", reply.Data, err)
	}
	if d := time.Since(time.UnixMilli(s.NowMillis)).Abs(); d > time.Minute {
		t.Fatalf("status clock %s off", d)
	}

	// The refusal above is in the refusal ring (one per process here).
	refusals := control.NodeInspectQuery{Node: c.Nodes[1].ID, Topic: control.InspectRefusals}
	reply, err = client.NodeInspect(ctx, c.Peer(0), session, refusals)
	if err != nil {
		t.Fatal(err)
	}
	var r api.InspectRefusals
	if err := json.Unmarshal(reply.Data, &r); err != nil || len(r.Entries) == 0 || r.Next != r.Entries[len(r.Entries)-1].Seq {
		t.Fatalf("refusals = %s (%v)", reply.Data, err)
	}
	found := false
	for _, e := range r.Entries {
		found = found || e.Method == api.NodeInspectMethod.Name && e.Refusal != nil && e.Refusal.Code == api.RefuseNoGrant
	}
	if !found {
		t.Fatalf("NO_GRANT refusal missing: %s", reply.Data)
	}
	refusals.After = r.Next
	if reply, err = client.NodeInspect(ctx, c.Peer(0), session, refusals); err != nil || json.Unmarshal(reply.Data, &r) != nil || len(r.Entries) != 0 {
		t.Fatalf("refusals after the cursor = %s, %v", reply.Data, err)
	}

	events := control.NodeInspectQuery{Node: c.Nodes[1].ID, Topic: control.InspectEvents}
	reply, err = client.NodeInspect(ctx, c.Peer(1), session, events)
	var e api.InspectEvents
	if err != nil || json.Unmarshal(reply.Data, &e) != nil || e.Schema != 1 || e.Node != c.Nodes[1].ID || e.Events == nil {
		t.Fatalf("events = %s, %v", reply.Data, err)
	}

	// journal lists the open reconcile journals without their specs.
	journal := control.NodeInspectQuery{Node: c.Nodes[1].ID, Topic: control.InspectJournal}
	reply, err = client.NodeInspect(ctx, c.Peer(0), session, journal)
	var j api.InspectJournal
	if err != nil || json.Unmarshal(reply.Data, &j) != nil || j.Schema != 1 || j.Rows == nil || j.Next != uint64(len(j.Rows)) || strings.Contains(string(reply.Data), `"Spec"`) {
		t.Fatalf("journal = %.300s, %v", reply.Data, err)
	}

	// net needs node.yaml diagnostics.enabled: off answers Off, on reads
	// the host namespace through netlink.
	g := logsub.New(os.Stderr, 0)
	logsub.SetDefault(g)
	netq := control.NodeInspectQuery{Node: c.Nodes[1].ID, Topic: control.InspectNet}
	if reply, err = client.NodeInspect(ctx, c.Peer(0), session, netq); err != nil || !reply.Off {
		t.Fatalf("net with diagnostics off = %+v, %v", reply, err)
	}
	g.Levels.SetDeep(true)
	reply, err = client.NodeInspect(ctx, c.Peer(0), session, netq)
	var n api.InspectNet
	if err != nil || reply.Off || json.Unmarshal(reply.Data, &n) != nil || len(n.Namespaces) != 1 || n.Namespaces[0].Name != "host" || len(n.Namespaces[0].Links) == 0 {
		t.Fatalf("net = %.300s, %v", reply.Data, err)
	}

	// nft reads the ruleset (the fixture's own namespace, so only check
	// the shape: it answers, with tables or none).
	nftq := control.NodeInspectQuery{Node: c.Nodes[1].ID, Topic: control.InspectNft, Grep: "0x5fc0e9e5"}
	reply, err = client.NodeInspect(ctx, c.Peer(0), session, nftq)
	var nf api.InspectNft
	if err != nil || reply.Off || json.Unmarshal(reply.Data, &nf) != nil || nf.Schema != 1 || nf.Tables == nil {
		t.Fatalf("nft = %.300s, %v", reply.Data, err)
	}

	// conntrack answers with its stats (flows may be none here).
	ctq := control.NodeInspectQuery{Node: c.Nodes[1].ID, Topic: control.InspectConntrack, Conntrack: &diagnet.ConntrackFilter{Proto: "tcp"}}
	reply, err = client.NodeInspect(ctx, c.Peer(0), session, ctq)
	var ct api.InspectConntrack
	if err != nil || reply.Off || json.Unmarshal(reply.Data, &ct) != nil || ct.Schema != 1 || ct.Flows == nil {
		t.Fatalf("conntrack = %.300s, %v", reply.Data, err)
	}

	// node-0 is not granted.
	if _, err := client.NodeInspect(ctx, c.Peer(1), session, control.NodeInspectQuery{Node: c.Nodes[0].ID, Topic: control.InspectStatus}); err == nil {
		t.Fatal("inspect of an ungranted server")
	}
}
