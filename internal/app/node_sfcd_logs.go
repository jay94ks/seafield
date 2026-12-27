// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// nodeSfcdLogs answers a node-sfcd-logs read here when the ring is this
// server's, else asks that server over Management (as nodeLogs does).
func (r *Runtime) nodeSfcdLogs(ctx context.Context, read control.NodeSfcdLogsRead) (control.NodeSfcdLogsPage, error) {
	if !read.Valid() {
		return control.NodeSfcdLogsPage{}, fmt.Errorf("%w: the read request is not valid", sfcp.ErrAdmission)
	}
	if read.Read.Owner == r.Identity.Public {
		return r.nodeSfcdLogsLocal(ctx, read)
	}
	peer, ok := r.Mesh.Peer(sfcp.Identity(read.Read.Owner))
	if !ok || !peer.Member || peer.ID != read.Read.Node {
		return control.NodeSfcdLogsPage{}, fmt.Errorf("%w: this server has no member peer for %s (found %t, member %t, named %q)", sfcp.ErrAdmission, read.Read.Node, ok, peer.Member, peer.ID)
	}
	raw, _ := json.Marshal(read)
	reply, err := cluster.CallManagement(ctx, r.Mesh, r.Identity, r.controlPolicy.Cluster, peer, cluster.ManagementRequest{Method: "node-sfcd-logs-owner", Input: raw})
	if err != nil {
		return control.NodeSfcdLogsPage{}, err
	}
	page, err := schema.DecodeLenient[control.NodeSfcdLogsPage](reply.Data)
	if err != nil {
		return page, fmt.Errorf("%w: the answer of the log's server does not decode: %v", sfcp.ErrAdmission, err)
	}
	if err := page.Check(read.Query); err != nil {
		return page, fmt.Errorf("%w: the answer of the log's server: %v", sfcp.ErrAdmission, err)
	}
	return page, nil
}

// nodeSfcdLogsLocal reads this sfcd's ring after the owner check. Before
// sfcd sets up its log (tests, tools) the ring is empty.
func (r *Runtime) nodeSfcdLogsLocal(ctx context.Context, read control.NodeSfcdLogsRead) (control.NodeSfcdLogsPage, error) {
	if _, _, err := r.currentNodeRead(ctx, read.Read); err != nil {
		return control.NodeSfcdLogsPage{}, err
	}
	var page logsub.Page
	if g := logsub.Default(); g != nil {
		page = g.Ring.Read(read.Query.RingQuery())
	} else {
		page.Next = read.Query.After
	}
	return control.NodeSfcdLogsPageOf(read.Query.Node, page), nil
}

func (r *Runtime) nodeReadNodeSfcdLogs(ctx context.Context, method, key string, input []byte, v cluster.View) (json.RawMessage, error) {
	caller, err := identity.ParseKey(key)
	read, decodeErr := schema.Decode[control.NodeSfcdLogsRead](input)
	d, memberErr := r.controlPolicy.Members(v.State)
	if err != nil || decodeErr != nil || memberErr != nil || !d.MemberKey(caller) || !read.Valid() {
		return nil, sfcp.ErrAdmission
	}
	page, err := r.nodeSfcdLogsLocal(ctx, read)
	if err != nil {
		return nil, err
	}
	return json.Marshal(page)
}

func init() {
	defineNodeRead((*Runtime).nodeReadNodeSfcdLogs, true, "node-sfcd-logs-owner")
}
