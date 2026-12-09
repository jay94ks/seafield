// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// A slow or failed VPS join is the admin's to handle (Jay 2026-12-10
// 00:38 KST): have the leader try the SSH step again now, or take the
// vendor's login and finish by hand. Neither changes a record; a join
// that completes goes on the usual way.

// vpsLoginView is GET /system/vps/servers/{name}/login: the vendor's SSH
// login of an installing managed server. It is a root password: the
// answer is never cached or kept by sfc-web.
type vpsLoginView struct {
	Name     string `json:"name"`
	Leader   string `json:"leader"`
	Address  string `json:"address"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	HostKey  string `json:"hostKey,omitempty"`
}

// The leader's SSH dial and vendor read take longer than a plain read.
const vpsManualTimeout = time.Minute

func (s *Server) handleVPSLogin(w http.ResponseWriter, r *http.Request, ws *webSession) {
	name := r.PathValue("name")
	ctx, cancel := context.WithTimeout(r.Context(), vpsManualTimeout)
	defer cancel()
	var login control.VPSLogin
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		var err error
		login, err = c.QueryVPSLogin(ctx, name)
		return err
	})
	if err != nil {
		s.writeBackendError(w, ws, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, vpsLoginView{Name: string(login.Name), Leader: login.Leader, Address: login.Address, Port: login.Port, User: login.User, Password: login.Password, HostKey: login.HostKey})
}

// POST /system/vps/servers/{name}/retry-join: the leader runs the
// server's SSH install and join step on its next round.
func (s *Server) handleVPSRetryJoin(w http.ResponseWriter, r *http.Request, ws *webSession) {
	name := r.PathValue("name")
	ctx, cancel := s.callCtx(r)
	defer cancel()
	var retry control.VPSRetryJoin
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		var err error
		retry, err = c.RetryVPSJoin(ctx, name)
		return err
	})
	if err != nil {
		s.writeBackendError(w, ws, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"name": string(retry.Name), "leader": retry.Leader})
}
