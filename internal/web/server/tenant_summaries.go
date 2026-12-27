// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

type tenantSummaryRow struct {
	ID       string `json:"id"`
	Phase    string `json:"phase"`
	Enabled  bool   `json:"enabled"`
	Members  int    `json:"members"`
	Nodes    int    `json:"nodes"`
	Apps     int    `json:"apps"`
	Networks int    `json:"networks"`
	Volumes  int    `json:"volumes"`
}

type tenantSummariesView struct {
	Items []tenantSummaryRow `json:"items"`
	// Unsupported: this server's sfcd does not count; the screen shows "—".
	Unsupported bool `json:"unsupported,omitempty"`
}

// GET /api/v1/tenant-summaries: every tenant the session may read, with
// counts. The pages are read here so that the list is one request.
func (s *Server) handleTenantSummaries(w http.ResponseWriter, r *http.Request, ws *webSession) {
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (tenantSummariesView, error) {
		out := tenantSummariesView{Items: []tenantSummaryRow{}}
		after := ""
		for {
			p, err := c.TenantSummaries(ctx, after)
			if errors.Is(err, sfc.ErrNoTenantSummaries) {
				return tenantSummariesView{Items: []tenantSummaryRow{}, Unsupported: true}, nil
			}
			if err != nil {
				return out, err
			}
			for _, x := range p.Items {
				out.Items = append(out.Items, tenantSummaryRow{ID: x.ID, Phase: string(x.Phase), Enabled: x.Enabled, Members: x.Members, Nodes: x.Nodes, Apps: x.Apps, Networks: x.Networks, Volumes: x.Volumes})
			}
			if p.Next == "" || p.Next <= after {
				return out, nil
			}
			after = p.Next
		}
	})
}
