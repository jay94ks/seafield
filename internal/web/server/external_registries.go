// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/images"
	"github.com/jay94ks/seafield/internal/registryclient"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// External image registry sources in sfcd's real contract (REQ-17,
// docs/reference/external-registries.md; canvas RegistryExternal: list,
// add, credential swap, reader server, login test, users). A source holds
// vault references only; sfcd checks the definition, reads the vault,
// judges permissions and keeps the record CAS (Expected = the record
// Revision, 0 for a new ID). The web reads with the person's session,
// reshapes rows and keeps nothing but its own op records.

const maxExternalPages = 40 // 8 a page; sfcd keeps at most 256 sources

type registryReaderView struct {
	Node       string `json:"node"`
	Owner      string `json:"owner"`
	Generation uint64 `json:"generation"`
	Draining   bool   `json:"draining"`
}

type registryPullView struct {
	Node        string `json:"node"`
	Stage       string `json:"stage"`
	Code        string `json:"code"`
	CompletedAt int64  `json:"completedAt"`
	ReportedAt  int64  `json:"reportedAt"`
	Stale       bool   `json:"stale"`
}

type externalRegistryView struct {
	ID         string                             `json:"id"`
	Authority  string                             `json:"authority"`
	Repository string                             `json:"repository"`
	Enabled    bool                               `json:"enabled"`
	Auth       string                             `json:"auth"`
	Credential *images.SourceCredential           `json:"credential,omitempty"`
	CA         *images.SourceCertificateAuthority `json:"ca,omitempty"`
	Revision   uint64                             `json:"revision"`
	Deleted    bool                               `json:"deleted"`
	// Cluster: a cluster-owned source this tenant may use (read-only
	// here); Disabled: this tenant turned it off (PATCH registry-sources).
	Cluster  bool                `json:"cluster"`
	Disabled bool                `json:"disabled"`
	Reader   *registryReaderView `json:"reader,omitempty"`
	Pulls    []registryPullView  `json:"pulls"`
	// Tenants: on the cluster page, how many tenants use this source.
	Tenants *tenantsOn `json:"tenants,omitempty"`
}

// externalSources reads every page of `external-registries`, again from
// the start when the root revision moves between pages.
func externalSources(ctx context.Context, c sfc.Conn, tenant string) ([]control.ExternalRegistryView, uint64, error) {
	rows, root, _, err := externalSourcesWith(ctx, c, tenant)
	return rows, root, err
}

// externalSourcesWith is externalSources with the tenant's cluster source
// switch revision (the Expected of set-tenant-registry-sources).
func externalSourcesWith(ctx context.Context, c sfc.Conn, tenant string) ([]control.ExternalRegistryView, uint64, uint64, error) {
	for range 3 {
		var out []control.ExternalRegistryView
		var root, sources uint64
		after, moved := "", false
		for range maxExternalPages {
			p, err := c.ExternalRegistryPage(ctx, tenant, after)
			if err != nil {
				return nil, 0, 0, err
			}
			if root != 0 && p.RootRevision != root {
				moved = true
				break
			}
			root, sources = p.RootRevision, max(sources, p.SourcesRevision)
			out = append(out, p.Items...)
			if p.Next == "" {
				return out, root, sources, nil
			}
			after = p.Next
		}
		if !moved {
			return nil, 0, 0, &httpErr{http.StatusBadGateway, "too-many", "external-registries: too many pages"}
		}
	}
	return nil, 0, 0, &httpErr{http.StatusConflict, "changed", "the sources kept changing; read again"}
}

func findExternalSource(ctx context.Context, c sfc.Conn, tenant, id string) (*control.ExternalRegistryView, error) {
	rows, _, err := externalSources(ctx, c, tenant)
	if err != nil {
		return nil, err
	}
	// A tenant page also lists the cluster sources: only the tenant's own
	// row of that ID counts.
	i := slices.IndexFunc(rows, func(x control.ExternalRegistryView) bool { return x.Spec.ID == id && x.Spec.Tenant == tenant })
	if i < 0 {
		return nil, nil
	}
	return &rows[i], nil
}

// registryPulls reads the pages of `external-registry-pulls` (at most
// maxExternalPages), again from the start once when the rows change
// between pages.
func registryPulls(ctx context.Context, c sfc.Conn, tenant string) ([]control.RegistryPullView, error) {
	var me *sfc.Error
	for try := 0; ; try++ {
		var out []control.RegistryPullView
		after := ""
		var err error
		for range maxExternalPages {
			var p control.RegistryPullPage
			if p, err = c.RegistryPulls(ctx, tenant, after); err != nil {
				break
			}
			out = append(out, p.Rows...)
			if after = p.Next; after == "" {
				break
			}
		}
		if err == nil {
			return out, nil
		}
		if try > 0 || !errors.As(err, &me) || me.Code != sfc.CodeConflict {
			return nil, err
		}
	}
}

func viewExternalSource(x control.ExternalRegistryView, pulls []control.RegistryPullView) externalRegistryView {
	s := x.Spec
	v := externalRegistryView{ID: s.ID, Authority: s.Authority, Repository: s.Repository, Enabled: s.Enabled, Auth: s.Auth,
		Credential: s.Credential, CA: s.CA, Revision: x.Revision, Deleted: x.Deleted, Cluster: s.Cluster(), Disabled: x.Disabled, Pulls: []registryPullView{}}
	if r := x.Reader; r != nil {
		v.Reader = &registryReaderView{r.Node, hex.EncodeToString(r.Owner[:]), r.Generation, r.Draining}
	}
	for _, p := range pulls {
		if p.Source == s.ID && p.Authority == s.Authority {
			v.Pulls = append(v.Pulls, registryPullView{p.Node, p.Stage, lowerCode(p.Code), int64(p.CompletedAt / 1000), int64(p.ReportedAt / 1000), p.Stale})
		}
	}
	return v
}

// lowerCode: sfcd's bounded codes (OK, NOT_FOUND, …) as ok, not-found.
func lowerCode(code string) string {
	return strings.ReplaceAll(strings.ToLower(code), "_", "-")
}

type externalRegistriesPage struct {
	listPage
	SourcesRevision uint64 `json:"sourcesRevision"`
}

// GET /t/{t}/external-registries → {items, revision, sourcesRevision,
// asOf}: every source (deleted ones whose reader still drains too) with its
// reader and the latest real pull per server; the cluster sources the
// tenant may use come first (cluster: true, disabled when it turned them
// off). sourcesRevision is the expected of PATCH registry-sources. On the
// cluster page (GET /cluster/external-registries) a cluster source has
// tenants:{enabled, total}.
func (s *Server) handleExternalRegistries(w http.ResponseWriter, r *http.Request, ws *webSession) {
	tenant := r.PathValue("t")
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (externalRegistriesPage, error) {
		rows, root, sources, err := externalSourcesWith(ctx, c, tenant)
		if err != nil {
			return externalRegistriesPage{}, err
		}
		// Pulls are a tenant's; the cluster page has none.
		var pulls []control.RegistryPullView
		if tenant != "" {
			if pulls, err = registryPulls(ctx, c, tenant); err != nil {
				return externalRegistriesPage{}, err
			}
		}
		on, err := clusterTenantsOn(ctx, c, tenant)
		if err != nil {
			return externalRegistriesPage{}, err
		}
		items := make([]externalRegistryView, 0, len(rows))
		for _, x := range rows {
			v := viewExternalSource(x, pulls)
			if v.Cluster {
				v.Tenants = on(x.TenantsOff)
			}
			items = append(items, v)
		}
		return externalRegistriesPage{s.page(items, "", root), sources}, nil
	})
}

// PATCH /t/{t}/registry-sources {opId, disable?:[ref], enable?:[ref],
// expected?} → set-tenant-registry-sources {Tenant, Disable, Enable}: the
// tenant turns cluster registries off or back on, only the changed ones
// (delta). A ref is "external/<id>" (a cluster external registry; a bare
// ID means this too) or "builtin/<id>" (a cluster built-in registry, the
// cluster rows of GET registries). Expected defaults to the current
// sourcesRevision. An image from a source it turned off fails to resolve
// (SOURCE_DISABLED) and a new task fails with IMAGE_SOURCE_DISABLED;
// running containers keep running.
func (s *Server) handlePatchRegistrySources(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID     string   `json:"opId"`
		Disable  []string `json:"disable,omitempty"`
		Enable   []string `json:"enable,omitempty"`
		Expected uint64   `json:"expected,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant := r.PathValue("t")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		if len(req.Disable)+len(req.Enable) == 0 || len(req.Disable)+len(req.Enable) > 256 {
			return "", nil, 0, "", invalid("disable, enable: 1 to 256 cluster source IDs in all")
		}
		rows, _, sources, err := externalSourcesWith(ctx, c, tenant)
		if err != nil {
			return "", nil, 0, "", err
		}
		cluster := map[string]bool{}
		for _, x := range rows {
			if x.Spec.Cluster() && !x.Deleted {
				cluster[control.ClusterSourceExternal+x.Spec.ID] = true
			}
		}
		if slices.ContainsFunc(append(slices.Clone(req.Disable), req.Enable...), func(ref string) bool { return strings.HasPrefix(ref, control.ClusterSourceBuiltin) }) {
			builtin, err := clusterRegistryIDs(ctx, c, tenant)
			if err != nil {
				return "", nil, 0, "", err
			}
			for _, id := range builtin {
				cluster[control.ClusterSourceBuiltin+id] = true
			}
		}
		seen := map[string]bool{}
		change := control.TenantRegistrySourcesChange{Tenant: tenant}
		for _, list := range []struct {
			refs []string
			out  *[]string
		}{{req.Disable, &change.Disable}, {req.Enable, &change.Enable}} {
			for _, ref := range list.refs {
				if !strings.HasPrefix(ref, control.ClusterSourceBuiltin) && !strings.HasPrefix(ref, control.ClusterSourceExternal) {
					ref = control.ClusterSourceExternal + ref
				}
				if seen[ref] {
					return "", nil, 0, "", invalid("each source once: " + ref)
				}
				seen[ref] = true
				if !cluster[ref] {
					return "", nil, 0, "", &httpErr{http.StatusNotFound, "not-found", "no such cluster source: " + ref}
				}
				*list.out = append(*list.out, ref)
			}
		}
		return control.TenantRegistrySourcesAction, change, expectedOr(req.Expected, sources), "registry-sources/" + tenant, nil
	})
}

// clusterRegistryIDs: the cluster built-in registries a tenant page lists
// (not deleted), read through every page.
func clusterRegistryIDs(ctx context.Context, c sfc.Conn, tenant string) ([]string, error) {
	var out []string
	after := ""
	for range maxExternalPages {
		p, err := c.Registries(ctx, tenant, after)
		if err != nil {
			return nil, err
		}
		for _, r := range p.Items {
			if r.Spec.Tenant == "" && !r.Deleted {
				out = append(out, r.Spec.ID)
			}
		}
		if p.Next == "" {
			return out, nil
		}
		after = p.Next
	}
	return nil, &httpErr{http.StatusBadGateway, "too-many", "registries: too many pages"}
}

type imageUsageView struct {
	App        string `json:"app,omitempty"`
	Deployment string `json:"deployment,omitempty"`
	Node       string `json:"node,omitempty"`
	Service    string `json:"service,omitempty"`
	Instance   string `json:"instance,omitempty"`
	Image      string `json:"image"`
	Kind       string `json:"kind"`
	Match      string `json:"match"`
	Unknown    bool   `json:"unknown,omitempty"`
}

// GET /t/{t}/external-registries/{id}/users?after= → {items, next, asOf}:
// the running app tasks and standalone containers whose image this source
// logs in for (`image-usages` with ExternalSource).
func (s *Server) handleExternalRegistryUsers(w http.ResponseWriter, r *http.Request, ws *webSession) {
	tenant, id := r.PathValue("t"), r.PathValue("id")
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (listPage, error) {
		p, err := c.ImageUsages(ctx, tenant, control.ImageUsageQuery{ExternalSource: id}, r.URL.Query().Get("after"))
		if err != nil {
			return listPage{}, err
		}
		items := make([]imageUsageView, 0, len(p.Rows))
		for _, u := range p.Rows {
			items = append(items, imageUsageView{u.App, u.Deployment, u.Node, u.Service, u.Instance, u.Image, u.Kind, u.Match, u.Unknown})
		}
		return s.page(items, p.Next, 0), nil
	})
}

type registryProbeView struct {
	ID         string                     `json:"id"`
	Generation uint64                     `json:"generation"`
	Owner      string                     `json:"owner"`
	At         int64                      `json:"at"`
	Code       string                     `json:"code"`
	Image      *registryclient.Resolution `json:"image,omitempty"`
	Pull       *registryclient.PullCheck  `json:"pull,omitempty"`
}

// POST /t/{t}/external-registries/{id}/test {image?} → one login (and,
// with image, a pull check) through the source's bound reader. Not an op;
// only the result comes back. 409 when no reader is bound.
func (s *Server) handleTestExternalRegistry(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		Image string `json:"image,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.Image) > 512 {
		s.writeOpOutcome(w, ws, nil, 0, invalid("image: at most 512 characters"))
		return
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (registryProbeView, error) {
		res, err := c.ProbeExternalRegistry(ctx, r.PathValue("t"), control.ExternalRegistryProbeQuery{ID: r.PathValue("id"), Image: req.Image})
		var me *sfc.Error
		if errors.As(err, &me) && me.Code == sfc.CodeConflict {
			return registryProbeView{}, &httpErr{http.StatusConflict, "not-bound", "bind the source to a node first"}
		}
		if err != nil {
			return registryProbeView{}, err
		}
		return registryProbeView{res.Selection.ID, res.Selection.Generation, hex.EncodeToString(res.Owner[:]), res.At, lowerCode(res.Code), res.Image, res.Pull}, nil
	})
}

// PUT /t/{t}/external-registries/{id} {opId, authority, repository,
// enabled?, auth, credential?{realm, id, usernameKey, passwordKey},
// ca?{realm, id, key}, expected?} → put-external-registry {Spec}. The whole
// definition each time; a credential swap is a put with another vault
// reference. Authority and repository stay fixed for an ID. A put drains
// the bound reader: bind again afterwards.
func (s *Server) handlePutExternalRegistry(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID       string                             `json:"opId"`
		Authority  string                             `json:"authority"`
		Repository string                             `json:"repository"`
		Enabled    *bool                              `json:"enabled,omitempty"`
		Auth       string                             `json:"auth"`
		Credential *images.SourceCredential           `json:"credential,omitempty"`
		CA         *images.SourceCertificateAuthority `json:"ca,omitempty"`
		Expected   uint64                             `json:"expected,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant, id := r.PathValue("t"), r.PathValue("id")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		spec := images.Source{Tenant: tenant, ID: id, Authority: req.Authority, Repository: req.Repository, Enabled: req.Enabled == nil || *req.Enabled,
			Auth: req.Auth, Credential: req.Credential, CA: req.CA}
		if spec.Repository == "" {
			spec.Repository = "**"
		}
		if err := spec.Validate(); err != nil {
			return "", nil, 0, "", invalid("the source: id, authority, repository (path, prefix/** or **), auth none/password/token with credential only for password/token, vault references in this tenant")
		}
		cur, err := findExternalSource(ctx, c, tenant, id)
		if err != nil {
			return "", nil, 0, "", err
		}
		var rev uint64
		if cur != nil {
			if cur.Spec.Authority != spec.Authority || cur.Spec.Repository != spec.Repository {
				return "", nil, 0, "", &httpErr{http.StatusConflict, "scope-fixed", "authority and repository stay fixed for an ID: add a new ID"}
			}
			rev = cur.Revision
		}
		return sfc.ActionPutExternalRegistry, control.ExternalRegistryPut{Spec: spec}, expectedOr(req.Expected, rev), "external-registry/" + id, nil
	})
}

// selectionChange: delete/unbind {Tenant, ID} with Expected = the record
// Revision; 404 for an ID sfcd does not list.
func (s *Server) selectionChange(w http.ResponseWriter, r *http.Request, ws *webSession, action string, check func(*control.ExternalRegistryView) error) {
	var req struct {
		OpID     string `json:"opId"`
		Expected uint64 `json:"expected,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant, id := r.PathValue("t"), r.PathValue("id")
	body := struct {
		Action string
		Req    any
	}{action, req}
	s.sharedCreate(w, r, ws, req.OpID, body, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		cur, err := findExternalSource(ctx, c, tenant, id)
		if err != nil {
			return "", nil, 0, "", err
		}
		if cur == nil || cur.Deleted {
			return "", nil, 0, "", &httpErr{http.StatusNotFound, "not-found", "no such source"}
		}
		if err := check(cur); err != nil {
			return "", nil, 0, "", err
		}
		return action, control.RegistrySelection{Tenant: tenant, ID: id}, expectedOr(req.Expected, cur.Revision), "external-registry/" + id, nil
	})
}

// DELETE /t/{t}/external-registries/{id} {opId, expected?} →
// delete-external-registry. Running containers keep running; the reader
// drains and later pulls go without this login.
func (s *Server) handleDeleteExternalRegistry(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.selectionChange(w, r, ws, sfc.ActionDeleteExternalRegistry, func(*control.ExternalRegistryView) error { return nil })
}

// POST /t/{t}/external-registries/{id}/unbind {opId, expected?} →
// unbind-external-registry: the reader stops (drains, then its server
// closes it).
func (s *Server) handleUnbindExternalRegistry(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.selectionChange(w, r, ws, sfc.ActionUnbindExternalRegistry, func(x *control.ExternalRegistryView) error {
		if x.Reader == nil || x.Reader.Draining {
			return &httpErr{http.StatusConflict, "not-bound", "the source has no reader to stop"}
		}
		return nil
	})
}

// Bind approvals (as `sfcli registry external-bind`): the bind original is
// signed once; each realm the plan uses is planned with it as Origin
// (vault-approval-plan ID "registry-bind/<request ID>"), and a protected
// Group waits for the requester's password (approve below, never stored).
// When every Group is approved the same original is sent.

func refreshBindApprovals(ctx context.Context, c sfc.Conn, o *store.Op) (bool, error) {
	j := o.RegistryBind
	origin, err := sfc.DecodeOperation(sfc.SignedOp(o.Signed))
	if err != nil {
		return false, err
	}
	next, ready, err := planApprovals(ctx, c, j.Tenant, "registry-bind/"+o.RequestID, &origin, j.Realms, false, j.Approvals)
	if err != nil {
		return false, err
	}
	j.Approvals = next
	return ready, nil
}

func holdBind(job *store.RegistryBindJob) holdFunc {
	return func(ctx context.Context, c sfc.Conn, o *store.Op, op sfc.SignedOp) (bool, error) {
		if len(job.Realms) == 0 {
			return false, nil // no secret: nothing to approve
		}
		o.Signed, o.RegistryBind = op, job
		ready, err := refreshBindApprovals(ctx, c, o)
		if err != nil || ready {
			o.Signed, o.RegistryBind = nil, nil
			return false, err
		}
		o.State, o.ErrorCode = store.OpRunning, "approval-required"
		return true, nil
	}
}

func (s *Server) sendHeldBind(ctx context.Context, c sfc.Conn, o *store.Op) error {
	ready, err := refreshBindApprovals(ctx, c, o)
	if err != nil || !ready {
		return err
	}
	res, err := c.Submit(ctx, sfc.SignedOp(o.Signed))
	o.State, o.ErrorCode = store.OpPending, ""
	settleSubmit(o, res, err, s.now())
	if o.State == store.OpFailed && o.ErrorCode == "" {
		// approvals are checked together at one time; bind again
		o.ErrorCode = "approval-rejected"
	}
	return nil
}

// POST /t/{t}/external-registries/{id}/bind {opId, node} →
// bind-external-registry with external-registry-bind-plan's Selection and
// Expected: the source's reader runs on that server (sfcd checks
// ManageRegistry and the server's Deploy right). With protected Groups the
// op waits (running, approval-required, approvals) for the approve call.
func (s *Server) handleBindExternalRegistry(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID string `json:"opId"`
		Node string `json:"node"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant, id := r.PathValue("t"), r.PathValue("id")
	job := &store.RegistryBindJob{Tenant: tenant, Source: id, Node: req.Node}
	s.sharedCreateHold(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		q := control.ExternalRegistryBindQuery{ID: id, Node: req.Node}
		if !q.Valid() {
			return "", nil, 0, "", invalid("node: a node name")
		}
		plan, err := c.PlanExternalRegistryBind(ctx, tenant, q)
		var me *sfc.Error
		if errors.As(err, &me) && me.Code == sfc.CodeConflict {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "not-bindable", "only an enabled source without a reader can be bound; stop the current reader first"}
		}
		if err != nil {
			return "", nil, 0, "", err
		}
		for realm := range plan.Uses {
			job.Realms = append(job.Realms, realm)
		}
		slices.Sort(job.Realms)
		return sfc.ActionBindExternalRegistry, plan.Selection, plan.Expected, "external-registry/" + id, nil
	}, holdBind(job))
}

// POST /t/{t}/external-registries/{id}/bind/{op}/approve {realm?, group,
// password} → the Group's password to its approver for the bind started
// with opId op; when none is still required the bind is sent → {op}.
func (s *Server) handleBindApprove(w http.ResponseWriter, r *http.Request, ws *webSession) {
	tenant, id := r.PathValue("t"), r.PathValue("id")
	s.approveHeld(w, r, ws, "bind", func(o *store.Op) ([]store.DeployApproval, bool) {
		if j := o.RegistryBind; j == nil || j.Tenant != tenant || j.Source != id {
			return nil, false
		}
		return o.RegistryBind.Approvals, true
	}, s.sendHeldBind)
}
