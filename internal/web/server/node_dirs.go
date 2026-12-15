// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// dirsPage is node-dirs' page for the folder picker: names only.
type dirsPage struct {
	Dirs      []dirView `json:"dirs"`
	Next      string    `json:"next,omitempty"`
	Truncated bool      `json:"truncated,omitempty"`
}

type dirView struct {
	Name    string `json:"name"`
	Mounted bool   `json:"mounted,omitempty"`
}

// GET /nodes/{node}/dirs?path=&after= → node-dirs. System administrators
// only; read on demand, one level, nothing cached. A server that cannot
// answer (an older build, unreachable) is 503 `unavailable`: the screen then
// keeps the typed path.
func (s *Server) handleNodeDirs(w http.ResponseWriter, r *http.Request, ws *webSession) {
	q := r.URL.Query()
	path, after := q.Get("path"), q.Get("after")
	if path == "" {
		s.writeBackendError(w, ws, &httpErr{http.StatusBadRequest, "invalid", "path is required"})
		return
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (dirsPage, error) {
		p, err := c.NodeDirs(ctx, r.PathValue("node"), path, after)
		if err != nil {
			return dirsPage{}, err
		}
		out := dirsPage{Dirs: make([]dirView, 0, len(p.Dirs)), Next: p.Next, Truncated: p.Truncated}
		for _, d := range p.Dirs {
			out.Dirs = append(out.Dirs, dirView{Name: d.Name, Mounted: d.Mounted})
		}
		return out, nil
	})
}
