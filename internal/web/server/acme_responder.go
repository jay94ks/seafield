// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// The cluster's ACME HTTP-01 responder setting (devel/design
// certificate-store §8). sfc-web fills it with its own advertised responder
// address once it runs: the automation account must be delegated the
// set-acme-responder action (docs/cli/domain.md). It never clears the
// setting; an administrator does with `sfcli domain acme-responder clear`.

// acmeResponderRetry spaces attempts while the setting is not ours yet.
const acmeResponderRetry = time.Minute

type acmeResponderState struct {
	mu    sync.Mutex
	done  bool
	tried time.Time
	err   string // why the last attempt did not set it
}

// acmeResponderPending: an advertised address is not in the cluster
// setting yet, so watch rounds must run (even with incident response off).
func (s *Server) acmeResponderPending() bool {
	if _, ok := certstore.NormalizeResponder(s.opt.ACMEAdvertise); !ok {
		return false
	}
	s.acmeResponder.mu.Lock()
	defer s.acmeResponder.mu.Unlock()
	return !s.acmeResponder.done
}

// acmeResponderSync makes the cluster setting equal to the advertised
// address, as ws (the watcher's automation session). It stops trying once
// the setting matches.
func (s *Server) acmeResponderSync(ctx context.Context, ws *webSession) {
	address, ok := certstore.NormalizeResponder(s.opt.ACMEAdvertise)
	if !ok {
		return
	}
	st := &s.acmeResponder
	st.mu.Lock()
	due := !st.done && s.now().Sub(st.tried) >= acmeResponderRetry
	if due {
		st.tried = s.now()
	}
	st.mu.Unlock()
	if !due {
		return
	}
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		page, err := c.QueryCertificates(ctx, control.CertificateQuery{})
		if err != nil {
			return err
		}
		if page.ACMEResponder != nil && page.ACMEResponder.Address == address {
			st.mu.Lock()
			st.done = true
			st.mu.Unlock()
			return nil
		}
		raw, _ := json.Marshal(control.ACMEResponderChange{Address: address})
		ch := sfc.Change{Schema: 1, Action: sfc.ActionSetACMEResponder, Principal: ws.user.ID, Expected: page.ResponderRevision, Payload: raw}
		who, err := c.Whoami(ctx)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(append([]byte(sfc.ActionSetACMEResponder+"\x00"), raw...))
		o := &store.Op{ID: newOpID(), User: ws.user.ID, Username: ws.user.Username, Action: sfc.ActionSetACMEResponder, Target: address, Digest: hex.EncodeToString(sum[:])}
		if _, err := s.sendStored(ctx, c, o, ch, who.RootFor(sfc.ActionSetACMEResponder)); err != nil {
			return err
		}
		st.mu.Lock()
		st.done = o.State == store.OpApplied
		st.err = ""
		if !st.done {
			st.err = "op " + o.ID + " " + string(o.State)
			if o.ErrorCode != "" {
				st.err += ": " + o.ErrorCode
			}
		}
		st.mu.Unlock()
		return nil
	})
	if err != nil {
		st.mu.Lock()
		st.err = err.Error()
		st.mu.Unlock()
		s.log.Warn("acme responder: set", "err", err)
	} else if st.err != "" {
		s.log.Warn("acme responder: set", "err", st.err)
	}
}

// GET /acme/responder → {address?, setAt?, setBy?, listening, advertised?,
// filling?{triedAt?, error?}}. address is the cluster setting; listening
// says this daemon serves the responder; advertised is the address it
// fills in; filling is there while advertised is not set yet (the watch
// rounds try once a minute as the automation account).
func (s *Server) handleACMEResponder(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if !s.requireAdmin(w, r, ws) {
		return
	}
	ctx, cancel := s.callCtx(r)
	defer cancel()
	var page control.CertificatePage
	if err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		var err error
		page, err = c.QueryCertificates(ctx, control.CertificateQuery{})
		return err
	}); err != nil {
		s.writeBackendError(w, ws, err)
		return
	}
	out := map[string]any{"listening": s.opt.ACMEHTTP01}
	if a, ok := certstore.NormalizeResponder(s.opt.ACMEAdvertise); ok {
		out["advertised"] = a
		if page.ACMEResponder == nil || page.ACMEResponder.Address != a {
			st := &s.acmeResponder
			st.mu.Lock()
			fill := map[string]any{}
			if !st.tried.IsZero() {
				fill["triedAt"] = rfc3339(st.tried)
			}
			if st.err != "" {
				fill["error"] = st.err
			}
			st.mu.Unlock()
			out["filling"] = fill
		}
	}
	if r := page.ACMEResponder; r != nil {
		out["address"], out["setBy"], out["setAt"] = r.Address, r.SetBy, time.Unix(r.SetAt, 0).UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, out)
}
