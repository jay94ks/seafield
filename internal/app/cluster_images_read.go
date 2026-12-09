// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// clusterImagesQuery answers a cluster-images list or discard (cluster
// images step 3b) on the store's server, forwarding it there like node
// logs when this is the entry server.
func (r *Runtime) clusterImagesQuery(ctx context.Context, read control.ClusterImagesRead) (any, error) {
	if !read.Valid() {
		return nil, sfcp.ErrAdmission
	}
	if read.Read.Owner == r.Identity.Public {
		return r.clusterImagesLocal(ctx, read)
	}
	peer, ok := r.Mesh.Peer(sfcp.Identity(read.Read.Owner))
	if !ok || !peer.Member || peer.ID != read.Read.Node {
		return nil, sfcp.ErrAdmission
	}
	raw, _ := json.Marshal(read)
	reply, err := cluster.CallManagement(ctx, r.Mesh, r.Identity, r.controlPolicy.Cluster, peer, cluster.ManagementRequest{Method: "cluster-images-owner", Input: raw})
	if err != nil {
		return nil, err
	}
	if read.Query != nil {
		page, err := schema.Decode[control.ClusterImagesPage](reply.Data)
		if err != nil || !page.Valid(*read.Query) {
			return nil, sfcp.ErrAdmission
		}
		return page, nil
	}
	done, err := schema.Decode[control.ClusterImagesDiscarded](reply.Data)
	if err != nil || !done.Valid(*read.Discard) {
		return nil, sfcp.ErrAdmission
	}
	return done, nil
}

func (r *Runtime) clusterImagesLocal(ctx context.Context, read control.ClusterImagesRead) (any, error) {
	_, view, err := r.currentNodeRead(ctx, read.Read)
	if err != nil {
		return nil, err
	}
	shared := r.sharedImages()
	if read.Discard != nil {
		done := control.ClusterImagesDiscarded{Schema: 1, Node: read.Discard.Node}
		if shared == nil {
			return done, nil
		}
		got, err := shared.Discard(ctx, time.Now(), 0, read.Discard.Digests)
		if err != nil {
			return nil, err
		}
		if got.Blobs > 0 {
			logsub.Infof(logsub.Registry, "cluster images: %s discarded %d unreferenced blobs (%d bytes) now", read.Read.Session.User, got.Blobs, got.Bytes)
		}
		done.Blobs, done.Bytes = got.Blobs, got.Bytes
		return done, nil
	}
	q := *read.Query
	page := control.ClusterImagesPage{Schema: 1, Node: q.Node, Code: "no-store", Blobs: []control.ClusterImagesBlob{}}
	page.Merging = r.controlPolicy.ImageMergeEnabled(view.State, q.Node)
	if shared == nil {
		return page, nil
	}
	page.Code = "ok"
	if vols, err := r.controlPolicy.Volumes(view.State); err == nil {
		if store, ok := vols.ClusterImages(q.Node); ok {
			page.ReservedBytes = int64(min(store.CapacityBytes, uint64(1<<62)))
		}
	}
	return clusterImagesPage(page, shared.List(), q.After), nil
}

// clusterImagesPage fills one page and the store's totals from its blobs
// (sorted by digest).
func clusterImagesPage(page control.ClusterImagesPage, all []registry.SharedBlobView, after string) control.ClusterImagesPage {
	grace := registry.DiscardGrace.Milliseconds()
	for _, v := range all {
		page.Count++
		page.StoredBytes += v.Size
		if len(v.Refs) > 1 {
			page.SavedBytes += v.Size * int64(len(v.Refs)-1)
		}
		if len(v.Refs) == 0 {
			page.Unreferenced++
		}
		if v.Digest <= after || len(page.Blobs) >= control.ClusterImagesPageSize {
			continue
		}
		b := control.ClusterImagesBlob{Digest: v.Digest, Size: v.Size, Refs: len(v.Refs)}
		if len(v.Refs) == 0 {
			b.Unreferenced = int64(v.Unreferenced)
			b.DiscardAt = b.Unreferenced + grace
		}
		page.Blobs = append(page.Blobs, b)
	}
	if len(page.Blobs) == control.ClusterImagesPageSize {
		last := page.Blobs[len(page.Blobs)-1].Digest
		if i, _ := slices.BinarySearchFunc(all, last, func(v registry.SharedBlobView, d string) int { return strings.Compare(v.Digest, d) }); i < len(all)-1 {
			page.Next = last
		}
	}
	return page
}

func (r *Runtime) nodeReadClusterImages(ctx context.Context, method, key string, input []byte, v cluster.View) (json.RawMessage, error) {
	caller, err := identity.ParseKey(key)
	read, decodeErr := schema.Decode[control.ClusterImagesRead](input)
	d, memberErr := r.controlPolicy.Members(v.State)
	if err != nil || decodeErr != nil || memberErr != nil || !d.MemberKey(caller) || !read.Valid() {
		return nil, sfcp.ErrAdmission
	}
	out, err := r.clusterImagesLocal(ctx, read)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func init() {
	defineNodeRead((*Runtime).nodeReadClusterImages, true, "cluster-images-owner")
}
