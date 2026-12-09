// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// App-scope secrets (devel/design/app-secrets.md, S5). An app's own Secrets
// and Groups sit in the tenant tree under the reserved Group apps, in the
// scope Group a<gen>--<app>, with IDs a<gen>--<app>--<name>. The screen shows
// the short <name>; the web turns it into the stored ID and calls the same
// vault actions as the tenant tree (vault-create, revoke, retire, and the
// value write by the row's path). sfcd checks the scope rules.

// vaultRows reads every screen row of realm.
func vaultRows(ctx context.Context, c sfc.Conn, realm string) ([]sfc.VaultView, uint64, error) {
	var out []sfc.VaultView
	var collection uint64
	for after := ""; ; {
		p, err := screenVault(ctx, c, realm, after)
		if err != nil {
			return nil, 0, err
		}
		collection = p.Collection
		out = append(out, p.Items...)
		if p.Next == "" {
			return out, collection, nil
		}
		after = p.Next
	}
}

// appScope is an app's scope in the rows: the live scope Group (nil when
// the app has none yet) and the generation a new object takes.
type appScope struct {
	Group *sfc.VaultView
	Gen   uint64
}

func appScopeOf(rows []sfc.VaultView, app string) appScope {
	out := appScope{Gen: 1}
	for i, v := range rows {
		a, ok := secrets.ParseAppScopeID(v.ID)
		if !ok || a.App != app || a.Name != "" || v.Parent != secrets.AppsGroup || v.Kind != "group" {
			continue
		}
		if v.Status != string(secrets.Retired) {
			return appScope{Group: &rows[i], Gen: a.Gen}
		}
		if a.Gen >= out.Gen {
			out.Gen = a.Gen + 1
		}
	}
	return out
}

// appSecretRow is a vault row of an app scope with its short name and the
// short name of its parent ("" for the scope Group itself). Shadows lists
// the wider scopes (tenant, cluster) that have a live object of the same
// name and kind, which this one hides from the app's unscoped references;
// a tree this session may not read is left out.
type appSecretRow struct {
	sfc.VaultView
	Name       string   `json:"name"`
	ParentName string   `json:"parentName"`
	Shadows    []string `json:"shadows"`
}

type appSecretsView struct {
	App        string         `json:"app"`
	Generation uint64         `json:"generation"`
	Group      string         `json:"group"`
	Status     string         `json:"status"`
	Items      []appSecretRow `json:"items"`
	Collection uint64         `json:"collection"`
}

// shadowed reports a live object name of kind in rows outside apps.
func shadowed(rows []sfc.VaultView, name, kind string) bool {
	return slices.ContainsFunc(rows, func(v sfc.VaultView) bool {
		return v.ID == name && v.Kind == kind && v.Status != string(secrets.Retired) && !inAppsTree(rows, v)
	})
}

func appSecretsOf(rows, cluster []sfc.VaultView, app string, collection uint64) appSecretsView {
	sc := appScopeOf(rows, app)
	out := appSecretsView{App: app, Generation: sc.Gen, Items: []appSecretRow{}, Collection: collection}
	if sc.Group == nil {
		return out
	}
	out.Group, out.Status = sc.Group.ID, sc.Group.Status
	for _, v := range rows {
		a, ok := secrets.ParseAppScopeID(v.ID)
		if !ok || a.App != app || a.Gen != sc.Gen || a.Name == "" || v.Status == string(secrets.Retired) {
			continue
		}
		row := appSecretRow{VaultView: v, Name: a.Name, Shadows: []string{}}
		if shadowed(rows, a.Name, v.Kind) {
			row.Shadows = append(row.Shadows, "tenant")
		}
		if shadowed(cluster, a.Name, v.Kind) {
			row.Shadows = append(row.Shadows, "cluster")
		}
		if p, ok := secrets.ParseAppScopeID(v.Parent); ok {
			row.ParentName = p.Name
		}
		out.Items = append(out.Items, row)
	}
	slices.SortFunc(out.Items, func(a, b appSecretRow) int { return strings.Compare(a.Path, b.Path) })
	return out
}

func appParam(r *http.Request) (string, error) {
	app := r.PathValue("app")
	if _, ok := secrets.AppScopeObjectID(1, app, "x"); !ok {
		return "", invalid("app: an app name")
	}
	return app, nil
}

// GET /t/{t}/vault/apps/{app} → {app, generation, group, status, items,
// collection}: the app's live scope (group "" when it has none yet; a new
// object then opens it), its objects that are not retired, and the
// vault-create expected.
func (s *Server) handleAppSecrets(w http.ResponseWriter, r *http.Request, ws *webSession) {
	tenant := r.PathValue("t")
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (appSecretsView, error) {
		app, err := appParam(r)
		if err != nil {
			return appSecretsView{}, err
		}
		rows, collection, err := vaultRows(ctx, c, tenant)
		if err != nil {
			return appSecretsView{}, err
		}
		cluster, _, err := vaultRows(ctx, c, "")
		if err != nil {
			var me *sfc.Error
			if !errors.As(err, &me) || me.Code != sfc.CodeDenied {
				return appSecretsView{}, err
			}
			cluster = nil // not this session's to read
		}
		return appSecretsOf(rows, cluster, app, collection), nil
	})
}

// POST /t/{t}/vault/apps/{app} {opId, name, kind, parent?, profile?,
// object?, keys?} → vault-create of a<gen>--<app>--<name>. parent is the
// short name of a Group of the same scope; without it the object goes
// right under the scope Group, which the first create opens (sfcd adds apps
// and the scope Group in the same revision).
func (s *Server) handleCreateAppSecret(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID    string   `json:"opId"`
		Name    string   `json:"name"`
		Kind    string   `json:"kind"`
		Parent  string   `json:"parent,omitempty"`
		Profile string   `json:"profile,omitempty"`
		Object  string   `json:"object,omitempty"`
		Keys    []string `json:"keys,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant := r.PathValue("t")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		app, err := appParam(r)
		if err != nil {
			return "", nil, 0, "", err
		}
		rows, collection, err := vaultRows(ctx, c, tenant)
		if err != nil {
			return "", nil, 0, "", err
		}
		sc := appScopeOf(rows, app)
		id, ok := secrets.AppScopeObjectID(sc.Gen, app, req.Name)
		if !ok {
			return "", nil, 0, "", invalid("name: a lowercase name without -- (the whole ID at most 63 characters)")
		}
		parent := secrets.AppScopeID{Gen: sc.Gen, App: app}.Group()
		if req.Parent != "" {
			if parent, ok = secrets.AppScopeObjectID(sc.Gen, app, req.Parent); !ok {
				return "", nil, 0, "", invalid("parent: a Group of this app")
			}
		}
		o := secrets.Object{ID: id, Parent: parent}
		switch req.Kind {
		case "group":
			if req.Profile != "" || req.Object != "" || len(req.Keys) != 0 {
				return "", nil, 0, "", invalid("a group has no profile, object or keys")
			}
			o.Kind = secrets.Group
		case "secret":
			if len(req.Keys) == 0 || len(req.Keys) > 64 {
				return "", nil, 0, "", invalid("keys: 1..64 names")
			}
			o.Kind, o.Reference = secrets.Secret, secrets.Reference{Profile: req.Profile, Object: req.Object, Keys: sortedCopy(req.Keys)}
		default:
			return "", nil, 0, "", invalid(`kind: "secret" or "group"`)
		}
		return sfc.ActionVaultCreate, control.VaultObject{Realm: tenant, Object: o}, collection, "vault/apps/" + app + "/" + req.Name, nil
	})
}

// GET /t/{t}/vault/apps/{app}/resolve?secret=NAME | group=NAME → where an
// unscoped reference of the app would be found, in the order sfcd plans it
// (app → tenant → cluster): steps [{scope, id, found, kind?, status?,
// readable}], chosen (the first found scope, "" when none) and code
// (SECRET_NOT_FOUND, SECRET_APP_SCOPE, or "" when found). Values are never
// read. A tree this session may not read is readable:false; the steps after
// it are still listed, but chosen may then be wrong.
func (s *Server) handleResolveAppSecret(w http.ResponseWriter, r *http.Request, ws *webSession) {
	tenant := r.PathValue("t")
	type step struct {
		Scope    string `json:"scope"`
		ID       string `json:"id,omitempty"`
		Found    bool   `json:"found"`
		Kind     string `json:"kind,omitempty"`
		Status   string `json:"status,omitempty"`
		Readable bool   `json:"readable"`
	}
	type view struct {
		Name   string `json:"name"`
		Group  bool   `json:"group"`
		Steps  []step `json:"steps"`
		Chosen string `json:"chosen"`
		Code   string `json:"code"`
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (view, error) {
		app, err := appParam(r)
		if err != nil {
			return view{}, err
		}
		q := r.URL.Query()
		name, group := q.Get("secret"), false
		if g := q.Get("group"); g != "" {
			if name != "" {
				return view{}, invalid("secret or group, not both")
			}
			name, group = g, true
		}
		if !validName(name) {
			return view{}, invalid("secret or group: a name")
		}
		out := view{Name: name, Group: group, Steps: []step{}}
		kind := "object"
		if group {
			kind = "group"
		}
		live := func(rows []sfc.VaultView, id string) *sfc.VaultView {
			for i, v := range rows {
				if v.ID == id && v.Status != string(secrets.Retired) {
					return &rows[i]
				}
			}
			return nil
		}
		tenantRows, _, terr := vaultRows(ctx, c, tenant)
		clusterRows, _, cerr := vaultRows(ctx, c, "")
		for _, scope := range []string{"app", "tenant", "cluster"} {
			st := step{Scope: scope, Readable: true}
			rows, err := tenantRows, terr
			if scope == "cluster" {
				rows, err = clusterRows, cerr
			}
			if err != nil {
				var me *sfc.Error
				if !errors.As(err, &me) || me.Code != sfc.CodeDenied {
					return view{}, err
				}
				st.Readable = false
				out.Steps = append(out.Steps, st)
				continue
			}
			var v *sfc.VaultView
			switch scope {
			case "app":
				sc := appScopeOf(rows, app)
				if sc.Group == nil {
					break
				}
				if id, ok := secrets.AppScopeObjectID(sc.Gen, app, name); ok {
					st.ID, v = id, live(rows, id)
				}
			default:
				st.ID = name
				if _, shaped := secrets.ParseAppScopeID(name); shaped || name == secrets.AppsGroup {
					if out.Chosen == "" && out.Code == "" {
						out.Code = "SECRET_APP_SCOPE"
					}
					break
				}
				if v = live(rows, name); v != nil && scope == "tenant" && inAppsTree(rows, *v) {
					v = nil
				}
			}
			if v != nil {
				st.Found, st.Kind, st.Status = true, v.Kind, v.Status
				if out.Chosen == "" && out.Code == "" {
					out.Chosen = scope
					if v.Kind != kind {
						out.Chosen, out.Code = "", "SECRET_NOT_FOUND" // another kind there stops the lookup
					}
				}
			}
			out.Steps = append(out.Steps, st)
		}
		if out.Chosen == "" && out.Code == "" {
			out.Code = "SECRET_NOT_FOUND"
		}
		return out, nil
	})
}

// inAppsTree reports whether v is apps or below it.
func inAppsTree(rows []sfc.VaultView, v sfc.VaultView) bool {
	byID := map[string]sfc.VaultView{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	for range len(rows) + 1 {
		if v.ID == secrets.AppsGroup {
			return true
		}
		p, ok := byID[v.Parent]
		if !ok {
			return false
		}
		v = p
	}
	return false
}

// POST /t/{t}/vault/apps/{app}/purge {opId} → the purge job of the app's
// live scope: refused (409 in-use) while vault-usages has a live use of the
// scope; an app without a scope is applied at once with nothing done; else every object of the scope (the scope Group too) is revoked,
// then retired leaves first, one original at a time, reading the tree again
// before each. Objects in an outside Vault are left there. The op is
// applied when the scope Group is retired; the next object of the app then
// opens a new generation. A step whose outcome is unknown stops the job
// (errorCode step-unknown): settle it with /ops/{opId}.{n}/result and send
// the purge again with the same opId.
func (s *Server) handlePurgeAppSecrets(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID string `json:"opId"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant := r.PathValue("t")
	app, err := appParam(r)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "app: an app name")
		return
	}
	if !uuidRE.MatchString(req.OpID) {
		writeError(w, http.StatusBadRequest, "bad-request", "opId must be a lowercase UUID v4")
		return
	}
	sum := sha256.Sum256([]byte("app-secrets-purge\x00" + tenant + "\x00" + app))
	dg := hex.EncodeToString(sum[:])
	parent, err := s.opt.Store.GetOp(ws.user.ID, req.OpID)
	switch {
	case err == nil:
		if parent.Digest != dg || parent.SecretPurge == nil {
			writeError(w, http.StatusConflict, "op-conflict", "this opId was already used for a different change")
			return
		}
	case errors.Is(err, store.ErrNotFound):
		parent = nil
	default:
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	ctx, cancel := s.callCtx(r)
	defer cancel()
	err = ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		if parent == nil {
			rows, _, err := vaultRows(ctx, c, tenant)
			if err != nil {
				return err
			}
			group := ""
			if sc := appScopeOf(rows, app); sc.Group != nil {
				if err := appScopeInUse(ctx, c, tenant, sc.Group.ID); err != nil {
					return err
				}
				group = sc.Group.ID
			}
			now := s.now()
			parent = &store.Op{ID: req.OpID, User: ws.user.ID, Username: ws.user.Username, Action: "app-secrets-purge", Tenant: tenant,
				Target: "vault/apps/" + app, Digest: dg, State: store.OpRunning, SubmittedAt: now, UpdatedAt: now,
				SecretPurge: &store.SecretPurgeJob{Realm: tenant, App: app, Group: group}}
			existing, err := s.opt.Store.CreateOp(parent)
			if err != nil {
				return err
			}
			if existing != nil {
				parent = existing
			}
		} else if j := parent.SecretPurge; j.Group != "" && !store.Settled(parent.State) {
			// a use may have begun since the job started: check again before going on
			if err := appScopeInUse(ctx, c, j.Realm, j.Group); err != nil {
				return err
			}
		}
		return s.runSecretPurge(ctx, c, ws, parent)
	})
	if err != nil {
		var he *httpErr
		if errors.As(err, &he) {
			writeError(w, he.status, he.code, he.msg)
			return
		}
		s.writeBackendError(w, ws, err)
		return
	}
	writeJSON(w, opStatus(parent), map[string]any{"op": viewOp(parent)})
}

// appScopeInUse refuses a purge while any use of the scope Group is live.
func appScopeInUse(ctx context.Context, c sfc.Conn, realm, group string) error {
	for after := ""; ; {
		p, err := c.PublicRead(ctx, "vault-usages", realm, control.PublicReadQuery{Name: group}, after)
		if err != nil {
			return err
		}
		for _, row := range p.Rows {
			if u := row.SecretUsage; u != nil && u.Live {
				return &httpErr{http.StatusConflict, "in-use", "the app's secrets are still in use by " + u.App + "; take the app down first"}
			}
		}
		if p.Next == "" || p.Next == after {
			return nil
		}
		after = p.Next
	}
}

// purgeStepMax bounds the steps of one request; the purge goes on with the
// same opId (errorCode continue).
const purgeStepMax = 64

func (s *Server) runSecretPurge(ctx context.Context, c sfc.Conn, ws *webSession, parent *store.Op) error {
	j := parent.SecretPurge
	defer func() {
		parent.UpdatedAt = s.now()
		if err := s.saveOp(parent); err != nil {
			s.log.Error("update secret purge job", "op", parent.ID, "err", err)
		}
	}()
	stop := func(state, code string) error { parent.State, parent.ErrorCode = state, code; return nil }
	if j.Group == "" {
		return stop(store.OpApplied, "") // no scope: nothing to purge (as sfcli secret purge --app)
	}
	scope, ok := secrets.ParseAppScopeID(j.Group)
	if !ok {
		return stop(store.OpFailed, "scope-invalid")
	}
	for n, sent := 0, 0; ; n++ {
		// steps already sent (an earlier request) are read back in order
		if child, err := s.opt.Store.GetOp(ws.user.ID, stepID(parent.ID, n)); err == nil {
			switch child.State {
			case store.OpApplied:
				continue
			case store.OpPending, store.OpUnknown:
				return stop(store.OpUnknown, "step-unknown")
			default:
				parent.Result = child.Result
				return stop(child.State, child.ErrorCode)
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if sent == purgeStepMax {
			return stop(store.OpRunning, "continue")
		}
		rows, _, err := vaultRows(ctx, c, j.Realm)
		if err != nil {
			return err
		}
		action, v := purgeNext(rows, scope)
		if action == "" {
			if v == nil {
				return stop(store.OpApplied, "")
			}
			return stop(store.OpFailed, "purge-stuck") // a pending write, or retire refused by what is left
		}
		child, err := s.jobStep(ctx, c, ws, parent, n, action, v.Revision, control.VaultSelection{Realm: j.Realm, ID: v.ID})
		if err != nil {
			return err
		}
		sent++
		switch child.State {
		case store.OpApplied:
		case store.OpPending, store.OpUnknown:
			return stop(store.OpUnknown, "step-unknown")
		default:
			parent.Result = child.Result
			return stop(child.State, child.ErrorCode)
		}
	}
}

// purgeNext picks the next step of a purge of scope: revoke an active
// object of it, else retire a revoking one with nothing live under it.
// action "" with v nil means the scope Group is retired (done); with v set
// it is the object that cannot move on.
func purgeNext(rows []sfc.VaultView, scope secrets.AppScopeID) (string, *sfc.VaultView) {
	var mine []int
	for i, v := range rows {
		a, ok := secrets.ParseAppScopeID(v.ID)
		if ok && a.App == scope.App && a.Gen == scope.Gen {
			mine = append(mine, i)
		}
	}
	var group *sfc.VaultView
	for _, i := range mine {
		v := &rows[i]
		if v.ID == scope.Group() {
			group = v
		}
		if v.Status != string(secrets.Revoking) && v.Status != string(secrets.Retired) {
			return sfc.ActionVaultRevoke, v
		}
	}
	var stuck *sfc.VaultView
	for _, i := range mine {
		v := &rows[i]
		if v.Status != string(secrets.Revoking) {
			continue
		}
		children := slices.ContainsFunc(rows, func(o sfc.VaultView) bool { return o.Parent == v.ID && o.Status != string(secrets.Retired) })
		if children {
			continue
		}
		if v.PendingWrite != "" {
			stuck = v
			continue
		}
		return sfc.ActionVaultRetire, v
	}
	if group == nil || group.Status == string(secrets.Retired) {
		return "", nil
	}
	if stuck == nil {
		stuck = group
	}
	return "", stuck
}
