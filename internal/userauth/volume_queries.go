// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"

	"github.com/jay94ks/seafield/internal/sfcp"
)

func (c Client) VolumePage(ctx context.Context, target sfcp.Peer, session access.Session, tenant, after string) (api.VolumesPage, error) {
	return call(ctx, c, target, session, api.VolumesMethod, api.VolumePageQuery{Tenant: tenant, After: after})
}

func (c Client) VolumeBackupPage(ctx context.Context, target sfcp.Peer, session access.Session, tenant, after string) (api.VolumeBackupsPage, error) {
	return call(ctx, c, target, session, api.VolumeBackupsMethod, api.VolumePageQuery{Tenant: tenant, After: after})
}

func (c Client) VolumeRestorePage(ctx context.Context, target sfcp.Peer, session access.Session, tenant, after string) (api.VolumeRestoresPage, error) {
	return call(ctx, c, target, session, api.VolumeRestoresMethod, api.VolumePageQuery{Tenant: tenant, After: after})
}

func (c Client) VolumeArchivePage(ctx context.Context, target sfcp.Peer, session access.Session, tenant, after string) (api.VolumeArchivesPage, error) {
	return call(ctx, c, target, session, api.VolumeArchivesMethod, api.VolumePageQuery{Tenant: tenant, After: after})
}

func (c Client) VolumeUsage(ctx context.Context, target sfcp.Peer, session access.Session, tenant string, selector control.VolumeSelector) (api.VolumeUsageReply, error) {
	reply, _, err := c.VolumeUsageRoute(ctx, target, session, tenant, selector)
	return reply, err
}

// VolumeUsageRoute is VolumeUsage with the servers that answered and relayed.
func (c Client) VolumeUsageRoute(ctx context.Context, target sfcp.Peer, session access.Session, tenant string, selector control.VolumeSelector) (api.VolumeUsageReply, api.Route, error) {
	reply, route, err := callRoute(ctx, c, target, session, api.VolumeUsageMethod, api.VolumeQuery{Tenant: tenant, Volume: selector})
	if err != nil {
		return api.VolumeUsageReply{}, api.Route{}, err
	}
	v := reply.Usage
	if v.Schema != 1 || v.Scope.Cluster != c.Cluster || v.Scope.Tenant != tenant || v.Scope.App != selector.App || v.Scope.ID != selector.ID || v.QuotaMode != "observe" || v.Snapshot || reply.Index == 0 || reply.RootRevision == 0 {
		return api.VolumeUsageReply{}, api.Route{}, sfcp.ErrAdmission
	}
	return reply, route, nil
}

func (c Client) VolumeMounts(ctx context.Context, target sfcp.Peer, session access.Session, tenant string, selector control.VolumeSelector) (api.VolumeMountsReply, error) {
	reply, err := call(ctx, c, target, session, api.VolumeMountsMethod, api.VolumeQuery{Tenant: tenant, Volume: selector})
	if err != nil {
		return api.VolumeMountsReply{}, err
	}
	if reply.Scope.Cluster != c.Cluster || reply.Scope.Tenant != tenant || reply.Scope.App != selector.App || reply.Scope.ID != selector.ID {
		return api.VolumeMountsReply{}, sfcp.ErrAdmission
	}
	return reply, nil
}

func (c Client) VolumeBackupSource(ctx context.Context, target sfcp.Peer, session access.Session, tenant string, q control.VolumeSelector) (api.VolumeBackupSourceReply, error) {
	reply, err := call(ctx, c, target, session, api.VolumeBackupSourceMethod, api.VolumeQuery{Tenant: tenant, Volume: q})
	if err != nil {
		return api.VolumeBackupSourceReply{}, err
	}
	if !reply.Source.Valid(c.Cluster, tenant, q) || reply.VolumeRevision == 0 || reply.ModuleEpoch == 0 || reply.RootRevision == 0 || reply.Index == 0 {
		return api.VolumeBackupSourceReply{}, sfcp.ErrAdmission
	}
	return reply, nil
}

func (c Client) VolumeFilePlan(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q control.VolumeFileQuery) (control.VolumeFilePlan, error) {
	plan, err := call(ctx, c, peer, session, api.VolumeFilePlanMethod, api.VolumeFilePlanQuery{Tenant: tenant, File: q})
	if err != nil {
		return control.VolumeFilePlan{}, err
	}
	if plan.Change.Scope.Cluster != c.Cluster || plan.Change.Scope.Tenant != tenant || plan.Change.Scope.App != q.App || plan.Change.Scope.ID != q.Volume || plan.Change.Path != q.Path || plan.Revision == 0 || !plan.Change.Valid(q.Method) {
		return control.VolumeFilePlan{}, sfcp.ErrAdmission
	}
	return plan, nil
}

func (c Client) VolumeFileStatus(ctx context.Context, peer sfcp.Peer, session access.Session, tenant, id string) (control.VolumeFileView, error) {
	status, err := call(ctx, c, peer, session, api.VolumeFileStatusMethod, api.VolumeFileStatusQuery{Tenant: tenant, ID: id})
	if err != nil {
		return control.VolumeFileView{}, err
	}
	if status.ID != id || status.Request.Scope.Cluster != c.Cluster || status.Request.Scope.Tenant != tenant {
		return control.VolumeFileView{}, sfcp.ErrAdmission
	}
	return status, nil
}

// authorizeVolumeRead allows Read on the tenant, or ManageCluster for the
// whole cluster (an empty tenant).
func (s Service) authorizeVolumeRead(view cluster.View, session access.Session, tenant string) (access.Catalog, bool) {
	c, err := s.Policy.Catalog(view.State)
	if err != nil {
		return access.Catalog{}, false
	}
	action := access.Read
	if tenant == "" {
		action = access.ManageCluster
	}
	return c, c.AuthorizeSession(session, s.Policy.Cluster, s.Policy.Issuer(session.Issuer), time.Now().Unix(), tenant, action, "") == nil
}

// volumeRows reads one page of the volumes book with page.
func volumeRows[T any](s Service, view cluster.View, session access.Session, q api.VolumePageQuery, page func(control.Volumes, access.Catalog, string, string, string) ([]T, string, error)) (api.VolumeRows[T], string) {
	c, ok := s.authorizeVolumeRead(view, session, q.Tenant)
	if !ok {
		return api.VolumeRows[T]{}, "denied"
	}
	v, err := s.Policy.Volumes(view.State)
	if err != nil {
		return api.VolumeRows[T]{}, "unavailable"
	}
	items, next, err := page(v, c, session.User, q.Tenant, q.After)
	if err != nil {
		return api.VolumeRows[T]{}, "denied"
	}
	if items == nil {
		items = []T{}
	}
	return api.VolumeRows[T]{Items: items, Next: next, Revision: v.Revision, RootRevision: view.State.Object(control.VolumesKey).Revision, ModuleEpoch: max(view.State.ModuleEpoch(), 1)}, "ok"
}

var (
	// VolumesMethod pages volumes with each owner's last periodic usage scan;
	// usage is an observation outside Raft and stays unknown when the
	// reports cannot be read.
	_ = define(api.VolumesMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.VolumePageQuery) (api.VolumesPage, string) {
		page, code := volumeRows(s, view, session, q, control.Volumes.Page)
		if code == "ok" {
			shares, err := s.Policy.VolumeShares(view.State)
			if err != nil {
				return api.VolumesPage{}, "unavailable"
			}
			shares.AttachShares(page.Items)
		}
		if code == "ok" && s.NodeObservations != nil && len(page.Items) != 0 {
			if reports, _, err := s.NodeObservations(ctx, view); err == nil {
				control.AttachVolumeUsage(page.Items, reports, uint64(time.Now().UnixMilli()))
				control.AttachVolumeWaits(page.Items, reports, uint64(time.Now().UnixMilli()))
			}
		}
		return page, code
	})
	_ = define(api.VolumeBackupsMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.VolumePageQuery) (api.VolumeBackupsPage, string) {
		return volumeRows(s, view, session, q, control.Volumes.BackupPage)
	})
	_ = define(api.VolumeRestoresMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.VolumePageQuery) (api.VolumeRestoresPage, string) {
		return volumeRows(s, view, session, q, control.Volumes.RestorePage)
	})
	_ = define(api.VolumeArchivesMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.VolumePageQuery) (api.VolumeArchivesPage, string) {
		rows, code := volumeRows(s, view, session, q, control.Volumes.ArchivePage)
		if code != "ok" {
			return api.VolumeArchivesPage{}, code
		}
		v, err := s.Policy.Volumes(view.State)
		if err != nil {
			return api.VolumeArchivesPage{}, "unavailable"
		}
		return api.VolumeArchivesPage{VolumeRows: rows, Keys: v.ArchiveKeys()}, "ok"
	})

	// VolumeUsageMethod asks the owner to measure one volume and answers only
	// when the volume is unchanged at a newer leader read.
	_ = define(api.VolumeUsageMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.VolumeQuery) (api.VolumeUsageReply, string) {
		if _, ok := s.authorizeVolumeRead(view, session, q.Tenant); !ok {
			return api.VolumeUsageReply{}, "denied"
		}
		if s.VolumeObserver == nil {
			return api.VolumeUsageReply{}, "unavailable"
		}
		ready, err := s.Policy.VolumeUsageTarget(view.State, session, time.Now().Unix(), q.Tenant, q.Volume)
		if err != nil {
			volumeRefusal(ctx, err, q.Tenant, q.Volume)
			return api.VolumeUsageReply{}, "denied"
		}
		value, err := s.VolumeObserver(ctx, ready)
		if err != nil || !value.Matches(ready) {
			return api.VolumeUsageReply{}, "unavailable"
		}
		latest, err := s.Engine.Read(ctx, true)
		if err != nil || latest.Local {
			return api.VolumeUsageReply{}, "unavailable"
		}
		policy, err := s.Policy.Current(latest.State)
		if err != nil {
			return api.VolumeUsageReply{}, "unavailable"
		}
		current, err := policy.VolumeUsageTarget(latest.State, session, time.Now().Unix(), q.Tenant, q.Volume)
		a, _ := json.Marshal(ready)
		b, _ := json.Marshal(current)
		if err != nil || !bytes.Equal(a, b) {
			volumeChanged(ctx, err, q.Tenant, q.Volume)
			return api.VolumeUsageReply{}, "denied"
		}
		if q.Volume.App == "" {
			// A registered volume sits on a disk of the node. Its tenant
			// reads the bytes of the volume, not the size of that disk.
			value.FilesystemBytes, value.FilesystemAvailableBytes = 0, 0
		}
		return api.VolumeUsageReply{Usage: value, Index: latest.State.Index(), RootRevision: latest.State.Object(control.VolumesKey).Revision}, "ok"
	})

	// VolumeMountsMethod asks the servers that use one volume from away
	// whether they have it mounted.
	_ = define(api.VolumeMountsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.VolumeQuery) (api.VolumeMountsReply, string) {
		if _, ok := s.authorizeVolumeRead(view, session, q.Tenant); !ok {
			return api.VolumeMountsReply{}, "denied"
		}
		if s.VolumeMountObserver == nil {
			return api.VolumeMountsReply{}, "unavailable"
		}
		scope, consumers, err := s.Policy.VolumeRemoteUsers(view.State, session, time.Now().Unix(), q.Tenant, q.Volume)
		if err != nil {
			volumeRefusal(ctx, err, q.Tenant, q.Volume)
			return api.VolumeMountsReply{}, "denied"
		}
		nodes := []api.VolumeMount{}
		if len(consumers) != 0 {
			nodes = s.VolumeMountObserver(ctx, scope, consumers)
		}
		return api.VolumeMountsReply{Scope: scope, Nodes: nodes, Index: view.State.Index()}, "ok"
	})

	// VolumeBackupSourceMethod asks the owner for a backup preflight and
	// answers only when the volume's revision is unchanged at a newer read.
	_ = define(api.VolumeBackupSourceMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.VolumeQuery) (api.VolumeBackupSourceReply, string) {
		if _, ok := s.authorizeVolumeRead(view, session, q.Tenant); !ok {
			return api.VolumeBackupSourceReply{}, "denied"
		}
		if s.VolumeSourceObserver == nil {
			return api.VolumeBackupSourceReply{}, "unavailable"
		}
		ready, err := s.Policy.VolumeNative(view.State, session, time.Now().Unix(), q.Tenant, q.Volume)
		if err != nil {
			volumeRefusal(ctx, err, q.Tenant, q.Volume)
			return api.VolumeBackupSourceReply{}, "denied"
		}
		registry, err := s.Policy.Volumes(view.State)
		if err != nil {
			return api.VolumeBackupSourceReply{}, "unavailable"
		}
		before, ok := registry.Volume(ready.Spec.Scope)
		if !ok {
			return api.VolumeBackupSourceReply{}, "denied"
		}
		value, err := s.VolumeSourceObserver(ctx, ready)
		if err != nil || !value.Matches(ready) {
			return api.VolumeBackupSourceReply{}, "unavailable"
		}
		latest, err := s.Engine.Read(ctx, true)
		if err != nil || latest.Local {
			return api.VolumeBackupSourceReply{}, "unavailable"
		}
		policy, err := s.Policy.Current(latest.State)
		if err != nil {
			return api.VolumeBackupSourceReply{}, "unavailable"
		}
		current, err := policy.VolumeNative(latest.State, session, time.Now().Unix(), q.Tenant, q.Volume)
		if err != nil || !value.Matches(current) {
			volumeChanged(ctx, err, q.Tenant, q.Volume)
			return api.VolumeBackupSourceReply{}, "denied"
		}
		registry, err = policy.Volumes(latest.State)
		if err != nil {
			return api.VolumeBackupSourceReply{}, "unavailable"
		}
		after, ok := registry.Volume(current.Spec.Scope)
		if !ok || after.Revision() != before.Revision() {
			volumeChanged(ctx, nil, q.Tenant, q.Volume)
			return api.VolumeBackupSourceReply{}, "denied"
		}
		return api.VolumeBackupSourceReply{Source: value, VolumeRevision: after.Revision(), ModuleEpoch: latest.State.ModuleEpoch(), RootRevision: latest.State.Object(control.VolumesKey).Revision, Index: latest.State.Index()}, "ok"
	})

	// The volume file plan and status check exact manager or folder-grant +
	// Read authority, credential ceilings and the selected volume and path
	// against the committed view before they expose a result.
	_ = define(api.VolumeFilePlanMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.VolumeFilePlanQuery) (control.VolumeFilePlan, string) {
		plan, err := s.Policy.PlanVolumeFile(view.State, session, time.Now().Unix(), q.Tenant, q.File)
		if errors.Is(err, control.ErrVolumeFileInUse) {
			return control.VolumeFilePlan{}, refuse("conflict", "VOLUME_IN_USE")
		}
		if err != nil {
			return control.VolumeFilePlan{}, "denied"
		}
		return plan, "ok"
	})
	_ = define(api.VolumeFileStatusMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.VolumeFileStatusQuery) (control.VolumeFileView, string) {
		status, err := s.Policy.VolumeFileStatus(view.State, session, time.Now().Unix(), q.Tenant, control.VolumeFileQuery{ID: q.ID})
		if err != nil {
			return control.VolumeFileView{}, "denied"
		}
		return status, "ok"
	})
)

// volumeRefusal explains a VolumeNative refusal that came after the session
// was allowed to read the tenant: the volume is missing, or its owner server
// is not ready. Any other error (permission) gets no reason.
func volumeRefusal(ctx context.Context, err error, tenant string, v control.VolumeSelector) {
	target := &api.RefusalTarget{Tenant: tenant, Kind: "volume", Name: v.App + "/" + v.ID}
	switch {
	case errors.Is(err, control.ErrNoSuchVolume):
		refuseBecause(ctx, api.Refusal{Code: api.RefuseNotFound, Reason: "this volume does not exist (sfcli volume list)", Target: target})
	case errors.Is(err, control.ErrVolumeOwnerNotReady):
		refuseBecause(ctx, api.Refusal{Code: api.RefuseNotRunning, Reason: "the server that holds this volume is not ready (not a current member, or its volume is not placed yet); check sfcli node list", Target: target})
	}
}

// volumeChanged explains a measurement the owner answered for a volume that
// changed (or went away) by the newer read the answer is checked against.
func volumeChanged(ctx context.Context, err error, tenant string, v control.VolumeSelector) {
	if err != nil && !errors.Is(err, control.ErrNoSuchVolume) && !errors.Is(err, control.ErrVolumeOwnerNotReady) {
		return // permission at the newer read: no reason
	}
	refuseBecause(ctx, api.Refusal{Code: api.RefuseRecordChanged, Reason: "the volume changed while it was measured; ask again", Target: &api.RefusalTarget{Tenant: tenant, Kind: "volume", Name: v.App + "/" + v.ID}})
}
