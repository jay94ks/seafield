// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// A cluster built-in registry (sfcd #1122) keeps its data on a cluster-owned
// managed Volume, Scope{Tenant:"", Registry:<id>} (sfcd #1145). Creating
// one takes two ops: POST …/volume (begin-volume-create), then, once the
// Volume is Ready, PUT /cluster/registries/{id} with the authority.

// clusterRegistryVolumeName is the Volume ID inside the registry's
// namespace (@cluster/@registry/<id>/data).
const clusterRegistryVolumeName = "data"

// clusterRegistryVolume is registry id's cluster Volume that is not
// deleted, or nil. The tenant-less volumes list (system administrator)
// also holds the per-node image stores, so rows are picked by Registry.
func clusterRegistryVolume(ctx context.Context, c sfc.Conn, id string) (*volumeView, error) {
	after := ""
	for {
		p, err := volumePage(ctx, c, "", after)
		if err != nil {
			return nil, err
		}
		for i := range p.Items {
			if v := p.Items[i]; v.Scope.Tenant == "" && v.Scope.Registry == id {
				return &v, nil
			}
		}
		if p.Next == "" {
			return nil, nil
		}
		after = p.Next
	}
}

type clusterRegistryVolumeView struct {
	Name          string `json:"name"`
	Node          string `json:"node"`
	Phase         string `json:"phase"`
	CapacityBytes uint64 `json:"capacityBytes,omitempty"`
	Revision      uint64 `json:"revision"`
}

// GET /cluster/registries/{id}/volume → {name, node, phase, capacityBytes?,
// revision}; 404 when the registry has none. phase Reserved / Creating
// while the node makes it, then Ready.
func (s *Server) handleClusterRegistryVolume(w http.ResponseWriter, r *http.Request, ws *webSession) {
	id := r.PathValue("id")
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (clusterRegistryVolumeView, error) {
		v, err := clusterRegistryVolume(ctx, c, id)
		if err != nil {
			return clusterRegistryVolumeView{}, err
		}
		if v == nil {
			return clusterRegistryVolumeView{}, &httpErr{http.StatusNotFound, "not-found", "this registry has no Volume"}
		}
		return clusterRegistryVolumeView{v.Name, v.Node, v.Phase, v.CapacityBytes, v.Revision}, nil
	})
}

// POST /cluster/registries/{id}/volume {opId, node, capacityBytes?} →
// begin-volume-create of Scope{Tenant:"", Registry:id, ID:"data",
// Generation:1}, QuotaMode observe, UID·GID 65532, Mode 0700. The registry
// server runs inside sfcd and keeps its files in its own 0700 subdirectory,
// so the root's owner is not used; 0700 is the narrowest sfcd accepts. The node's cluster quota and limits apply; the Volume never
// moves and is not removed with any app. 409 has-volume when the registry
// already has one.
func (s *Server) handleCreateClusterRegistryVolume(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID          string `json:"opId"`
		Node          string `json:"node"`
		CapacityBytes uint64 `json:"capacityBytes,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, sess sfc.Session) (string, any, uint64, string, error) {
		if !validName(id) || !validName(req.Node) {
			return "", nil, 0, "", invalid("registry ID and node: lowercase letters, digits and '-'")
		}
		if req.CapacityBytes > 1<<40 {
			return "", nil, 0, "", invalid("capacityBytes: at most 1 TiB")
		}
		cur, err := clusterRegistryVolume(ctx, c, id)
		if err != nil {
			return "", nil, 0, "", err
		}
		if cur != nil {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "has-volume", "this registry already has a Volume (" + cur.Phase + ")"}
		}
		scope := volumes.Scope{Cluster: sess.Cluster, Registry: id, ID: clusterRegistryVolumeName, Generation: 1}
		q := control.VolumeCreate{Scope: scope, Node: req.Node, UID: 65532, GID: 65532, Mode: 0o700, QuotaMode: "observe", CapacityBytes: req.CapacityBytes}
		return sfc.ActionBeginVolumeCreate, q, 0, "registry/" + id + "/volume", nil
	})
}

// DELETE /cluster/registries/{id}/volume {opId, expected?} → delete-volume
// with the registry's Volume Scope, Expected = its revision (system
// administrator). Delete the registry first: until it has closed (nothing
// uses the Volume) sfcd refuses (the op ends in conflict). The screen asks
// "전용 Volume도 지울까요?" when a registry is deleted and sends this after.
func (s *Server) handleDeleteClusterRegistryVolume(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID     string `json:"opId"`
		Expected uint64 `json:"expected,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		v, err := clusterRegistryVolume(ctx, c, id)
		if err != nil {
			return "", nil, 0, "", err
		}
		if v == nil {
			return "", nil, 0, "", &httpErr{http.StatusNotFound, "not-found", "this registry has no Volume"}
		}
		return sfc.ActionDeleteVolume, v.Scope, expectedOr(req.Expected, v.Revision), "registry/" + id + "/volume", nil
	})
}
