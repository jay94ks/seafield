// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// The HTTP-01 place of the ingress tree (handoff 2.D.3): before an order
// answers HTTP-01 for a host, the web reserves the host's
// /.well-known/acme-challenge path in the cluster scope (ingress-acme-reserve,
// op acme-reserve), so ingress forwards the challenge to the web
// responder. A host issued automatically keeps its place for renewals; a
// certificate issued by hand holds it only while its order runs.

// acmePlaceID is the reserved path point of host.
func acmePlaceID(host string) string {
	return tree.PointID(tree.PointPath, tree.Address{Host: host, Path: tree.ACMEPath})
}

// acmeReserve reserves (or releases) hosts' places as ws. Hosts that are
// already so send nothing; a change that lost a race is tried once more.
func (s *Server) acmeReserve(ctx context.Context, ws *webSession, reserve bool, hosts []string) error {
	return ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		for try := 0; ; try++ {
			read, err := c.IngressTree(ctx, control.IngressClusterScope)
			if err != nil {
				return err
			}
			ch := control.IngressTreeChange{Scope: control.IngressClusterScope}
			seen := map[string]bool{}
			for _, h := range hosts {
				if _, there := read.View.Tree.Points[acmePlaceID(h)]; there == reserve || seen[h] {
					continue
				}
				seen[h] = true
				op := tree.OpACMERelease
				if reserve {
					op = tree.OpACMEReserve
				}
				ch.Ops = append(ch.Ops, tree.Op{Op: op, Address: h})
			}
			if len(ch.Ops) == 0 {
				return nil
			}
			expected := read.View.Roots[control.IngressClusterScope]
			p, err := c.PlanIngressTree(ctx, sfc.ActionIngressACME, ch, expected)
			if err != nil {
				return err
			}
			if p.Code != "" {
				return ingressRefused(p)
			}
			raw, _ := json.Marshal(ch)
			doc, _ := json.Marshal(control.ChangeDocument{Schema: 1, Action: sfc.ActionIngressACME, Expected: expected, Payload: raw})
			change, err := control.InputChange(doc, ws.user.ID)
			if err != nil {
				return invalid(sfc.ActionIngressACME + ": the values do not make a valid request")
			}
			who, err := c.Whoami(ctx)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(doc)
			o := &store.Op{ID: newOpID(), User: ws.user.ID, Username: ws.user.Username, Action: sfc.ActionIngressACME, Target: "ingress/-/acme", Digest: hex.EncodeToString(sum[:])}
			if _, err := s.sendStored(ctx, c, o, change, who.RootFor(sfc.ActionIngressACME)); err != nil {
				return err
			}
			switch o.State {
			case store.OpApplied:
				return nil
			case store.OpFailed:
				if try == 0 {
					continue
				}
				return &httpErr{http.StatusConflict, "stale", "the cluster ingress tree changed; try again"}
			case store.OpRejected:
				return &httpErr{http.StatusForbidden, "denied", "sfcd refused the change: " + o.ErrorCode}
			}
			return &httpErr{http.StatusServiceUnavailable, "unknown", "sfcd did not answer; operation " + o.ID + " keeps the signed original, read its result"}
		}
	})
}

// acmeReserveFor is acmeReserve as ws, or as the web automation account
// when ws is nil (a renewal).
func (s *Server) acmeReserveFor(ctx context.Context, ws *webSession, reserve bool, hosts []string) error {
	if ws != nil {
		return s.acmeReserve(ctx, ws, reserve, hosts)
	}
	as, err := s.automationLogin(ctx, "acme-reserve")
	if err != nil {
		return err
	}
	defer as.conn.Close()
	return s.acmeReserve(ctx, as, reserve, hosts)
}
