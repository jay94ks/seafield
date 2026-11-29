// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// Lifecycle (state check) scripts and the tenant lifecycle policy (UI-90/91).
// sfcd keeps the catalog (control.LifecycleKey): every rule (policy allows
// the source, record CAS, delete only an inactive,
// unpinned version) is sfcd's. The web daemon reads the `lifecycles`
// pages, shapes them per script, and builds the change payloads.

const maxLifecyclePages = 4096 // sfcd returns one entry per page

// lifecycleEntries reads the tenant's entries after `after` while keep says
// so (keys are sorted: "policy" < "script/{name}/{revision:%020d}").
func lifecycleEntries(ctx context.Context, c sfc.Conn, tenant, after string, keep func(sfc.LifecycleEntry) bool) ([]sfc.LifecycleEntry, error) {
	var out []sfc.LifecycleEntry
	for range maxLifecyclePages {
		p, err := c.Lifecycles(ctx, tenant, after)
		if err != nil {
			return nil, err
		}
		for _, e := range p.Items {
			if !keep(e) {
				return out, nil
			}
			out = append(out, e)
		}
		if p.Next == "" {
			return out, nil
		}
		after = p.Next
	}
	return out, nil
}

// currentLifecyclePolicy is the "policy" entry, if the tenant has one.
func currentLifecyclePolicy(ctx context.Context, c sfc.Conn, tenant string) (*checker.TenantPolicy, error) {
	p, err := c.Lifecycles(ctx, tenant, "")
	if err != nil {
		return nil, err
	}
	if len(p.Items) > 0 && p.Items[0].Key == "policy" && p.Items[0].Policy != nil {
		pol := p.Items[0].Policy.Clone()
		return &pol, nil
	}
	return nil, nil
}

func scriptEntries(ctx context.Context, c sfc.Conn, tenant, name string) ([]sfc.LifecycleEntry, error) {
	prefix := "script/" + name + "/"
	return lifecycleEntries(ctx, c, tenant, prefix, func(e sfc.LifecycleEntry) bool { return strings.HasPrefix(e.Key, prefix) })
}

type lcVersionView struct {
	Revision uint64 `json:"revision"`
	Active   bool   `json:"active"`
	Deleted  bool   `json:"deleted"`
	Digest   string `json:"digest"` // sha256 of the source text
	Length   uint64 `json:"length"`
}

type lcScriptView struct {
	Name           string          `json:"name"`
	RecordRevision uint64          `json:"recordRevision"` // expected for put / retire / delete
	ActiveRevision uint64          `json:"activeRevision"` // newest active version, 0 = none
	LatestRevision uint64          `json:"latestRevision"`
	Versions       []lcVersionView `json:"versions"`
}

func scriptViews(entries []sfc.LifecycleEntry) []lcScriptView {
	out := []lcScriptView{}
	for _, e := range entries {
		if e.Source == nil || e.Name == "" {
			continue
		}
		if len(out) == 0 || out[len(out)-1].Name != e.Name {
			out = append(out, lcScriptView{Name: e.Name, Versions: []lcVersionView{}})
		}
		s := &out[len(out)-1]
		s.RecordRevision = e.RecordRevision
		s.LatestRevision = max(s.LatestRevision, e.SourceRevision)
		if e.Active {
			s.ActiveRevision = max(s.ActiveRevision, e.SourceRevision)
		}
		s.Versions = append(s.Versions, lcVersionView{Revision: e.SourceRevision, Active: e.Active, Deleted: e.Deleted,
			Digest: hex.EncodeToString(e.Source.Digest[:]), Length: e.Source.Length})
	}
	return out
}

// GET /t/{t}/lifecycle-scripts → {items: [script], policy: {configured,
// enabled, revision}}.
func (s *Server) handleLifecycleScripts(w http.ResponseWriter, r *http.Request, ws *webSession) {
	tenant := r.PathValue("t")
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (map[string]any, error) {
		all, err := lifecycleEntries(ctx, c, tenant, "", func(sfc.LifecycleEntry) bool { return true })
		if err != nil {
			return nil, err
		}
		pol := map[string]any{"configured": false, "enabled": false, "revision": 0}
		for _, e := range all {
			if e.Key == "policy" && e.Policy != nil {
				pol = map[string]any{"configured": true, "enabled": e.Policy.Enabled, "revision": e.Policy.Revision}
			}
		}
		return map[string]any{"items": scriptViews(all), "policy": pol}, nil
	})
}

// GET /t/{t}/lifecycles/{name}?revision= → one script with its versions,
// the selected version's text and the work pinning it.
// The default selection is the active version, else the newest kept one.
func (s *Server) handleLifecycleScript(w http.ResponseWriter, r *http.Request, ws *webSession) {
	tenant, name := r.PathValue("t"), r.PathValue("name")
	var want uint64
	if q := r.URL.Query().Get("revision"); q != "" {
		v, err := strconv.ParseUint(q, 10, 64)
		if err != nil || v == 0 {
			writeError(w, http.StatusBadRequest, "bad-request", "revision must be a positive number")
			return
		}
		want = v
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (map[string]any, error) {
		entries, err := scriptEntries(ctx, c, tenant, name)
		if err != nil {
			return nil, err
		}
		views := scriptViews(entries)
		if len(views) == 0 {
			return nil, &httpErr{http.StatusNotFound, "not-found", "no lifecycle script " + name}
		}
		v := views[0]
		sel := want
		if sel == 0 {
			sel = v.ActiveRevision
			for i := len(v.Versions) - 1; sel == 0 && i >= 0; i-- {
				if !v.Versions[i].Deleted {
					sel = v.Versions[i].Revision
				}
			}
		}
		if want != 0 && !slices.ContainsFunc(v.Versions, func(x lcVersionView) bool { return x.Revision == want }) {
			return nil, &httpErr{http.StatusNotFound, "not-found", "no such revision"}
		}
		out := map[string]any{"script": v, "revision": sel, "source": nil, "sourceAvailable": false, "usedBy": nil, "usedByAvailable": false}
		if sel != 0 {
			if src, err := sfc.ReadLifecycleSource(ctx, c, tenant, name, sel); err == nil {
				out["source"], out["sourceAvailable"] = src.Source, true
			} else if ctx.Err() != nil {
				return nil, err
			}
		}
		if uses, err := readLifecycleUses(ctx, c, tenant, name); err == nil {
			items := []map[string]any{}
			for _, u := range uses {
				item := map[string]any{"revision": u.Revision, "kind": u.Kind, "app": u.App, "service": u.Service, "node": u.Node, "id": u.ID}
				if u.Standalone != "" {
					item["standalone"] = u.Standalone
				}
				items = append(items, item)
			}
			out["usedBy"], out["usedByAvailable"] = items, true
		} else if ctx.Err() != nil {
			return nil, err
		}
		return out, nil
	})
}

// lifecycleUpload: the CheckerUpload of one web operation. It is the same
// on every retry of that opId (sfcd binds an upload to its first bytes and
// keeps its original record), and differs between users and opIds.
func lifecycleUpload(ws *webSession, opID string) [32]byte {
	return sha256.Sum256([]byte("sfc-web-lifecycle-upload\x00" + ws.user.ID + "\x00" + opID))
}

// lostReply: an error that is not one of sfcd's answers (the connection
// or reply was lost), so the original record is read back.
func lostReply(ctx context.Context, err error) bool {
	var me *sfc.Error
	return err != nil && ctx.Err() == nil && !errors.As(err, &me)
}

// compileErr is a 422 with the provider's diagnostics.
type compileErr struct{ items []map[string]any }

func (e *compileErr) Error() string { return "compile-error" }

// PUT /t/{t}/lifecycles/{name} {opId, source, node?, expected?} → stage
// the JavaScript text on a provider node (syntax check, not run), then
// put-lifecycle-script with the node-signed fact (Expected = record
// revision, 0 for a new name). 422 compile-error carries diagnostics with
// lines.
func (s *Server) handleLifecyclePut(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID     string `json:"opId"`
		Source   string `json:"source"`
		Node     string `json:"node,omitempty"`
		Expected uint64 `json:"expected,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant, name := r.PathValue("t"), r.PathValue("name")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		if !checker.ValidScriptName(name) {
			return "", nil, 0, "", invalid("name: lowercase letters, digits and '-'")
		}
		if req.Source == "" || len(req.Source) > checker.MaxScriptBytes {
			return "", nil, 0, "", invalid("source: 1 byte to 256 KiB")
		}
		pol, err := currentLifecyclePolicy(ctx, c, tenant)
		if err != nil {
			return "", nil, 0, "", err
		}
		if pol == nil || !pol.Enabled {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "policy-disabled", "set and enable the tenant's lifecycle policy first"}
		}
		entries, err := scriptEntries(ctx, c, tenant, name)
		if err != nil {
			return "", nil, 0, "", err
		}
		var current uint64
		if len(entries) > 0 {
			current = entries[0].RecordRevision
		}
		data := []byte(req.Source)
		d := checker.SourceDescriptor{Tenant: tenant, Digest: sha256.Sum256(data), Length: uint64(len(data)), SDK: 1}
		if d.Validate() != nil || d.Length > pol.SourceBytes {
			return "", nil, 0, "", invalid("source: larger than the policy's sourceBytes")
		}
		upload := lifecycleUpload(ws, req.OpID)
		// node "" lets sfcd pick.
		node := req.Node
		staged, err := c.LifecycleSourceStage(ctx, node, d, upload, data)
		if lostReply(ctx, err) && node != "" {
			// The reply was lost: read the original record, never resend.
			staged, err = c.LifecycleSourceRecover(ctx, node, d, upload)
		}
		if err != nil {
			return "", nil, 0, "", err
		}
		if len(staged.Diagnostics) > 0 || staged.Source == nil {
			items := []map[string]any{}
			for _, d := range staged.Diagnostics {
				items = append(items, map[string]any{"line": d.Line, "column": d.Column, "message": d.Message})
			}
			return "", nil, 0, "", &compileErr{items}
		}
		return sfc.ActionPutLifecycleScript, control.LifecycleScriptPut{Tenant: tenant, Name: name, Source: *staged.Source},
			expectedOr(req.Expected, current), "lifecycle/" + name, nil
	})
}

// POST /t/{t}/lifecycles/{name}/retire and DELETE /t/{t}/lifecycles/{name}
// {opId, revision, expected?} → retire-/delete-lifecycle-script
// (Expected = record revision). Delete needs a retired version that no
// accepted work pins: 409 active / in-use / deleted before signing.
func (s *Server) handleLifecycleSelect(action string) func(http.ResponseWriter, *http.Request, *webSession) {
	return func(w http.ResponseWriter, r *http.Request, ws *webSession) {
		var req struct {
			OpID     string `json:"opId"`
			Revision uint64 `json:"revision"`
			Expected uint64 `json:"expected,omitempty"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		tenant, name := r.PathValue("t"), r.PathValue("name")
		body := struct {
			Action string
			Req    any
		}{action, req}
		s.sharedCreate(w, r, ws, req.OpID, body, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
			entries, err := scriptEntries(ctx, c, tenant, name)
			if err != nil {
				return "", nil, 0, "", err
			}
			i := slices.IndexFunc(entries, func(e sfc.LifecycleEntry) bool { return e.SourceRevision == req.Revision })
			if len(entries) == 0 || i < 0 {
				return "", nil, 0, "", &httpErr{http.StatusNotFound, "not-found", "no such script version"}
			}
			e := entries[i]
			switch {
			case e.Deleted:
				return "", nil, 0, "", &httpErr{http.StatusConflict, "deleted", "this version is already deleted"}
			case action == sfc.ActionRetireLifecycleScript && !e.Active:
				return "", nil, 0, "", &httpErr{http.StatusConflict, "not-active", "this version is already retired"}
			case action == sfc.ActionDeleteLifecycleScript && e.Active:
				return "", nil, 0, "", &httpErr{http.StatusConflict, "active", "retire this version before deleting it"}
			}
			if action == sfc.ActionDeleteLifecycleScript {
				uses, err := readLifecycleUses(ctx, c, tenant, name)
				if err == nil && slices.ContainsFunc(uses, func(u control.PublicLifecycleUse) bool { return u.Revision == req.Revision }) {
					return "", nil, 0, "", &httpErr{http.StatusConflict, "in-use", "accepted apps or build jobs still use this version"}
				} else if err != nil && ctx.Err() != nil {
					return "", nil, 0, "", err
				}
			}
			return action, control.LifecycleScriptSelection{Tenant: tenant, Name: name, Revision: req.Revision},
				expectedOr(req.Expected, e.RecordRevision), "lifecycle/" + name, nil
		})
	}
}

// defaultLifecyclePolicy is the starting point when the tenant has none:
// enabled, with the lifecycle-policy.yaml defaults for timeout and memory.
func defaultLifecyclePolicy(tenant string) checker.TenantPolicy {
	return checker.TenantPolicy{Tenant: tenant, Enabled: true, SourceBytes: checker.MaxScriptBytes,
		Execution: checker.ExecutionPolicy{MaxConcurrent: 4, TimeoutMS: checker.DefaultTimeoutMS, MemoryBytes: checker.DefaultMemoryBytes,
			OutputBytes: 64 << 10, ProbeBytes: 64 << 10, Capabilities: []string{"connect", "healthz"}},
	}
}

// GET /t/{t}/lifecycle-policy → {configured, policy} (policy = the current
// one, or the default a first PUT starts from).
func (s *Server) handleLifecyclePolicy(w http.ResponseWriter, r *http.Request, ws *webSession) {
	tenant := r.PathValue("t")
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (map[string]any, error) {
		pol, err := currentLifecyclePolicy(ctx, c, tenant)
		if err != nil {
			return nil, err
		}
		if pol == nil {
			d := defaultLifecyclePolicy(tenant)
			return map[string]any{"configured": false, "policy": d}, nil
		}
		return map[string]any{"configured": true, "policy": *pol}, nil
	})
}

// PUT /t/{t}/lifecycle-policy {opId, expected?, enabled?, sourceBytes?,
// execution?} → set-lifecycle-policy with the whole policy: omitted parts
// keep the current (or default) value. Capabilities are sorted; the result
// must pass the policy rules (422 otherwise).
func (s *Server) handleLifecyclePolicyPut(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID        string                   `json:"opId"`
		Expected    uint64                   `json:"expected,omitempty"`
		Enabled     *bool                    `json:"enabled,omitempty"`
		SourceBytes *uint64                  `json:"sourceBytes,omitempty"`
		Execution   *checker.ExecutionPolicy `json:"execution,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant := r.PathValue("t")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		cur, err := currentLifecyclePolicy(ctx, c, tenant)
		if err != nil {
			return "", nil, 0, "", err
		}
		p, current := defaultLifecyclePolicy(tenant), uint64(0)
		if cur != nil {
			p, current = *cur, cur.Revision
		}
		if req.Enabled != nil {
			p.Enabled = *req.Enabled
		}
		if req.SourceBytes != nil {
			p.SourceBytes = *req.SourceBytes
		}
		if req.Execution != nil {
			p.Execution = *req.Execution
		}
		slices.Sort(p.Execution.Capabilities)
		p.Tenant = tenant
		p.Revision = 1 // Validate wants a stored revision
		if err := p.Validate(); err != nil {
			return "", nil, 0, "", &httpErr{http.StatusUnprocessableEntity, "invalid-policy", lifecyclePolicyHint(p)}
		}
		p.Revision = 0 // sfcd assigns it
		return sfc.ActionSetLifecyclePolicy, p, expectedOr(req.Expected, current), "lifecycle-policy", nil
	})
}

// lifecyclePolicyHint names the first rule a policy breaks (as Validate).
func lifecyclePolicyHint(p checker.TenantPolicy) string {
	e := p.Execution
	switch {
	case p.SourceBytes < 1 || p.SourceBytes > checker.MaxScriptBytes:
		return "sourceBytes: 1 byte to 256 KiB"
	case e.MaxConcurrent < 1 || e.MaxConcurrent > 128:
		return "execution.maxConcurrent: 1 to 128"
	case e.TimeoutMS < 1 || e.TimeoutMS > 10*60_000:
		return "execution.timeoutMS: 1 ms to 10 minutes"
	case e.MemoryBytes < 16<<20 || e.MemoryBytes > 1<<30:
		return "execution.memoryBytes: 16 MiB to 1 GiB"
	case e.OutputBytes < 1 || e.OutputBytes > 1<<20 || e.ProbeBytes < 1 || e.ProbeBytes > 1<<20:
		return "execution.outputBytes, probeBytes: 1 byte to 1 MiB"
	case len(e.Capabilities) == 0 || len(e.Capabilities) > 5:
		return "execution.capabilities: 1 to 5 of connect, dependency, exec, file, healthz"
	}
	return "the policy breaks a lifecycle policy rule (tenant name or capability names)"
}
