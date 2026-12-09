// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

type userDeletePlanView struct {
	User      string `json:"user"`
	Username  string `json:"username"`
	Revision  uint64 `json:"revision"`
	Code      string `json:"code,omitempty"`
	Leftovers struct {
		Standalone   int `json:"standalone"`
		BuildUploads int `json:"buildUploads"`
		BuildJobs    int `json:"buildJobs"`
		Total        int `json:"total"`
	} `json:"leftovers"`
	Tombstones    int `json:"tombstones"`
	MaxTombstones int `json:"maxTombstones"`
}

// GET /users/{u}/delete-plan (system administrator): what deleting the
// account would do, for the delete confirmation (sfcd user-delete-plan;
// the delete itself is POST /ops delete-user with Expected = revision).
func (s *Server) handleUserDeletePlan(w http.ResponseWriter, r *http.Request, ws *webSession) {
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (userDeletePlanView, error) {
		var out userDeletePlanView
		u, err := c.UserCredentials(ctx, r.PathValue("u"))
		if err != nil {
			return out, err
		}
		p, err := c.UserDeletePlan(ctx, u.ID)
		if err != nil {
			return out, err
		}
		out.User, out.Username, out.Revision, out.Code = p.User, p.Username, p.Revision, p.Code
		out.Leftovers.Standalone, out.Leftovers.BuildUploads, out.Leftovers.BuildJobs = p.Leftovers.Standalone, p.Leftovers.BuildUploads, p.Leftovers.BuildJobs
		out.Leftovers.Total = p.Leftovers.Total()
		out.Tombstones, out.MaxTombstones = p.Tombstones, p.MaxTombstones
		if out.MaxTombstones == 0 {
			out.MaxTombstones = access.MaxDeletedUsers
		}
		return out, nil
	})
}
