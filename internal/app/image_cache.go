// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/logsub"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/images"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/storage"

	cerrdefs "github.com/containerd/errdefs"
)

type cacheItemReceipt struct {
	ID     string
	Sent   bool
	Result *images.CachePart `json:",omitempty"`
}
type cacheReceipt struct {
	Schema                 uint8
	Cluster, Owner, Target [32]byte
	Operation              string
	Items                  []cacheItemReceipt
}

func cacheReceiptKey(operation string) string {
	hash := sha256.Sum256([]byte(operation))
	return "maintenance/image-cache/" + hex.EncodeToString(hash[:])
}
func (r *Runtime) saveCacheReceipt(receipt cacheReceipt) error {
	raw, err := json.Marshal(receipt)
	if err != nil || len(raw) > 32<<10 {
		return images.ErrCachePlan
	}
	return r.reports.Write(map[string][]byte{cacheReceiptKey(receipt.Operation): raw})
}
func (r *Runtime) loadCacheReceipt(work control.ImageCacheWork) (cacheReceipt, error) {
	out := cacheReceipt{Schema: 1, Cluster: r.controlPolicy.Cluster, Owner: r.Identity.Public, Target: work.Plan.Digest(), Operation: work.Operation}
	for _, image := range work.Plan.Images {
		out.Items = append(out.Items, cacheItemReceipt{ID: image.ID})
	}
	raw, err := r.reports.GetBounded(cacheReceiptKey(work.Operation), 32<<10)
	if errors.Is(err, storage.ErrMissing) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	stored, err := schema.Decode[cacheReceipt](raw)
	if err != nil || stored.Schema != 1 || stored.Cluster != out.Cluster || stored.Owner != out.Owner || stored.Target != out.Target || stored.Operation != out.Operation || len(stored.Items) != len(out.Items) {
		return out, images.ErrCachePlan
	}
	for i, item := range stored.Items {
		if item.ID != out.Items[i].ID || item.Result != nil && (!item.Result.Valid() || item.Result.ID != item.ID) {
			return out, images.ErrCachePlan
		}
	}
	return stored, nil
}
func (r *Runtime) cacheWork(ctx context.Context, operation string) (control.ImageCacheWork, error) {
	raw, _ := json.Marshal(control.ImageCacheWorkRequest{Operation: operation})
	reply, err := r.appCall(ctx, "image-cache-work", raw)
	if err != nil {
		return control.ImageCacheWork{}, err
	}
	work, err := schema.Decode[control.ImageCacheWork](reply.Data)
	if err != nil || work.Schema != 1 || work.Cluster != r.controlPolicy.Cluster || work.Owner != r.Identity.Public || work.Operation != operation || !work.Plan.DeleteReady() || work.Plan.Owner != work.Owner || work.Index == 0 || reply.Local || reply.RaftIndex == 0 || reply.CommandIndex < work.Index || len(work.References) != len(work.Plan.Images) || len(work.Parts) > len(work.Plan.Images) {
		return work, sfcp.ErrAdmission
	}
	if _, err = r.Engine().ReadAtLeast(ctx, work.Index); err != nil {
		return work, err
	}
	return work, nil
}
func (r *Runtime) cacheReport(ctx context.Context, work control.ImageCacheWork, action string, part *images.CachePart) error {
	report := control.ImageCacheReport{Schema: 1, Cluster: r.controlPolicy.Cluster, Owner: r.Identity.Public, Operation: work.Operation, Action: action, Expected: work.Revision, RootRevision: work.RootRevision, Epoch: work.Epoch, At: uint64(time.Now().Unix()), Part: part}
	report.Signature = r.sign(control.ImageCacheReportBytes(report))
	_, err := r.report(ctx, "image-cache-report", report, errTunnelProgress)
	return err
}
func (r *Runtime) runImageCache(operation string) {
	r.imageUseMu.Lock()
	defer r.imageUseMu.Unlock()
	ctx := r.ctx
	work, err := r.cacheWork(ctx, operation)
	if err != nil {
		return
	}
	if work.State == "queued" {
		if r.cacheReport(ctx, work, "begin", nil) != nil {
			return
		}
	}
	work, err = r.cacheWork(ctx, operation)
	if err != nil || work.State != "running" {
		return
	}
	receipt, err := r.loadCacheReceipt(work)
	if err != nil {
		logsub.Warnf(logsub.Registry, "image cache original receipt unavailable: operation=%s cause=%v", operation, err)
		return
	}
	for work.State == "running" && len(work.Parts) < len(work.Plan.Images) {
		i := len(work.Parts)
		item := &receipt.Items[i]
		if item.Result == nil {
			r.life.RLock()
			if r.closed || r.docker == nil {
				r.life.RUnlock()
				return
			}
			_, inspectErr := r.docker.ImageInspect(ctx, item.ID)
			if cerrdefs.IsNotFound(inspectErr) {
				item.Result = &images.CachePart{ID: item.ID, State: "already-absent", At: uint64(time.Now().UnixMilli())}
			}
			if item.Result == nil && !work.Allowed {
				if item.Sent {
					r.life.RUnlock()
					return
				}
				item.Result = &images.CachePart{ID: item.ID, State: "failed", Code: "authority-revoked", At: uint64(time.Now().UnixMilli())}
			}
			if item.Result == nil {
				wasSent := item.Sent
				call, cancel := context.WithTimeout(ctx, 30*time.Second)
				part, known, callErr := r.docker.RemoveCachedImage(call, work.Plan.Images[i], func(call context.Context, current images.CacheImage) (uint64, error) {
					fresh, e := r.cacheWork(call, operation)
					if e != nil {
						return 0, e
					}
					if !fresh.Allowed || fresh.State != "running" || len(fresh.Parts) != i || fresh.Plan.Digest() != work.Plan.Digest() {
						return 0, sfcp.ErrAdmission
					}
					private, err := r.privateImageReferences(current.ID)
					if err != nil {
						return 0, err
					}
					return fresh.References[i] + private, nil
				}, func() error { item.Sent = true; return r.saveCacheReceipt(receipt) })
				cancel()
				if known {
					// A new conflict/skip does not settle an earlier request whose
					// reply was lost. That original may still delete later. Only
					// positive absence can release its original admission fence.
					if wasSent && part.State != "removed" && part.State != "already-absent" {
						r.life.RUnlock()
						return
					}
					item.Result = &part
				} else if callErr != nil {
					r.life.RUnlock()
					return
				}
			}
			r.life.RUnlock()
		}
		if item.Result == nil || !item.Result.Valid() || r.saveCacheReceipt(receipt) != nil || ctx.Err() != nil {
			return
		}
		work, err = r.cacheWork(ctx, operation)
		if err != nil || work.State != "running" || len(work.Parts) != i {
			return
		}
		if r.cacheReport(ctx, work, "item", item.Result) != nil {
			return
		}
		work, err = r.cacheWork(ctx, operation)
		if err != nil {
			return
		}
	}
}

// pendingImageCache lists this node's queued or running prunes.
func (r *Runtime) pendingImageCache(v cluster.View) []string {
	jobs, err := r.controlPolicy.ImageCacheJobs(v.State)
	if err != nil {
		return nil
	}
	var out []string
	for _, row := range jobs.Records {
		if row.Plan.Owner == r.Identity.Public && (row.State == "queued" || row.State == "running") {
			out = append(out, row.Operation)
		}
	}
	return out
}
