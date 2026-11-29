// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"

	"gopkg.in/yaml.v3"
)

// A standalone container's ingress routes changed on their own (canvas v2
// IngressMapDialog, the standalone detail's ingress tab): a delta of
// routes, never the whole definition, and never a recreated container.
// sfcd plans it over the accepted definition (#1125, standalone-plan with
// Ingress and Expected) and refuses a plan that would touch anything but
// the ingress (INGRESS_DELTA_RECREATES). The web submits the plan like
// `standalone up`: upload, parts, standalone-up at the same Expected.

type standaloneRouteView struct {
	ID      string           `json:"id"`
	Node    string           `json:"node"`
	Host    string           `json:"host"`
	Prefix  string           `json:"prefix,omitempty"`
	Service string           `json:"service,omitempty"`
	Port    uint16           `json:"port,omitempty"`
	Network string           `json:"network,omitempty"`
	Health  string           `json:"health,omitempty"`
	Gateway string           `json:"gateway,omitempty"`
	Balance *ingress.Balance `json:"balance,omitempty"`
}

func (r standaloneRouteView) input() deployment.IngressRouteInput {
	return deployment.IngressRouteInput{ID: r.ID, Node: r.Node, Host: r.Host, Prefix: r.Prefix, Service: r.Service, Port: r.Port,
		Network: r.Network, Health: r.Health, Gateway: r.Gateway, Balance: r.Balance}
}

type standaloneIngressReq struct {
	OpID string `json:"opId"`
	// Expected: the container's inventory revision as the screen read it
	// (workloadRevision); 0 = the current one.
	Expected uint64                `json:"expected,omitempty"`
	Add      []standaloneRouteView `json:"add,omitempty"`
	Update   []standaloneRouteView `json:"update,omitempty"`
	Remove   []string              `json:"remove,omitempty"`
}

func (q *standaloneIngressReq) delta() *deployment.IngressRouteDelta {
	d := &deployment.IngressRouteDelta{Remove: q.Remove}
	for _, r := range q.Add {
		d.Add = append(d.Add, r.input())
	}
	for _, r := range q.Update {
		d.Update = append(d.Update, r.input())
	}
	return d
}

func (q *standaloneIngressReq) digest(tenant, name string) string {
	raw, _ := json.Marshal(struct {
		Tenant, Name string
		Expected     uint64
		Add, Update  []standaloneRouteView
		Remove       []string
	}{tenant, name, q.Expected, q.Add, q.Update, q.Remove})
	h := sha256.Sum256(append([]byte("standalone-ingress\x00"), raw...))
	return hex.EncodeToString(h[:])
}

// standaloneCurrentDefinition: the definition standalone-up signs to keep
// the container as it is: its lifetime, mode and restart policy, and for a
// temp container its grace and the time it has left (so the expiry does
// not move).
func standaloneCurrentDefinition(row sfc.StandaloneView) control.StandaloneDefinition {
	def := control.StandaloneDefinition{Name: row.Name, Lifetime: row.Lifetime, Mode: row.Mode, Restart: row.RestartPolicy}
	if row.Lifetime == sfc.LifetimeTemp {
		def.Restart, def.TTLSeconds, def.GraceSeconds = "no", max(row.RemainingSeconds, 1), int64(row.GraceSeconds)
	}
	return def
}

// PATCH /t/{t}/standalone/{name}/ingress {opId, expected?, add?, update?,
// remove?} → {op}: a deploy job like POST /standalone/up. add and update
// carry whole routes with their id; update replaces the route of that id;
// remove names ids.
func (s *Server) handleStandaloneIngress(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req standaloneIngressReq
	if !readJSON(w, r, &req) {
		return
	}
	if !uuidRE.MatchString(req.OpID) {
		writeError(w, http.StatusBadRequest, "bad-request", "opId must be a lowercase UUID v4")
		return
	}
	if n := len(req.Add) + len(req.Update) + len(req.Remove); n == 0 || n > 256 {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "add, update, remove: 1..256 routes in all")
		return
	}
	tenant, name := r.PathValue("t"), r.PathValue("name")
	dg := req.digest(tenant, name)
	parent, err := s.opt.Store.GetOp(ws.user.ID, req.OpID)
	switch {
	case err == nil:
		if parent.Digest != dg || parent.Deploy == nil || parent.Deploy.Standalone == nil || parent.Deploy.Tenant != tenant {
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
			var err error
			if parent, err = s.newStandaloneIngress(ctx, c, ws, tenant, name, &req, dg); err != nil {
				return err
			}
		}
		return s.runDeploy(ctx, c, ws, parent, false)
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

func (s *Server) newStandaloneIngress(ctx context.Context, c sfc.Conn, ws *webSession, tenant, name string, req *standaloneIngressReq, dg string) (*store.Op, error) {
	row, found, err := standaloneRow(ctx, c, tenant, name)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, &httpErr{http.StatusNotFound, "missing", "no such standalone container"}
	}
	expected := expectedOr(req.Expected, row.WorkloadRevision)
	def := standaloneCurrentDefinition(row)
	p, err := c.AppPlan(ctx, sfc.AppPlanRequest{Tenant: tenant, Standalone: &def, Ingress: req.delta(), Expected: expected})
	if err != nil {
		return nil, err
	}
	if p.App == "" {
		return nil, &httpErr{http.StatusBadGateway, "plan-invalid", "the plan names no internal scope"}
	}
	art := p.Data
	if len(art) == 0 || len(art) > 4<<20 || p.Length != len(art) || sha256.Sum256(art) != p.Digest {
		return nil, &httpErr{http.StatusBadGateway, "plan-invalid", "the plan artifact does not match its digest"}
	}
	dep := planDeployment(art)
	target := row.Target
	upload := "web-" + req.OpID
	begin := control.AppBegin{Standalone: &def, Target: &target, Tenant: tenant, App: p.App, Deployment: dep, Upload: upload, Operation: standaloneOperation(req.OpID)}
	raw, err := json.Marshal(begin)
	if err != nil {
		return nil, err
	}
	e := store.StandaloneOrigin{OpID: req.OpID, State: store.OpPending, User: ws.user.ID, Username: ws.user.Username, At: time.Now()}
	if err := s.opt.Store.AddStandaloneOrigin(tenant, name, e); err != nil {
		return nil, err
	}
	now := s.now()
	parent := &store.Op{ID: req.OpID, User: ws.user.ID, Username: ws.user.Username, Action: sfc.ActionStandaloneUp, Tenant: tenant, Target: "standalone/" + name + "/ingress",
		Digest: dg, State: store.OpRunning, SubmittedAt: now, UpdatedAt: now,
		Deploy: &store.DeployJob{Tenant: tenant, App: p.App, Deployment: dep, UploadID: upload, Document: art, Digest: hex.EncodeToString(p.Digest[:]),
			Parts: (len(art) + sfc.AppPartBytes - 1) / sfc.AppPartBytes, Standalone: &store.StandaloneUpJob{Name: name, Begin: raw, Expected: expected}}}
	existing, err := s.opt.Store.CreateOp(parent)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}
	return parent, nil
}

// standaloneRoutes reads the x-sfc.ingress routes of a stored definition;
// a route without an id gets its place name (route-N), as sfcd names it
// before applying a delta.
func standaloneRoutes(doc []byte) []standaloneRouteView {
	var d struct {
		X struct {
			Ingress []deployment.IngressRouteInput `yaml:"ingress"`
		} `yaml:"x-sfc"`
	}
	out := []standaloneRouteView{}
	if yaml.Unmarshal(doc, &d) != nil {
		return out
	}
	for i, r := range d.X.Ingress {
		id := r.ID
		if id == "" {
			id = "route-" + strconv.Itoa(i+1)
		}
		out = append(out, standaloneRouteView{ID: id, Node: r.Node, Host: r.Host, Prefix: r.Prefix, Service: r.Service, Port: r.Port,
			Network: r.Network, Health: r.Health, Gateway: r.Gateway, Balance: r.Balance})
	}
	return out
}
