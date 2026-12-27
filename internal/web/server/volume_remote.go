// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// POST /t/{t}/volumes/{name}/remote {opId, app?, mode, expected}
// → set-volume-remote. expected is the ShareRevision the screen showed, so a
// change made on a stale view is refused. single-writer is refused here while
// two or more users write the Volume.
func (s *Server) handleVolumeRemote(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID     string `json:"opId"`
		App      string `json:"app,omitempty"`
		Mode     string `json:"mode"`
		Expected uint64 `json:"expected"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	s.volumeStep(w, r, ws, req.OpID, req.App, req, func(ctx context.Context, c sfc.Conn, v volumeView) (string, any, uint64, error) {
		switch req.Mode {
		case control.VolumeRemoteOff, control.VolumeRemoteShared:
		case control.VolumeRemoteSingleWriter:
			_, users, err := publicReadAll(ctx, c, "volume-users", v.Tenant, control.PublicReadQuery{Name: v.Name, App: v.App})
			if err != nil {
				return "", nil, 0, err
			}
			us, _, _ := resourceUsers(users, false)
			if writingUsers(us) > 1 {
				return "", nil, 0, &httpErr{http.StatusConflict, "several-writers", "two or more services write this data store"}
			}
		default:
			return "", nil, 0, invalid("mode: single-writer, shared or off")
		}
		if v.ShareRevision == nil {
			return "", nil, 0, &httpErr{http.StatusConflict, "unsupported", "this server's sfcd does not send the remote access setting"}
		}
		return sfc.ActionSetVolumeRemote, control.VolumeRemoteChange{Volume: v.Scope, Mode: req.Mode}, req.Expected, nil
	})
}

// writingUsers counts the services and standalones that mount a Volume for writing.
func writingUsers(us []resourceUser) int {
	n := 0
	for _, u := range us {
		if !u.ReadOnly && (u.Kind == sfc.NetworkUserService || u.Kind == sfc.NetworkUserStandalone) {
			n++
		}
	}
	return n
}
