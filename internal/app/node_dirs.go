// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodedirs"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// serveNodeDirs answers SFCP purpose 42 for members: the sub-directory names
// of one directory of this node. The transport already admitted the caller as
// a member that announced the feature; the administrator check was made by
// the node the user spoke to. Nothing is written or kept.
func (r *Runtime) serveNodeDirs() error {
	return r.Mesh.OnNodeDirs(func(_ context.Context, _ *sfcp.Session, body []byte) ([]byte, error) {
		req, err := schema.Decode[nodedirs.Request](body)
		if err != nil || !req.Valid() {
			return nil, sfcp.ErrAdmission
		}
		return json.Marshal(r.listNodeDirs(req))
	})
}

// listNodeDirs lists on this node. A refusal is a code, never host text.
func (r *Runtime) listNodeDirs(req nodedirs.Request) nodedirs.Reply {
	page, err := nodedirs.List(req.Path, req.After, []string{r.stateDir})
	switch {
	case err == nil:
		return nodedirs.Reply{Schema: 1, Page: page}
	case errors.Is(err, nodedirs.ErrPath):
		return nodedirs.Reply{Schema: 1, Code: nodedirs.CodeInvalid}
	case errors.Is(err, nodedirs.ErrNotFound):
		return nodedirs.Reply{Schema: 1, Code: nodedirs.CodeNotFound}
	}
	logsub.Warnf(logsub.Volume, "directory listing of %s failed: %v", req.Path, err)
	return nodedirs.Reply{Schema: 1, Code: nodedirs.CodeFailed}
}

// nodeDirs lists directories of node (owner is its current key): this node
// answers itself, another one is asked over purpose 42, and only when the
// cluster agreed on the feature (a node without it is never dialed).
func (r *Runtime) nodeDirs(ctx context.Context, node string, owner [32]byte, req nodedirs.Request) (nodedirs.Reply, error) {
	if owner == r.commandIdentity().Public || owner == r.Identity.Public {
		return r.listNodeDirs(req), nil
	}
	if !r.Engine().ClusterFeatures().Has(buildinfo.MemberNodeDirsV1) {
		return nodedirs.Reply{}, sfcp.ErrAdmission
	}
	peer, ok := r.Mesh.Peer(sfcp.Identity(owner))
	if !ok || !peer.Member || peer.ID != node {
		return nodedirs.Reply{}, sfcp.ErrAdmission
	}
	session, err := r.Mesh.Dial(ctx, peer)
	if err != nil {
		return nodedirs.Reply{}, err
	}
	raw, _ := json.Marshal(req)
	reply, err := session.CallNodeDirs(ctx, raw)
	if err != nil {
		return nodedirs.Reply{}, err
	}
	out, err := schema.DecodeLenient[nodedirs.Reply](reply)
	if err != nil || out.Schema != 1 {
		return nodedirs.Reply{}, sfcp.ErrAdmission
	}
	return out, nil
}
