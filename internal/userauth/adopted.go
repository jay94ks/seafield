// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

var _ = define(api.AdoptedMethod, false, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.AdoptedQuery) (api.AdoptedPage, string) {
	if !slices.Contains(exportbundle.Kinds, q.Kind) {
		return api.AdoptedPage{}, "invalid"
	}
	if !s.manageCluster(view, session) {
		return api.AdoptedPage{}, "denied"
	}
	items, err := s.Policy.Adopted(view.State, q.Kind)
	if err != nil {
		return api.AdoptedPage{}, "unavailable"
	}
	return adoptedPage(q, items), "ok"
})

// adoptedPage sorts the adopted items by old ID and cuts one page after
// q.After.
func adoptedPage(q api.AdoptedQuery, items map[string]control.AdoptedItem) api.AdoptedPage {
	ids := make([]string, 0, len(items))
	for id := range items {
		if id > q.After {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	page := api.AdoptedPage{Kind: q.Kind}
	if len(ids) > api.AdoptedPageSize {
		ids = ids[:api.AdoptedPageSize]
		page.Next = ids[len(ids)-1]
	}
	for _, id := range ids {
		page.Rows = append(page.Rows, api.AdoptedRow{OldID: id, Digest: items[id].Digest, NewID: items[id].NewID})
	}
	return page
}

// Adopted reads what the cluster has adopted of kind, by old ID, collecting
// every page.
func (c Client) Adopted(ctx context.Context, peer sfcp.Peer, session access.Session, kind string) (map[string]control.AdoptedItem, error) {
	out := map[string]control.AdoptedItem{}
	q := api.AdoptedQuery{Kind: kind}
	for pages := 0; pages < 1024; pages++ {
		page, err := call(ctx, c, peer, session, api.AdoptedMethod, q)
		if err != nil {
			return nil, err
		}
		if page.Kind != kind || len(page.Rows) > api.AdoptedPageSize || page.Next != "" && (len(page.Rows) == 0 || page.Next != page.Rows[len(page.Rows)-1].OldID) {
			return nil, sfcp.ErrFrame
		}
		for _, r := range page.Rows {
			if r.OldID <= q.After || r.OldID == "" {
				return nil, sfcp.ErrFrame
			}
			q.After = r.OldID
			out[r.OldID] = control.AdoptedItem{Digest: r.Digest, NewID: r.NewID}
		}
		if page.Next == "" {
			return out, nil
		}
	}
	return nil, sfcp.ErrFrame
}
