// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"reflect"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// methodRule is what the server knows about a typed method.
type methodRule struct {
	// ingress lets a member that runs no workloads serve the method.
	ingress bool
	// ownPath: sent before a session exists (login_methods.go) or served on
	// the pinned owner connection (initial_credential.go); serve answers it
	// on its own path and never through typedQuery.
	ownPath bool
	// local: the server that receives the request answers it from its own
	// view and never sends it to the leader.
	local bool
	// admit, when set, lets a member that runs no workloads serve this
	// request only when it reads true on the committed state. It sees the
	// decoded P and no session; run still checks the user's authority.
	admit  func(Service, state.State, any) bool
	decode func(json.RawMessage) (any, bool)
	run    func(context.Context, Service, cluster.View, access.Session, any) (any, string)
}

var methodRules = map[string]methodRule{}

// validator is implemented by request types with their own field checks.
type validator interface{ Valid() bool }

// define registers a session query. run returns the reply and "ok", or a
// zero reply and a refusal code; refuse adds a symbolic input code to it.
func define[P, R any](m api.Method[P, R], ingress bool, run func(context.Context, Service, cluster.View, access.Session, P) (R, string)) api.Method[P, R] {
	if _, exists := methodRules[m.Name]; exists {
		panic("duplicate user method " + m.Name)
	}
	methodRules[m.Name] = methodRule{
		ingress: ingress,
		decode:  decoder[P](),
		run: func(ctx context.Context, s Service, view cluster.View, session access.Session, p any) (any, string) {
			return run(ctx, s, view, session, p.(P))
		},
	}
	return m
}

// defineLocal marks a defined method as answered by the receiving server
// from its own view (methodRule.local).
func defineLocal[P, R any](m api.Method[P, R]) api.Method[P, R] {
	rule := methodRules[m.Name]
	rule.local = true
	methodRules[m.Name] = rule
	return m
}

// localMethod says whether r is a method the receiving server answers
// itself (methodRule.local).
func (r Request) localMethod() bool { return methodRules[r.Method].local }

// defineIngressIf registers a session query that a member running no
// workloads serves only when admit reads true on its committed state, for
// example to find an original before its recovery call.
func defineIngressIf[P, R any](m api.Method[P, R], admit func(Service, state.State, P) bool, run func(context.Context, Service, cluster.View, access.Session, P) (R, string)) api.Method[P, R] {
	define(m, false, run)
	rule := methodRules[m.Name]
	rule.admit = func(s Service, view state.State, p any) bool { return admit(s, view, p.(P)) }
	methodRules[m.Name] = rule
	return m
}

// defineSessionless registers a method sent without a session. Only its
// request shape is checked here; serve handles it.
func defineSessionless[P, R any](m api.Method[P, R]) api.Method[P, R] { return defineOwnPath(m) }

// defineOwnPath registers a method that serve answers on its own path, such
// as a session request that must stay on the connection it was sent to.
// Only its request shape is checked here.
func defineOwnPath[P, R any](m api.Method[P, R]) api.Method[P, R] {
	if _, exists := methodRules[m.Name]; exists {
		panic("duplicate user method " + m.Name)
	}
	methodRules[m.Name] = methodRule{
		ownPath: true,
		decode: func(raw json.RawMessage) (any, bool) {
			var p P
			if strict(raw, &p) != nil {
				return nil, false
			}
			if v, ok := any(p).(validator); ok && !v.Valid() {
				return nil, false
			}
			return p, true
		},
	}
	return m
}

// refuse joins a refusal code and its symbolic input code (Reply.InputCode,
// for example "conflict" with "COMPACT_VIEW_CHANGED").
func refuse(code, input string) string { return code + " " + input }

// refuseCapacity is refuse with the numbers a capacity refusal reports.
func refuseCapacity(code, input string, s deployment.Shortage) string {
	return fmt.Sprintf("%s %s %s %d %d", code, input, s.Resource, s.Needed, s.Free)
}

// cutRefusal splits what run returned; an input code that is not symbolic is
// dropped, so no free text crosses the boundary.
func cutRefusal(refusal string) (code, input string, ok bool) {
	code, input, ok, _ = cutCapacityRefusal(refusal)
	return code, input, ok
}

// cutCapacityRefusal is cutRefusal that also returns the numbers a capacity
// refusal carries ("code INPUT resource needed free"; the zero Shortage when
// absent or when the resource is not one of the closed set).
func cutCapacityRefusal(refusal string) (code, input string, ok bool, s deployment.Shortage) {
	code, rest, ok := strings.Cut(refusal, " ")
	input = rest
	if i := strings.IndexByte(rest, ' '); i >= 0 {
		input = rest[:i]
		var res string
		var n, f uint64
		if c, _ := fmt.Sscanf(rest[i+1:], "%s %d %d", &res, &n, &f); c == 3 && deployment.ValidCapacityResource(res) {
			s = deployment.Shortage{Resource: res, Needed: n, Free: f}
		}
	}
	if !validInputCode(input) {
		input, s = "", deployment.Shortage{}
	}
	return code, input, ok, s
}

// decoder strictly decodes P and checks its own Valid.
func decoder[P any]() func(json.RawMessage) (any, bool) {
	return func(raw json.RawMessage) (any, bool) {
		var p P
		if strict(raw, &p) != nil {
			return nil, false
		}
		if v, ok := any(p).(validator); ok && !v.Valid() {
			return nil, false
		}
		return p, true
	}
}

// defineRoute registers a method with its own handler path (an upload,
// stream or relay) instead of run: the server checks the request shape and
// decodes P, and the handler answers R in Data. typedQuery refuses it.
func defineRoute[P, R any](m api.Method[P, R], ingress bool) api.Method[P, R] {
	if _, exists := methodRules[m.Name]; exists {
		panic("duplicate user method " + m.Name)
	}
	methodRules[m.Name] = methodRule{
		ingress: ingress,
		decode:  decoder[P](),
	}
	return m
}

// defineRouteIf is defineRoute for a method that a member running no
// workloads serves only when admit reads true on its committed state.
func defineRouteIf[P, R any](m api.Method[P, R], admit func(Service, state.State, P) bool) api.Method[P, R] {
	defineRoute(m, false)
	rule := methodRules[m.Name]
	rule.admit = func(s Service, view state.State, p any) bool { return admit(s, view, p.(P)) }
	methodRules[m.Name] = rule
	return m
}

// typedMethod says whether r is a typed method, and whether it carries
// nothing but its header and Params.
func (r Request) typedMethod() (methodRule, bool, bool) {
	rule, typed := methodRules[r.Method]
	if !typed {
		return methodRule{}, false, r.Params == nil
	}
	want := Request{Schema: r.Schema, Method: r.Method, Nonce: r.Nonce, Params: r.Params}
	if !reflect.DeepEqual(r, want) || len(r.Params) == 0 {
		return rule, true, false
	}
	_, ok := rule.decode(r.Params)
	return rule, true, ok
}

// typedQuery runs a typed method for a verified session on the leader view.
func (s Service) typedQuery(ctx context.Context, view cluster.View, c access.Catalog, binding userBinding, r Request, envelope Envelope) Reply {
	denied := Reply{Schema: 1, Code: "denied"}
	rule, typed, ok := r.typedMethod()
	if !typed || !ok || rule.run == nil || rule.ownPath || envelope.Session == nil {
		return denied
	}
	session := *envelope.Session
	policy := s.Policy.Issuer(session.Issuer)
	now := time.Now().Unix()
	if session.Key != binding.key || access.VerifyRequest(session, binding.challenge, envelope.Body, envelope.Signature) != nil {
		denied.Refusal = &api.Refusal{Code: api.RefuseRequestSignature, Reason: "the request is not signed by this login's key"}
		record(r.Method, "", denied.Code, denied.Refusal)
		return denied
	}
	if c.VerifySession(session, s.Policy.Cluster, policy, now) != nil {
		denied.Refusal = sessionRefusal(c, session, s.Policy.Cluster, policy, now)
		record(r.Method, "", denied.Code, denied.Refusal)
		return denied
	}
	// A query names nodes as people do; the handler reads ids (N3). A name
	// with no server stays as it is, and the handler answers for it.
	// The directory is read only for a reference not already in id form.
	params := r.Params
	var members *membership.Directory
	if resolved, err := control.ResolveNodeRefsJSON(params, func(ref string) (string, error) {
		if nodeid.Text(ref) {
			return ref, nil
		}
		if members == nil {
			d, err := s.Policy.Members(view.State)
			if err != nil {
				return ref, nil
			}
			members = &d
		}
		if id, ok := members.Resolve(ref); ok {
			return id, nil
		}
		return ref, nil
	}); err == nil {
		params = resolved
	}
	p, ok := rule.decode(params)
	if !ok {
		return denied
	}
	ctx, why := withRefusals(ctx)
	s = countObservationReads(s, r.Method)
	result, code := rule.run(ctx, s, view, session, p)
	if code != "ok" {
		code, input, _, shortage := cutCapacityRefusal(code)
		record(r.Method, session.User, code, why.r)
		return Reply{Schema: 1, Code: code, InputCode: input, Resource: shortage.Resource, Needed: shortage.Needed, Free: shortage.Free, Refusal: why.r}
	}
	data, err := json.Marshal(result)
	if err != nil {
		return Reply{Schema: 1, Code: "unavailable"}
	}
	return Reply{Schema: 1, Code: "ok", Data: data}
}

// call sends one typed query and decodes its reply strictly.
func call[P, R any](ctx context.Context, c Client, target sfcp.Peer, session access.Session, m api.Method[P, R], p P) (R, error) {
	r, _, err := callRoute(ctx, c, target, session, m, p)
	return r, err
}

// callRoute is call that also reports the route the reply took.
func callRoute[P, R any](ctx context.Context, c Client, target sfcp.Peer, session access.Session, m api.Method[P, R], p P) (R, api.Route, error) {
	var zero R
	if c.Verify(session) != nil {
		if c.expired(session) {
			return zero, api.Route{}, fmt.Errorf("%w (the login session expired)", sfcp.ErrAdmission)
		}
		return zero, api.Route{}, fmt.Errorf("%w (the login session is not valid for this cluster)", sfcp.ErrAdmission)
	}
	if v, ok := any(p).(validator); ok && !v.Valid() {
		return zero, api.Route{}, fmt.Errorf("%w (%s: the request fields are not valid)", sfcp.ErrAdmission, m.Name)
	}
	params, err := json.Marshal(p)
	if err != nil {
		return zero, api.Route{}, err
	}
	body, err := requestBody(Request{Method: m.Name, Params: params})
	if err != nil {
		return zero, api.Route{}, err
	}
	reply, _, err := c.exchange(ctx, target, func(conn *sfcp.Session) (Envelope, error) {
		return Envelope{Body: body, Session: &session, Signature: ed25519.Sign(c.Self.Private, access.RequestBytes(session, conn.PeerChallenge(), body))}, nil
	}, true)
	if err != nil {
		return zero, api.Route{}, err
	}
	var result R
	if len(reply.Data) == 0 || lenient(reply.Data, &result) != nil {
		return zero, api.Route{}, sfcp.ErrFrame
	}
	return result, api.Route{Node: reply.Node, RelayedBy: reply.RelayedBy}, nil
}
