// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// ingress-list: the reading server selects the rows the caller may see, asks
// each owner server once for its rows (ingress-observe-list), all owners side
// by side, and answers what fits in one reply.

const (
	ingressOwnerWait  = time.Second // for a connected owner to answer
	ingressOwnerCalls = 16          // at once, per answer
	ingressListBudget = 112 << 10
	// An owner's reply travels in a Management frame of 128 KiB; the rest is
	// room for the reply's own envelope.
	ingressOwnerBudget = 96 << 10
	ingressRowsPerList = 4 // inner rows of one mapping, as in `ingresses`
)

// ingressOwnerAsk is the rows one owner server is asked for. Without keys the
// owner answers its node summary only.
type ingressOwnerAsk struct {
	Node  string
	Owner [32]byte
	Keys  []string
}

// ingressOwnerAnswer is what came of one ask: Page, or Silent with the reason
// no answer came, or Err for an answer that could not be used.
type ownerAnswer[T any] struct {
	Page   T
	Silent string
	Err    error
}

type ingressOwnerAnswer = ownerAnswer[control.IngressPage]

var errIngressOwnerSilent = errors.New("ingress owner did not answer")

type ingressOwners = ownerCalls[ingressOwnerAsk, control.IngressPage]

// ownerCalls asks the owner servers of an answer's rows.
type ownerCalls[A interface{ server() [32]byte }, T any] struct {
	self      [32]byte
	connected func([32]byte) bool
	// ask returns errIngressOwnerSilent (wrapped) when the call got no
	// answer. It must end when ctx does.
	ask func(context.Context, A) (T, error)
}

func (a ingressOwnerAsk) server() [32]byte { return a.Owner }

// collect asks every owner, at most ingressOwnerCalls at once. A node with no
// session is not waited for. Cancelling ctx cancels the calls under way and
// starts no more; collect returns when all of them have ended.
func (o ownerCalls[A, T]) collect(ctx context.Context, asks []A) []ownerAnswer[T] {
	out := make([]ownerAnswer[T], len(asks))
	slots := make(chan struct{}, ingressOwnerCalls)
	var wg sync.WaitGroup
	for i, a := range asks {
		if a.server() != o.self && !o.connected(a.server()) {
			out[i] = ownerAnswer[T]{Silent: control.IngressSilentDisconnected, Err: errors.New("no session to the node")}
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		if err := ctx.Err(); err != nil {
			out[i].Err = err
			continue
		}
		wg.Go(func() {
			defer func() { <-slots }()
			call := ctx
			if a.server() != o.self {
				var cancel context.CancelFunc
				call, cancel = context.WithTimeout(ctx, ingressOwnerWait)
				defer cancel()
			}
			page, err := o.ask(call, a)
			switch {
			case errors.Is(err, errIngressOwnerSilent) && ctx.Err() == nil:
				out[i] = ownerAnswer[T]{Silent: control.IngressSilentNoAnswer, Err: err}
			case err != nil:
				out[i].Err = err
			default:
				out[i].Page = page
			}
		})
	}
	wg.Wait()
	return out
}

// ingressAsks groups the selected rows by owner. A node query with no row
// still asks that node for its summary.
func ingressAsks(page control.IngressPage, node string) []ingressOwnerAsk {
	var asks []ingressOwnerAsk
	at := map[string]int{}
	for _, row := range page.Mappings {
		i, ok := at[row.Node]
		if !ok {
			i = len(asks)
			at[row.Node] = i
			asks = append(asks, ingressOwnerAsk{Node: row.Node, Owner: row.Owner})
		}
		asks[i].Keys = append(asks[i].Keys, row.Key)
	}
	if len(page.Mappings) == 0 && node != "" && len(page.Nodes) == 1 {
		asks = append(asks, ingressOwnerAsk{Node: node, Owner: page.Nodes[0].Owner})
	}
	return asks
}

// ingressListAnswer joins the committed page with what the owners said.
type ingressListAnswer struct {
	page    control.IngressPage // committed rows, not yet cut into inner pages
	asks    []ingressOwnerAsk
	answers []ingressOwnerAnswer
	metrics bool
}

// build is the answer with the first count rows, each with inner items of
// every list. Committed fields come from a.page alone, so the rows of one
// answer are of one Raft index; the owners add only what they observe.
func (a ingressListAnswer) build(count, inner int, withMetrics bool) control.IngressList {
	out := control.IngressList{IngressPage: a.page}
	out.Mappings = slices.Clone(a.page.Mappings[:count])
	if count < len(a.page.Mappings) {
		out.Next = out.Mappings[count-1].Key
	}
	answered := map[string]ingressOwnerAnswer{}
	for i, ask := range a.asks {
		answered[ask.Node] = a.answers[i]
	}
	kept := map[string]bool{}
	for i := range out.Mappings {
		row := &out.Mappings[i]
		kept[row.Node] = true
		answer := answered[row.Node]
		var observed *control.IngressMapping
		for j := range answer.Page.Mappings {
			if m := &answer.Page.Mappings[j]; m.Key == row.Key && m.Owner == row.Owner && answer.Page.RootRevision == a.page.RootRevision {
				observed = m
			}
		}
		switch {
		case answer.Silent != "":
			row.Error, row.Unreachable = "NODE_UNREACHABLE", answer.Silent
		case observed == nil:
			row.Error = "OBSERVATION_UNAVAILABLE"
		case observed.Generation != row.Generation:
			row.Error = "GENERATION_PENDING"
		default:
			row.Ready, row.Draining, row.Error, row.ObservedAt = observed.Ready, observed.Draining, observed.Error, observed.ObservedAt
			if observed.Runtime != nil {
				snapshot := *observed.Runtime
				row.Runtime = &snapshot
			}
		}
		width := inner
		if observed != nil && observed.Next != 0 {
			width = min(inner, int(observed.Next))
		}
		pageIngressRows(row, control.IngressQuery{}, width)
		if row.Runtime == nil {
			continue
		}
		row.CertificatesTotal = observed.CertificatesTotal
		if row.Next == 0 && row.CertificatesTotal > width {
			row.Next = uint32(width)
		}
		row.MetricsNext = observed.MetricsNext
		if !withMetrics {
			if a.metrics {
				row.Runtime.Metrics, row.MetricsNext = ingress.Metrics{}, 1
			}
			continue
		}
		if cutIngressMetrics(&row.Runtime.Metrics, width) {
			row.MetricsNext = uint32(width)
		}
	}
	if len(a.asks) == 1 && len(a.asks[0].Keys) == 0 {
		kept[a.asks[0].Node] = true
	}
	out.Nodes = nil
	for _, sum := range a.page.Nodes {
		if !kept[sum.Node] {
			continue
		}
		answer := answered[sum.Node]
		sum.Connections, sum.Requests = -1, -1
		if len(answer.Page.Nodes) == 1 && answer.Page.Nodes[0].Node == sum.Node && answer.Page.RootRevision == a.page.RootRevision {
			seen := answer.Page.Nodes[0]
			sum.Enabled, sum.Configuration, sum.Gateways = seen.Enabled, seen.Configuration, seen.Gateways
			sum.Connections, sum.Requests = seen.Connections, seen.Requests
		}
		out.Nodes = append(out.Nodes, sum)
	}
	for node, answer := range answered {
		if kept[node] && answer.Silent != "" {
			out.Silent = append(out.Silent, control.IngressSilentNode{Node: node, Reason: answer.Silent})
		}
	}
	slices.SortFunc(out.Silent, func(x, y control.IngressSilentNode) int { return strings.Compare(x.Node, y.Node) })
	return out
}

// upToOwners ends the page before the first row an owner left out of its
// reply for size (its Next names the last row it sent); the next page starts
// there.
func (a ingressListAnswer) upToOwners() ingressListAnswer {
	stopped := map[string]string{}
	for i, ask := range a.asks {
		if next := a.answers[i].Page.Next; next != "" {
			stopped[ask.Node] = next
		}
	}
	for i, row := range a.page.Mappings {
		if last, ok := stopped[row.Node]; ok && row.Key > last && i > 0 {
			a.page.Mappings, a.page.Next = a.page.Mappings[:i], a.page.Mappings[i-1].Key
			break
		}
	}
	return a
}

// fit is the largest answer within budget: fewer rows first, and for a single
// row that is still too large, fewer inner items (its Next says where to read
// on) and then no metrics. It never fails.
func (a ingressListAnswer) fit(budget int) control.IngressList {
	a = a.upToOwners()
	fits := func(l control.IngressList) bool {
		raw, err := json.Marshal(l)
		return err == nil && len(raw) <= budget
	}
	for count := len(a.page.Mappings); count > 1; count-- {
		if out := a.build(count, ingressRowsPerList, a.metrics); fits(out) {
			return out
		}
	}
	count := min(1, len(a.page.Mappings))
	for inner := ingressRowsPerList; inner > 1; inner /= 2 {
		if out := a.build(count, inner, a.metrics); fits(out) {
			return out
		}
	}
	if out := a.build(count, 1, a.metrics); fits(out) {
		return out
	}
	return a.build(count, 1, false)
}

// cutIngressMetrics keeps the first rows of each dimension and drops the
// error list, which `ingresses` Part errors reads. It reports whether any
// dimension had more.
func cutIngressMetrics(m *ingress.Metrics, rows int) bool {
	more := max(len(m.Routes), len(m.Backends), len(m.Gateways), len(m.Conditions)) > rows
	m.Errors = nil
	m.Routes = slices.Clone(m.Routes[:min(rows, len(m.Routes))])
	m.Backends = slices.Clone(m.Backends[:min(rows, len(m.Backends))])
	m.Gateways = slices.Clone(m.Gateways[:min(rows, len(m.Gateways))])
	m.Conditions = slices.Clone(m.Conditions[:min(rows, len(m.Conditions))])
	return more
}

// readIngressList answers ingress-list. Its caller checks the selection once
// more against a latest read.
func (r *Runtime) readIngressList(ctx context.Context, read control.IngressListRead) (control.IngressList, error) {
	view, err := r.currentView(ctx)
	if err != nil || view.Local {
		return control.IngressList{}, fmt.Errorf("%w: no current view to list ingresses from", sfcp.ErrAdmission)
	}
	page, err := r.controlPolicy.IngressList(view.State, read.Session, time.Now().Unix(), read.Query, control.IngressListMax)
	if err != nil {
		return control.IngressList{}, err
	}
	asks := ingressAsks(page, read.Query.Node)
	owners := ingressOwners{
		self:      r.Identity.Public,
		connected: func(owner [32]byte) bool { return r.Mesh.Connected(sfcp.Identity(owner)) },
		ask: func(ctx context.Context, a ingressOwnerAsk) (control.IngressPage, error) {
			q := read.Query
			q.Node, q.After = a.Node, ""
			ask := control.IngressListRead{Session: read.Session, Query: q, Keys: a.Keys}
			if a.Owner == r.Identity.Public {
				return r.observeIngressList(ctx, ask)
			}
			return askOwner[control.IngressPage](ctx, r, a.Owner, "ingress-observe-list", ask)
		},
	}
	answers := owners.collect(ctx, asks)
	if err := ctx.Err(); err != nil {
		return control.IngressList{}, err
	}
	for i, a := range asks {
		r.logIngressOwner("ingress list", a.Node, answers[i].Silent, answers[i].Err)
	}
	return ingressListAnswer{page: page, asks: asks, answers: answers, metrics: read.Query.Metrics}.fit(ingressListBudget), nil
}

// logIngressOwner logs why a node's rows are not observed, when that changes,
// and when it answers again.
func (r *Runtime) logIngressOwner(what, node, silent string, failed error) {
	cause := silent
	if cause == "" && failed != nil {
		cause = "unavailable"
	}
	key := what + " " + node
	before, had := r.ingressListSilent.Load(key)
	switch {
	case cause == "" && had:
		r.ingressListSilent.Delete(key)
		logsub.Infof(logsub.Ingress, "%s: node %s answers again (was %s)", what, node, before)
	case cause != "" && before != cause:
		r.ingressListSilent.Store(key, cause)
		logsub.Warnf(logsub.Ingress, "%s: node %s not observed: %s: %v", what, node, cause, failed)
	}
}

// observeIngressList answers ingress-observe-list: this server's live state
// of the listed mappings it owns, for a session that may see them, and its
// node summary. It stops when ctx does.
func (r *Runtime) observeIngressList(ctx context.Context, read control.IngressListRead) (control.IngressPage, error) {
	view, err := r.currentView(ctx)
	if err != nil || view.Local {
		return control.IngressPage{}, fmt.Errorf("%w: no current view to observe ingresses with", sfcp.ErrAdmission)
	}
	node := r.Engine().ObservedNodeID()
	if read.Query.Node != node {
		return control.IngressPage{}, fmt.Errorf("%w: asked for node %q, this is %q", sfcp.ErrAdmission, read.Query.Node, node)
	}
	page, err := r.controlPolicy.IngressRows(view.State, read.Session, time.Now().Unix(), read.Query, read.Keys)
	if err != nil {
		return control.IngressPage{}, err
	}
	r.life.RLock()
	defer r.life.RUnlock()
	if r.closed {
		return control.IngressPage{}, fmt.Errorf("%w: node is closing", sfcp.ErrAdmission)
	}
	if err := r.fillIngressNodes(view.State, &page, page.SummaryRefs, 0); err != nil {
		return control.IngressPage{}, err
	}
	for i := range page.Mappings {
		if err := ctx.Err(); err != nil {
			return control.IngressPage{}, err
		}
		row := &page.Mappings[i]
		if row.Owner != r.Identity.Public || row.Node != node {
			return control.IngressPage{}, fmt.Errorf("%w: %q is not this server's mapping", sfcp.ErrAdmission, row.Key)
		}
		r.observeIngressRow(row, read.Query.Metrics)
	}
	return fitIngressRows(page, ingressOwnerBudget), nil
}

// fitIngressRows is an owner's reply within budget: its rows in key order as
// long as they fit, at least one, with Next naming the last one sent when it
// stops early. One row too large alone is shortened as fit does. Spec and
// Blocks are left out; the reader has its own.
func fitIngressRows(page control.IngressPage, budget int) control.IngressPage {
	build := func(count, inner int, metrics bool) control.IngressPage {
		out := page
		out.Next = ""
		if count < len(page.Mappings) {
			out.Next = page.Mappings[count-1].Key
		}
		out.Mappings = slices.Clone(page.Mappings[:count])
		for i := range out.Mappings {
			row := &out.Mappings[i]
			if row.Runtime != nil {
				snapshot := *row.Runtime
				row.Runtime = &snapshot
			}
			pageIngressRows(row, control.IngressQuery{}, inner)
			if row.Runtime != nil {
				if !metrics {
					if len(row.Runtime.Metrics.Routes)+len(row.Runtime.Metrics.Backends) > 0 {
						row.MetricsNext = 1
					}
					row.Runtime.Metrics = ingress.Metrics{}
				} else if cutIngressMetrics(&row.Runtime.Metrics, inner) {
					row.MetricsNext = uint32(inner)
				}
			}
			row.Spec, row.Blocks = ingress.Spec{}, nil
		}
		return out
	}
	fits := func(p control.IngressPage) bool {
		raw, err := json.Marshal(p)
		return err == nil && len(raw) <= budget
	}
	for count := len(page.Mappings); count > 1; count-- {
		if out := build(count, ingressRowsPerList, true); fits(out) {
			return out
		}
	}
	count := min(1, len(page.Mappings))
	for inner := ingressRowsPerList; inner >= 1; inner /= 2 {
		if out := build(count, inner, true); fits(out) {
			return out
		}
	}
	return build(count, 1, false)
}

// ingressListReadModule serves ingress-observe-list to a member.
func (r *Runtime) ingressListReadModule(ctx context.Context, key string, input []byte) (json.RawMessage, error) {
	caller, err := identity.ParseKey(key)
	if err != nil {
		return nil, fmt.Errorf("%w: unreadable caller key", sfcp.ErrAdmission)
	}
	if peer, known := r.Mesh.Peer(sfcp.Identity(caller)); !known || !peer.Member {
		return nil, fmt.Errorf("%w: the caller is not a member", sfcp.ErrAdmission)
	}
	read, err := schema.Decode[control.IngressListRead](input)
	if err != nil {
		return nil, err
	}
	page, err := r.observeIngressList(ctx, read)
	if err != nil {
		logsub.Warnf(logsub.Ingress, "ingress list: refused to observe: %v", err)
		return nil, err
	}
	return json.Marshal(page)
}

// askOwner is one Management read of an owner server. A call that got no
// answer is errIngressOwnerSilent.
func askOwner[T any](ctx context.Context, r *Runtime, owner [32]byte, method string, input any) (T, error) {
	var zero T
	peer, known := r.Mesh.Peer(sfcp.Identity(owner))
	if !known {
		return zero, fmt.Errorf("%w: the owner is not a known peer", errIngressOwnerSilent)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return zero, err
	}
	reply, err := cluster.CallManagement(ctx, r.Mesh, r.Identity, r.controlPolicy.Cluster, peer, cluster.ManagementRequest{Method: method, Input: raw})
	var refused *cluster.ManagementError
	if errors.As(err, &refused) && refused.Code != "transport" {
		return zero, err
	}
	if err != nil {
		return zero, fmt.Errorf("%w: %v", errIngressOwnerSilent, err)
	}
	return schema.Decode[T](reply.Data)
}
