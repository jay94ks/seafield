// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/web/sfc"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

type lifecycleDiagnostic struct {
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Message string `json:"message"`
}

type lifecycleCheckView struct {
	OK          bool                  `json:"ok"`
	Diagnostics []lifecycleDiagnostic `json:"diagnostics"`
}

// POST /t/{t}/lifecycles/check {source} → {ok, diagnostics:[{line, column,
// message}]}: the put-time check (syntax, no import, a default export) run
// by the web itself, nothing sent to sfcd but the policy read (which needs
// ManageServices);
// the size limit is the tenant policy's sourceBytes (256 KiB without one).
func (s *Server) handleLifecycleCheck(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		Source string `json:"source"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant := r.PathValue("t")
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (lifecycleCheckView, error) {
		limit := checker.MaxScriptBytes
		pol, err := currentLifecyclePolicy(ctx, c, tenant)
		if err != nil {
			return lifecycleCheckView{}, err
		}
		if pol != nil && pol.SourceBytes > 0 && pol.SourceBytes < uint64(limit) {
			limit = int(pol.SourceBytes)
		}
		out := lifecycleCheckView{OK: true, Diagnostics: []lifecycleDiagnostic{}}
		err = checker.CheckJavaScript(ctx, []byte(req.Source), limit)
		var se *checker.SourceError
		switch {
		case err == nil:
		case errors.As(err, &se):
			out.OK = false
			out.Diagnostics = append(out.Diagnostics, lifecycleDiagnostic{Line: se.Line, Column: se.Column, Message: se.Message})
		default:
			return lifecycleCheckView{}, err
		}
		return out, nil
	})
}

type lifecycleTrialView struct {
	Status           string `json:"status"`
	Reason           string `json:"reason,omitempty"`
	Node             string `json:"node,omitempty"`
	Instance         string `json:"instance,omitempty"`
	DurationMS       int64  `json:"durationMS"`
	Console          string `json:"console"`
	ConsoleTruncated bool   `json:"consoleTruncated,omitempty"`
}

// POST /t/{t}/lifecycles/trial {source, app, service, instance?, phase,
// parameters?} → lifecycle-trial: the script runs once against a running
// Task of the service (instance empty: the first one) and only its result
// comes back; nothing is recorded and the result triggers nothing.
// ManageServices. The put-time check runs first: a source it refuses is
// 422 LIFECYCLE_SOURCE_INVALID ("line:column: message") and is not sent.
func (s *Server) handleLifecycleTrial(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		Source     string            `json:"source"`
		App        string            `json:"app"`
		Service    string            `json:"service"`
		Instance   string            `json:"instance,omitempty"`
		Phase      string            `json:"phase"`
		Parameters map[string]string `json:"parameters,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant := r.PathValue("t")
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (lifecycleTrialView, error) {
		q := api.LifecycleTrialQuery{Tenant: tenant, App: req.App, Service: req.Service, Instance: req.Instance, Phase: contract.Phase(req.Phase), Parameters: req.Parameters}
		q.Input = api.ServiceCallInput{Length: len(req.Source), Digest: [32]byte{1}}
		if !q.Valid() {
			return lifecycleTrialView{}, invalid("app, service, a phase (startup, readiness, liveness, shutdown), a source of at most 256 KiB and at most 64 parameters")
		}
		limit := checker.MaxScriptBytes
		pol, err := currentLifecyclePolicy(ctx, c, tenant)
		if err != nil {
			return lifecycleTrialView{}, err
		}
		if pol != nil && pol.SourceBytes > 0 && pol.SourceBytes < uint64(limit) {
			limit = int(pol.SourceBytes)
		}
		var se *checker.SourceError
		if err := checker.CheckJavaScript(ctx, []byte(req.Source), limit); errors.As(err, &se) {
			return lifecycleTrialView{}, invalidCode("LIFECYCLE_SOURCE_INVALID", fmt.Sprintf("%d:%d: %s", se.Line, se.Column, se.Message))
		} else if err != nil {
			return lifecycleTrialView{}, err
		}
		res, err := c.TrialLifecycle(ctx, q, []byte(req.Source))
		if err != nil {
			return lifecycleTrialView{}, err
		}
		return lifecycleTrialView{Status: string(res.Status), Reason: res.Reason, Node: res.Node, Instance: res.Instance, DurationMS: res.DurationMS, Console: res.Console, ConsoleTruncated: res.ConsoleTruncated}, nil
	})
}
