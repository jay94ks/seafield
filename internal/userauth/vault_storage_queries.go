// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func (c Client) QueryVault(ctx context.Context, target sfcp.Peer, session access.Session, realm, after string) (api.VaultPage, error) {
	return call(ctx, c, target, session, api.VaultMethod, api.VaultQuery{Tenant: realm, After: after})
}

// PlanVaultWrite returns public metadata from one authenticated quorum view.
// Private input never traverses the query/relay path.
func (c Client) PlanVaultWrite(ctx context.Context, target sfcp.Peer, session access.Session, q control.VaultWritePlanRequest) (control.VaultWritePlan, error) {
	p, err := call(ctx, c, target, session, api.VaultWritePlanMethod, q)
	if err != nil {
		return control.VaultWritePlan{}, err
	}
	if p.Schema != 1 || p.Realm != q.Realm || p.Request.ID != q.ID {
		return control.VaultWritePlan{}, sfcp.ErrFrame
	}
	return p, nil
}

func (c Client) NodeStoragePage(ctx context.Context, target sfcp.Peer, session access.Session, node, after string) (api.NodeStoragePage, error) {
	return call(ctx, c, target, session, api.NodeStorageMethod, api.NodeStorageQuery{Node: node, After: after})
}

func (c Client) NodeStorageSpace(ctx context.Context, target sfcp.Peer, session access.Session, selection control.NodeStorageSelection) (api.NodeStorageSpaceReply, error) {
	reply, err := call(ctx, c, target, session, api.NodeStorageSpaceMethod, api.NodeStorageSpaceQuery{NodeStorageSelection: selection})
	if err != nil {
		return api.NodeStorageSpaceReply{}, err
	}
	v := reply.Space
	if v.Root.Validate() != nil || v.Root.Cluster != c.Cluster || v.Root.Node != selection.Node || v.Root.ID != selection.ID || reply.Index == 0 || reply.RootRevision == 0 || reply.ModuleEpoch == 0 {
		return api.NodeStorageSpaceReply{}, sfcp.ErrAdmission
	}
	if _, err = nodestorage.AggregateSpaces([]nodestorage.Space{v}); err != nil {
		return api.NodeStorageSpaceReply{}, sfcp.ErrAdmission
	}
	return reply, nil
}

func (c Client) TenantStoragePage(ctx context.Context, target sfcp.Peer, session access.Session, tenant, node, after string) (control.TenantStoragePage, error) {
	page, err := call(ctx, c, target, session, api.TenantStorageMethod, api.TenantStorageQuery{Tenant: tenant, Node: node, After: after})
	if err != nil {
		return control.TenantStoragePage{}, err
	}
	if page.Index == 0 || len(page.Items) > 8 || len(page.Next) > 512 {
		return control.TenantStoragePage{}, sfcp.ErrFrame
	}
	previous := ""
	for _, root := range page.Items {
		key := root.Node + "/" + root.ID
		if !root.Allowed || root.Revision == 0 || root.Generation == 0 || root.Root.Validate() != nil || root.Root.Cluster != c.Cluster || root.Node != root.Root.Node || root.ID != root.Root.ID || root.Generation != root.Root.Generation || node != "" && root.Node != node || previous != "" && key <= previous {
			return control.TenantStoragePage{}, sfcp.ErrFrame
		}
		previous = key
	}
	if page.Next != "" && (len(page.Items) == 0 || page.Next == after) {
		return control.TenantStoragePage{}, sfcp.ErrFrame
	}
	return page, nil
}

// authorize checks one action of the session on tenant (or the cluster).
func (s Service) authorize(view cluster.View, session access.Session, tenant string, action access.Action, cleanup bool) (access.Catalog, string) {
	c, err := s.Policy.Catalog(view.State)
	if err != nil {
		return access.Catalog{}, "unavailable"
	}
	issuer, now := s.Policy.Issuer(session.Issuer), time.Now().Unix()
	if cleanup {
		err = c.AuthorizeSessionCleanup(session, s.Policy.Cluster, issuer, now, tenant, action)
	} else {
		err = c.AuthorizeSession(session, s.Policy.Cluster, issuer, now, tenant, action, "")
	}
	if err != nil {
		return access.Catalog{}, "denied"
	}
	return c, "ok"
}

// secretsAction is ManageSecrets on a tenant realm, ManageCluster on the
// cluster realm.
func secretsAction(tenant string) access.Action {
	if tenant == "" {
		return access.ManageCluster
	}
	return access.ManageSecrets
}

var (
	// VaultMethod pages a realm's public Vault metadata. Read-only metadata
	// stays available to current cleanup authority after retirement blocks
	// new value and metadata writes.
	_ = define(api.VaultMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.VaultQuery) (api.VaultPage, string) {
		c, code := s.authorize(view, session, q.Tenant, secretsAction(q.Tenant), q.Tenant != "")
		if code != "ok" {
			return api.VaultPage{}, code
		}
		v, err := s.Policy.Vault(view.State)
		if err != nil {
			return api.VaultPage{}, "unavailable"
		}
		page := api.VaultPage{RootRevision: view.State.Object(control.VaultKey).Revision, Revision: v.Revision, ApprovalRevision: v.Approvals.Revision()}
		if tree, ok := v.Trees[q.Tenant]; ok {
			page.TreeRevision, page.WriteEpoch = tree.Revision(), tree.WriteEpoch()
		}
		if page.Items, page.Next, err = v.Page(c, session.User, q.Tenant, q.After); err != nil {
			return api.VaultPage{}, "denied"
		}
		if page.Items == nil {
			page.Items = []control.VaultView{}
		}
		return page, "ok"
	})

	// VaultApprovalPlanMethod returns one part of a realm's approval plan. A
	// member that runs no workloads serves it only for an accepted original,
	// so it can be found before its recovery call; fresh planning is not
	// recovery.
	_ = defineIngressIf(api.VaultApprovalPlanMethod, func(_ Service, view state.State, q api.VaultApprovalPlanQuery) bool {
		return acceptedNodeApproval(view, q.Plan.Origin, q.Plan.Selection)
	}, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.VaultApprovalPlanQuery) (control.VaultApprovalPart, string) {
		if _, code := s.authorize(view, session, q.Tenant, access.Deploy, false); code != "ok" {
			return control.VaultApprovalPart{}, code
		}
		part, err := s.Policy.PlanVaultApproval(view.State, session, time.Now().Unix(), q.Tenant, q.Plan, s.appPlanOptions())
		if err != nil {
			vaultApprovalRefusal(ctx, err, q.Tenant, q.Plan.Realm)
			return control.VaultApprovalPart{}, "denied"
		}
		return part, "ok"
	})

	// VaultWritePlanMethod returns the public plan of one Vault write; the
	// ingress rule is the approval plan's, for an original write.
	_ = defineIngressIf(api.VaultWritePlanMethod, func(s Service, view state.State, q control.VaultWritePlanRequest) bool {
		vault, err := s.Policy.Vault(view)
		if err != nil {
			return false
		}
		tree, found := vault.Trees[q.Realm]
		if !found {
			return false
		}
		_, known := tree.Write(q.ID)
		return known
	}, func(ctx context.Context, s Service, view cluster.View, session access.Session, q control.VaultWritePlanRequest) (control.VaultWritePlan, string) {
		if q.Realm != "" && !lifecycle.ValidID(q.Realm) {
			return control.VaultWritePlan{}, "invalid"
		}
		if _, code := s.authorize(view, session, q.Realm, secretsAction(q.Realm), false); code != "ok" {
			return control.VaultWritePlan{}, code
		}
		plan, err := s.Policy.PlanVaultWrite(view.State, session, time.Now().Unix(), q)
		if errors.Is(err, control.ErrNoVaultRealm) {
			refuseBecause(ctx, api.Refusal{Code: api.RefuseNotFound, Reason: "this realm has no vault yet (sfcli secret init)", Target: &api.RefusalTarget{Tenant: q.Realm, Kind: "vault"}})
		}
		if err != nil {
			return control.VaultWritePlan{}, "denied"
		}
		return plan, "ok"
	})

	// NodeStorageMethod pages registered storage roots (administrators).
	_ = define(api.NodeStorageMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.NodeStorageQuery) (api.NodeStoragePage, string) {
		c, code := s.authorize(view, session, "", access.ManageCluster, false)
		if code != "ok" {
			return api.NodeStoragePage{}, code
		}
		roots, err := s.Policy.NodeStorage(view.State)
		if err != nil {
			return api.NodeStoragePage{}, "unavailable"
		}
		page := api.NodeStoragePage{Revision: roots.Revision(), RootRevision: view.State.Object(control.NodeStorageKey).Revision}
		if page.Items, page.Next, err = s.Policy.NodeStoragePage(view.State, c, session.User, q.Node, q.After); err != nil {
			return api.NodeStoragePage{}, "denied"
		}
		if page.Items == nil {
			page.Items = []nodestorage.Root{}
		}
		return page, "ok"
	})

	// NodeStorageSpaceMethod asks the owner to measure one root and answers
	// only when the root is unchanged at a newer leader read.
	_ = define(api.NodeStorageSpaceMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodeStorageSpaceQuery) (api.NodeStorageSpaceReply, string) {
		if _, code := s.authorize(view, session, "", access.ManageCluster, false); code != "ok" {
			return api.NodeStorageSpaceReply{}, code
		}
		if s.NodeStorageObserver == nil {
			return api.NodeStorageSpaceReply{}, "unavailable"
		}
		root, err := s.Policy.NodeStorageRead(view.State, session, time.Now().Unix(), q.NodeStorageSelection)
		if err != nil {
			storageRootRefusal(ctx, err, q.NodeStorageSelection, false)
			return api.NodeStorageSpaceReply{}, "denied"
		}
		value, err := s.NodeStorageObserver(ctx, root)
		if err != nil {
			return api.NodeStorageSpaceReply{}, "unavailable"
		}
		roots, err := s.Policy.NodeStorage(view.State)
		if err != nil {
			return api.NodeStorageSpaceReply{}, "unavailable"
		}
		if value.Root != root.Reference(s.Policy.Cluster) {
			return api.NodeStorageSpaceReply{}, "unavailable"
		}
		// A Problem answer carries no measurement; it says why there is none.
		if value.Problem != nil {
			if value.Problem.Code == "" || len(value.Problem.Code) > 64 || value.Total != 0 || value.Free != 0 || value.Available != 0 {
				return api.NodeStorageSpaceReply{}, "unavailable"
			}
		} else if _, err = roots.Capacities([]nodestorage.Space{value}); err != nil {
			return api.NodeStorageSpaceReply{}, "unavailable"
		}
		latest, err := s.Engine.Read(ctx, true)
		if err != nil || latest.Local {
			return api.NodeStorageSpaceReply{}, "unavailable"
		}
		current, err := s.Policy.NodeStorageRead(latest.State, session, time.Now().Unix(), q.NodeStorageSelection)
		a, _ := json.Marshal(root)
		b, _ := json.Marshal(current)
		if err != nil || !bytes.Equal(a, b) {
			storageRootRefusal(ctx, err, q.NodeStorageSelection, true)
			return api.NodeStorageSpaceReply{}, "denied"
		}
		book, err := s.Policy.NodeStorage(latest.State)
		if err != nil {
			return api.NodeStorageSpaceReply{}, "unavailable"
		}
		return api.NodeStorageSpaceReply{Space: value, Revision: book.Revision(), RootRevision: latest.State.Object(control.NodeStorageKey).Revision, ModuleEpoch: latest.State.ModuleEpoch(), Index: latest.State.Index()}, "ok"
	})

	// TenantStorageMethod pages the storage roots a tenant's volume or
	// registry managers may place data on; the policy reader checks
	// ManageVolumes or ManageRegistry on each server it shows.
	_ = define(api.TenantStorageMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.TenantStorageQuery) (control.TenantStoragePage, string) {
		c, err := s.Policy.Catalog(view.State)
		if err != nil {
			return control.TenantStoragePage{}, "unavailable"
		}
		issuer, now := s.Policy.Issuer(session.Issuer), time.Now().Unix()
		if c.AuthorizeSession(session, s.Policy.Cluster, issuer, now, q.Tenant, access.ManageVolumes, q.Node) != nil && c.AuthorizeSession(session, s.Policy.Cluster, issuer, now, q.Tenant, access.ManageRegistry, q.Node) != nil {
			return control.TenantStoragePage{}, "denied"
		}
		page, err := s.Policy.TenantStoragePage(view.State, session, now, q.Tenant, q.Node, q.After)
		switch {
		case err == nil:
			if page.Items == nil {
				page.Items = []control.TenantStorageRoot{}
			}
			return page, "ok"
		case errors.Is(err, access.ErrConflict):
			return control.TenantStoragePage{}, "conflict"
		}
		return control.TenantStoragePage{}, "denied"
	})
)

// storageRootRefusal explains a NodeStorageRead refusal to the cluster
// administrator it is for: the root is not registered, or its server does
// not hold it now. changed is the newer read after the owner measured: a
// root that moved since then is RECORD_CHANGED. A permission refusal gets
// no reason.
func storageRootRefusal(ctx context.Context, err error, q control.NodeStorageSelection, changed bool) {
	target := &api.RefusalTarget{Kind: "storage", Name: q.Node + "/" + q.ID}
	switch {
	case err != nil && !errors.Is(err, control.ErrNoSuchStorageRoot) && !errors.Is(err, control.ErrStorageRootNotReady):
	case changed:
		refuseBecause(ctx, api.Refusal{Code: api.RefuseRecordChanged, Reason: "the storage root changed while it was measured; ask again", Target: target})
	case errors.Is(err, control.ErrNoSuchStorageRoot):
		refuseBecause(ctx, api.Refusal{Code: api.RefuseNotFound, Reason: "this server has no storage root by that name (sfcli node storage list)", Target: target})
	case errors.Is(err, control.ErrStorageRootNotReady):
		refuseBecause(ctx, api.Refusal{Code: api.RefuseNotRunning, Reason: "the storage root is draining or closed, or its server is not a current member", Target: target})
	}
}

// vaultApprovalRefusal explains an approval plan refusal to a session that
// may deploy in tenant. The realm is named missing only when it is the
// tenant's own (the cluster realm is not the deployer's to know about).
func vaultApprovalRefusal(ctx context.Context, err error, tenant, realm string) {
	target := &api.RefusalTarget{Tenant: realm, Kind: "vault"}
	var refused *control.ApprovalRefusal
	switch {
	case errors.As(err, &refused):
		logsub.Infof(logsub.Diag, "approval plan refused: tenant=%s realm=%s: %s", tenant, realm, refused.Reason)
		refuseBecause(ctx, api.Refusal{Code: api.RefuseApprovalPlan, Reason: shortReason(refused.Reason), Target: target})
	case errors.Is(err, control.ErrNoVaultRealm) && realm == tenant:
		refuseBecause(ctx, api.Refusal{Code: api.RefuseNotFound, Reason: "this realm has no vault yet (sfcli secret init)", Target: target})
	case errors.Is(err, control.ErrVaultVerifierUnavailable):
		refuseBecause(ctx, api.Refusal{Code: api.RefuseNotRunning, Reason: "no server can verify this approval now: its verifier is off, or the server that holds it is not a current enabled member", Target: target})
	case errors.Is(err, control.ErrVaultApprovalPlanChanged):
		refuseBecause(ctx, api.Refusal{Code: api.RefuseRecordChanged, Reason: "the approval plan changed while its parts were read; read it again from the first part", Target: target})
	}
}
