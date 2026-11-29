// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// A managed registry's mapping on one node's ingress gateway (Jay
// 2026-11-29 03:49 KST: set only from the web; devel/design/registry-ingress.md).
// The host is the registry's authority host and the path all of it; the
// mapping is a field of the registry entry, so changing it never restarts
// the registry. Limits apply to tokens, manifests and listings, BlobLimits
// to blob uploads and downloads.

// registryIngressLimits is the two limit rows of the ingress card.
type registryIngressLimits struct {
	Limits     control.RegistryRouteLimits `json:"limits"`
	BlobLimits control.RegistryRouteLimits `json:"blobLimits"`
}

// The ingress caps a route may not exceed (control.RegistryRouteLimits).
const (
	routeTimeoutMax  = 24 * 60 * 60 * 1000
	routeIdleMin     = 1000
	routeIdleMax     = 60 * 60 * 1000
	routeResponseMax = 10 * 60 * 1000
	routeBodyMax     = 64 << 30
	routeRequestsMax = 1024
)

// routeLimitsOf fills each field 0 in l from d and checks the result
// against the ingress caps, naming the first field out of range.
func routeLimitsOf(row string, l *control.RegistryRouteLimits, d control.RegistryRouteLimits) (control.RegistryRouteLimits, error) {
	out := d
	if l != nil {
		for _, f := range []struct {
			got  int64
			into *int64
		}{{l.TimeoutMS, &out.TimeoutMS}, {l.IdleMS, &out.IdleMS}, {l.ResponseMS, &out.ResponseMS}, {l.BodyBytes, &out.BodyBytes}} {
			if f.got != 0 {
				*f.into = f.got
			}
		}
		if l.Requests != 0 {
			out.Requests = l.Requests
		}
	}
	switch {
	case out.TimeoutMS < 1 || out.TimeoutMS > routeTimeoutMax:
		return out, invalid(row + ".timeoutMS: 1 ms to 24 h")
	case out.IdleMS < routeIdleMin || out.IdleMS > routeIdleMax:
		return out, invalid(row + ".idleMS: 1 s to 1 h")
	case out.ResponseMS < 1 || out.ResponseMS > routeResponseMax:
		return out, invalid(row + ".responseMS: 1 ms to 10 min")
	case out.IdleMS < out.ResponseMS:
		return out, invalid(row + ".idleMS: at least responseMS")
	case out.BodyBytes < 1 || out.BodyBytes > routeBodyMax:
		return out, invalid(row + ".bodyBytes: 1 byte to 64 GiB")
	case out.Requests < 0 || out.Requests > routeRequestsMax:
		// 0 (unset): 64 lowered to the tenant's ingress limit on the node;
		// sfcd refuses a set value above that limit (INGRESS_LIMIT_EXCEEDED).
		return out, invalid(row + ".requests: 0 (default) to 1024")
	}
	return out, nil
}

// PUT /t/{t}/registries/{id}/ingress {opId, expected?, node, gateway,
// limits?, blobLimits?} → set-registry-ingress. expected is the row's
// ingressRevision (default: the current one). A limit field left out or 0
// takes the row's ingressDefaults.
func (s *Server) handlePutRegistryIngress(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID       string                       `json:"opId"`
		Expected   uint64                       `json:"expected,omitempty"`
		Node       string                       `json:"node"`
		Gateway    string                       `json:"gateway"`
		Limits     *control.RegistryRouteLimits `json:"limits,omitempty"`
		BlobLimits *control.RegistryRouteLimits `json:"blobLimits,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant, id := r.PathValue("t"), r.PathValue("id")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		cur, err := liveRegistry(ctx, c, tenant, id)
		if err != nil {
			return "", nil, 0, "", err
		}
		if req.Node == "" || req.Gateway != "external" && req.Gateway != "local" {
			return "", nil, 0, "", invalid("node and gateway (external or local) are needed")
		}
		d := control.DefaultRegistryIngress(cur.Spec, req.Node, req.Gateway)
		in := control.RegistryIngress{Node: req.Node, Gateway: req.Gateway}
		if in.Limits, err = routeLimitsOf("limits", req.Limits, d.Limits); err != nil {
			return "", nil, 0, "", err
		}
		if in.BlobLimits, err = routeLimitsOf("blobLimits", req.BlobLimits, d.BlobLimits); err != nil {
			return "", nil, 0, "", err
		}
		if cur.Ingress != nil && *cur.Ingress == in {
			return "", nil, 0, "", invalidCode("unchanged", "the ingress mapping is already this")
		}
		return sfc.ActionSetRegistryIngress, control.RegistryIngressSet{Tenant: tenant, ID: id, Ingress: &in}, expectedOr(req.Expected, cur.IngressRevision), "registry/" + id, nil
	})
}

// DELETE /t/{t}/registries/{id}/ingress {opId, expected?} →
// set-registry-ingress with no mapping ("인그레스 끄기").
func (s *Server) handleDeleteRegistryIngress(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID     string `json:"opId"`
		Expected uint64 `json:"expected,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant, id := r.PathValue("t"), r.PathValue("id")
	body := struct {
		Clear bool
		Req   any
	}{true, req}
	s.sharedCreate(w, r, ws, req.OpID, body, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		cur, err := liveRegistry(ctx, c, tenant, id)
		if err != nil {
			return "", nil, 0, "", err
		}
		if cur.Ingress == nil {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "no-ingress", "this registry has no ingress mapping"}
		}
		return sfc.ActionSetRegistryIngress, control.RegistryIngressSet{Tenant: tenant, ID: id}, expectedOr(req.Expected, cur.IngressRevision), "registry/" + id, nil
	})
}

// liveRegistry is the registry that is not deleted, or 404.
func liveRegistry(ctx context.Context, c sfc.Conn, tenant, id string) (*registryView, error) {
	cur, err := findRegistry(ctx, c, tenant, id)
	if err != nil {
		return nil, err
	}
	if cur == nil || cur.Deleted {
		return nil, &httpErr{http.StatusNotFound, "not-found", "no such registry"}
	}
	return cur, nil
}

// registryIngressKey is the ingress instance key sfcd serves a registry's
// mapping under (internal/app/registry_ingress.go).
func registryIngressKey(tenant, id string) string { return "registry-ingress/" + tenant + "/" + id }

// tlsPorts lists the ports of a gateway's TLS listeners, sorted.
func tlsPorts(g ingress.Gateway) []int {
	out := []int{}
	for _, l := range g.Listeners {
		if p := listenerPort(l.Address); l.TLS && p != 0 && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// GET /t/{t}/registries/{id}/ingress → the UI-80I card's live part:
// {ingress, ingressRevision, ingressProblem?, route, errors, limits, gateways?}.
//   - route: the mapped node's instance (ready, draining, error, listeners,
//     connections, requests, failures in the metrics window); null when off
//     or not observed yet.
//   - errors: the instance's recent failed requests (backend-certificate,
//     upstream-dial, upstream-dial-timeout, …).
//   - limits: this tenant's ingress quota on the mapped node; sfcd caps a
//     route's requests at min(maxRequests, bufferBytes/64KiB).
//   - gateways: per node, the TLS listener ports of each gateway, only for
//     a reader of the nodes' gateway settings (system administrator).
func (s *Server) handleGetRegistryIngress(w http.ResponseWriter, r *http.Request, ws *webSession) {
	tenant, id := r.PathValue("t"), r.PathValue("id")
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (map[string]any, error) {
		cur, err := liveRegistry(ctx, c, tenant, id)
		if err != nil {
			return nil, err
		}
		out := map[string]any{"ingress": cur.Ingress, "ingressRevision": cur.IngressRevision, "route": nil, "errors": []map[string]any{}, "limits": nil}
		if cur.IngressProblem != nil {
			out["ingressProblem"] = cur.IngressProblem
		}
		if in := cur.Ingress; in != nil {
			key := registryIngressKey(tenant, id)
			p, err := c.QueryIngresses(ctx, control.IngressQuery{Key: key, Tenant: tenant})
			if err != nil {
				return nil, err
			}
			if len(p.Mappings) == 1 && p.Mappings[0].Key == key && p.Mappings[0].Node == in.Node {
				m := p.Mappings[0]
				listeners := []map[string]any{}
				for _, l := range m.Spec.Listeners {
					listeners = append(listeners, map[string]any{"id": l.ID, "address": l.Address, "tls": l.TLS})
				}
				route := map[string]any{"node": m.Node, "ready": m.Ready, "draining": m.Draining, "generation": m.Generation, "listeners": listeners, "observedAt": msTime(m.ObservedAt)}
				if m.Error != "" {
					route["error"] = m.Error
				}
				if x := m.Runtime; x != nil {
					route["connections"], route["requests"] = x.Connections, x.Requests
					failures := map[string]uint64{}
					for k, n := range x.Metrics.Instance.Failures {
						failures[k] = n
					}
					route["failures"], route["windowSeconds"] = failures, x.Metrics.WindowSeconds
				}
				out["route"] = route
				if em, err := ingressMetrics(ctx, c, key, tenant, "errors"); err == nil {
					errs := []map[string]any{}
					for _, e := range em.Errors {
						errs = append(errs, map[string]any{"at": msTime(e.At), "status": e.Status, "method": e.Method, "path": e.Path, "reason": e.Failure, "ms": float64(e.DurationMS), "source": e.Source})
					}
					out["errors"] = errs
				}
			}
			for _, n := range p.Nodes {
				if n.Node == in.Node {
					eff := n.MaxIngressRequests
					if b := n.IngressBufferBytes / (64 << 10); b < eff {
						eff = b
					}
					out["limits"] = map[string]any{"node": n.Node, "maxRequests": n.MaxIngressRequests, "bufferBytes": n.IngressBufferBytes, "routeRequests": eff}
				}
			}
		}
		gp, err := c.QueryIngresses(ctx, control.IngressQuery{Part: "gateways"})
		switch {
		case err == nil:
			gws := []map[string]any{}
			for _, g := range gp.NodeGateways {
				gws = append(gws, map[string]any{"node": g.Node, "external": map[string]any{"enabled": g.Configuration.External.Enabled, "tlsPorts": tlsPorts(g.Configuration.External)},
					"local": map[string]any{"enabled": g.Configuration.Local.Enabled, "tlsPorts": tlsPorts(g.Configuration.Local)}})
			}
			out["gateways"] = gws
		case !isSfcCode(err, sfc.CodeDenied):
			return nil, err
		}
		return out, nil
	})
}
