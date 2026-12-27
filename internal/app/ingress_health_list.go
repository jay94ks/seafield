// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// ingressHealthAsk is what an owner is sent for ingress-health-observe.
type ingressHealthAsk struct{ Session access.Session }

// ingressHealthSeen is one node's answer. Truncated says its reply could not
// carry every down backend.
type ingressHealthSeen struct {
	control.IngressHealthResult
	Truncated bool `json:",omitempty"`
}

// fitIngressHealth is an owner's reply within budget: the down backends that
// fit, in order.
func fitIngressHealth(result control.IngressHealthResult, budget int) ingressHealthSeen {
	seen := ingressHealthSeen{IngressHealthResult: result}
	size := func(n int) int {
		out := seen
		out.Down, out.Truncated = result.Down[:n], n < len(result.Down)
		raw, _ := json.Marshal(out)
		return len(raw)
	}
	if n := len(result.Down); size(n) > budget {
		n = sort.Search(n, func(i int) bool { return size(i+1) > budget })
		seen.Down, seen.Truncated = result.Down[:n], true
	}
	return seen
}

type healthOwner control.IngressHealthNode

func (a healthOwner) server() [32]byte { return a.Owner }

// readIngressHealthList asks every node the session may see for the backends
// it holds down, at once.
func (r *Runtime) readIngressHealthList(ctx context.Context, session access.Session, q control.IngressHealthListQuery) (control.IngressHealthList, error) {
	view, err := r.Engine().Read(ctx, false)
	if err != nil {
		return control.IngressHealthList{}, err
	}
	nodes, limited, err := r.controlPolicy.IngressHealthNodes(view.State, session, time.Now().Unix(), q)
	if err != nil {
		return control.IngressHealthList{}, err
	}
	asks := make([]healthOwner, len(nodes))
	for i, n := range nodes {
		asks[i] = healthOwner(n)
	}
	calls := ownerCalls[healthOwner, ingressHealthSeen]{
		self:      r.Identity.Public,
		connected: func(owner [32]byte) bool { return r.Mesh.Connected(sfcp.Identity(owner)) },
		ask: func(ctx context.Context, a healthOwner) (ingressHealthSeen, error) {
			if a.Owner == r.Identity.Public {
				result, err := r.ingressHealth(ctx, session, control.IngressHealth{Node: a.Node, Action: "list"})
				return ingressHealthSeen{IngressHealthResult: result}, err
			}
			return askOwner[ingressHealthSeen](ctx, r, a.Owner, "ingress-health-observe", ingressHealthAsk{Session: session})
		},
	}
	answers := calls.collect(ctx, asks)
	if err := ctx.Err(); err != nil {
		return control.IngressHealthList{}, err
	}
	for i, a := range asks {
		r.logIngressOwner("ingress health list", a.Node, answers[i].Silent, answers[i].Err)
	}
	return ingressHealthAnswer(asks, answers, limited, ingressListBudget), nil
}

// ingressHealthAnswer puts the answers in node order within budget: Next
// names the last node in it. A single node too large for it keeps the down
// backends that fit and is named in Truncated.
func ingressHealthAnswer(asks []healthOwner, answers []ownerAnswer[ingressHealthSeen], limited bool, budget int) control.IngressHealthList {
	out := control.IngressHealthList{Schema: 1, Limited: limited}
	size := func() int {
		raw, _ := json.Marshal(out)
		return len(raw)
	}
	last := ""
	for i, a := range asks {
		before := out
		answer := answers[i]
		switch {
		case answer.Silent != "":
			out.Silent = append(out.Silent, control.IngressSilentNode{Node: a.Node, Reason: answer.Silent})
		case answer.Err != nil || answer.Page.Node != a.Node || !answer.Page.Valid():
			out.Nodes = append(out.Nodes, control.IngressHealthResult{Schema: 1, Node: a.Node, Action: "list", Code: "INGRESS_HEALTH_UNAVAILABLE"})
		case limited && len(answer.Page.Down) == 0:
		default:
			out.Nodes = append(out.Nodes, answer.Page.IngressHealthResult)
			if answer.Page.Truncated {
				out.Truncated = append(out.Truncated, a.Node)
			}
		}
		if size() > budget {
			if len(before.Nodes)+len(before.Silent) > 0 {
				before.Next = last
				return before
			}
			// The first node alone is too large.
			if n := len(out.Nodes); n > 0 {
				down := out.Nodes[n-1].Down
				if !slices.Contains(out.Truncated, a.Node) {
					out.Truncated = append(out.Truncated, a.Node)
				}
				for len(down) > 0 && size() > budget {
					down = down[:len(down)/2]
					out.Nodes[n-1].Down = down
				}
			}
		}
		last = a.Node
	}
	return out
}

// ingressHealthReadModule serves ingress-health-observe to a member: this
// node's down backends as the session may see them.
func (r *Runtime) ingressHealthReadModule(ctx context.Context, key string, input []byte) (json.RawMessage, error) {
	caller, err := identity.ParseKey(key)
	if err != nil {
		return nil, fmt.Errorf("%w: unreadable caller key", sfcp.ErrAdmission)
	}
	if peer, known := r.Mesh.Peer(sfcp.Identity(caller)); !known || !peer.Member {
		return nil, fmt.Errorf("%w: the caller is not a member", sfcp.ErrAdmission)
	}
	ask, err := schema.Decode[ingressHealthAsk](input)
	if err != nil {
		return nil, err
	}
	result, err := r.ingressHealth(ctx, ask.Session, control.IngressHealth{Node: r.Engine().ObservedNodeID(), Action: "list"})
	if err != nil {
		logsub.Warnf(logsub.Ingress, "ingress health list: refused to observe: %v", err)
		return nil, err
	}
	return json.Marshal(fitIngressHealth(result, ingressOwnerBudget))
}
