// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// appHistoryStatus says whether rotate-app-history would apply to a taken
// down app now. Supported is false where the server cannot tell, and the
// screen then offers nothing.
type appHistoryStatus struct {
	Supported bool   `json:"supported"`
	Revision  uint64 `json:"revision,omitempty"`
	Blocked   string `json:"blocked,omitempty"`
}

func (s *Server) handleAppHistoryStatus(w http.ResponseWriter, r *http.Request, ws *webSession) {
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (appHistoryStatus, error) {
		out, err := c.AppHistoryStatus(ctx, r.PathValue("t"), r.PathValue("app"))
		if errors.Is(err, sfc.ErrNoHistoryStatus) {
			return appHistoryStatus{}, nil
		}
		if err != nil {
			return appHistoryStatus{}, err
		}
		return appHistoryStatus{Supported: true, Revision: out.Revision, Blocked: out.Blocked}, nil
	})
}
