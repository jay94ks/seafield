// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// SetClusterImages seeds node's shared image store: its blobs (any
// order) and totals; Code "no-store" clears it.
func (f *Fake) SetClusterImages(page control.ClusterImagesPage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.w.clusterImages == nil {
		f.w.clusterImages = map[string]control.ClusterImagesPage{}
	}
	page.Blobs = slices.Clone(page.Blobs)
	slices.SortFunc(page.Blobs, func(a, b control.ClusterImagesBlob) int { return strings.Compare(a.Digest, b.Digest) })
	f.w.clusterImages[page.Node] = page
}

// clusterImagesStore is node's seeded store, or an empty no-store page.
func (w *world) clusterImagesStore(node string) control.ClusterImagesPage {
	if p, ok := w.clusterImages[node]; ok && p.Code == "ok" {
		return p
	}
	return control.ClusterImagesPage{Schema: 1, Node: node, Code: "no-store", Blobs: []control.ClusterImagesBlob{}}
}

// ClusterImages: one page of node's shared blobs (system admin in the
// fake, where ManageCluster is the admin).
func (c *fakeConn) ClusterImages(ctx context.Context, q control.ClusterImagesQuery) (control.ClusterImagesPage, error) {
	const m = "cluster-images"
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return control.ClusterImagesPage{}, err
	}
	defer c.unlock()
	if !q.Valid() {
		return control.ClusterImagesPage{}, fail(m, CodeInvalid, "")
	}
	if !c.f.w.admin(user) || !c.f.w.knownNode(q.Node) {
		return control.ClusterImagesPage{}, fail(m, CodeDenied, "")
	}
	store := c.f.w.clusterImagesStore(q.Node)
	page := store
	page.Blobs, page.Next = []control.ClusterImagesBlob{}, ""
	for _, b := range store.Blobs {
		if b.Digest <= q.After {
			continue
		}
		if len(page.Blobs) == control.ClusterImagesPageSize {
			page.Next = page.Blobs[len(page.Blobs)-1].Digest
			break
		}
		page.Blobs = append(page.Blobs, b)
	}
	return page, nil
}

// DiscardClusterImages removes node's unreferenced blobs (the listed ones,
// or all) and lowers the totals by them.
func (c *fakeConn) DiscardClusterImages(ctx context.Context, d control.ClusterImagesDiscard) (control.ClusterImagesDiscarded, error) {
	const m = "cluster-images-discard"
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return control.ClusterImagesDiscarded{}, err
	}
	defer c.unlock()
	if !d.Valid() {
		return control.ClusterImagesDiscarded{}, fail(m, CodeInvalid, "")
	}
	w := c.f.w
	if !w.admin(user) || !w.knownNode(d.Node) {
		return control.ClusterImagesDiscarded{}, fail(m, CodeDenied, "")
	}
	done := control.ClusterImagesDiscarded{Schema: 1, Node: d.Node}
	store, ok := w.clusterImages[d.Node]
	if !ok || store.Code != "ok" {
		return done, nil
	}
	kept := store.Blobs[:0:0]
	for _, b := range store.Blobs {
		if b.Refs == 0 && (len(d.Digests) == 0 || slices.Contains(d.Digests, b.Digest)) {
			done.Blobs++
			done.Bytes += b.Size
			continue
		}
		kept = append(kept, b)
	}
	store.Blobs = kept
	store.Count -= done.Blobs
	store.Unreferenced -= done.Blobs
	store.StoredBytes -= done.Bytes
	w.clusterImages[d.Node] = store
	return done, nil
}
