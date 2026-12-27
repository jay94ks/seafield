// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

type volumeMountRow struct {
	Node      string `json:"node"`
	Consumers int    `json:"consumers"`
	Writable  bool   `json:"writable"`
	State     string `json:"state"`
	Error     string `json:"error,omitempty"`
}

type volumeMountsView struct {
	Nodes []volumeMountRow `json:"nodes"`
	// Unsupported: this server's sfcd cannot say; the screen shows nothing.
	Unsupported bool `json:"unsupported,omitempty"`
}

// GET /t/{t}/volumes/{name}/mounts?app= → volume-mounts: the servers that use
// the Volume from away. sfcd asks them when this is read.
func (s *Server) handleVolumeMounts(w http.ResponseWriter, r *http.Request, ws *webSession) {
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (volumeMountsView, error) {
		out := volumeMountsView{Nodes: []volumeMountRow{}}
		v, err := findVolume(ctx, c, r.PathValue("t"), r.PathValue("name"), r.URL.Query().Get("app"))
		if err != nil {
			return out, err
		}
		rows, err := c.VolumeMounts(ctx, v.Tenant, control.VolumeSelector{App: v.App, ID: v.Name})
		if errors.Is(err, sfc.ErrNoVolumeMounts) {
			out.Unsupported = true
			return out, nil
		}
		if err != nil {
			return out, err
		}
		for _, x := range rows {
			out.Nodes = append(out.Nodes, volumeMountRow{Node: x.Node, Consumers: x.Consumers, Writable: x.Writable, State: x.State, Error: x.Error})
		}
		return out, nil
	})
}
