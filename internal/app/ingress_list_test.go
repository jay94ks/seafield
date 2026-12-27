// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func ingressListKey(n byte) [32]byte { return [32]byte{n} }

// Every owner call ends when the request is cancelled, none is started after,
// and no more than ingressOwnerCalls run at once.
func TestIngressOwnerCallsAreBoundedAndCancelled(t *testing.T) {
	var running, started, peak atomic.Int32
	owners := ingressOwners{
		self:      ingressListKey(200),
		connected: func([32]byte) bool { return true },
		ask: func(ctx context.Context, _ ingressOwnerAsk) (control.IngressPage, error) {
			started.Add(1)
			now := running.Add(1)
			defer running.Add(-1)
			for old := peak.Load(); now > old && !peak.CompareAndSwap(old, now); old = peak.Load() {
			}
			<-ctx.Done()
			return control.IngressPage{}, fmt.Errorf("%w: %v", errIngressOwnerSilent, ctx.Err())
		},
	}
	var asks []ingressOwnerAsk
	for i := range 32 {
		asks = append(asks, ingressOwnerAsk{Node: fmt.Sprint(i), Owner: ingressListKey(byte(i))})
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan []ingressOwnerAnswer)
	go func() { done <- owners.collect(ctx, asks) }()
	for running.Load() < ingressOwnerCalls {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case answers := <-done:
		for _, a := range answers {
			if a.Silent != "" || a.Err == nil {
				t.Fatal("a cancelled call was taken for a silent node", a)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("collect did not return")
	}
	if running.Load() != 0 || peak.Load() != ingressOwnerCalls || started.Load() != ingressOwnerCalls {
		t.Fatal("still running", running.Load(), "peak", peak.Load(), "started", started.Load())
	}
}

// A node with no session is silent at once; a connected one that does not
// answer is waited for ingressOwnerWait; the two are told apart.
func TestIngressSilentNodes(t *testing.T) {
	var mu sync.Mutex
	asked := map[string]bool{}
	owners := ingressOwners{
		self:      ingressListKey(1),
		connected: func(o [32]byte) bool { return o != ingressListKey(2) },
		ask: func(ctx context.Context, a ingressOwnerAsk) (control.IngressPage, error) {
			mu.Lock()
			asked[a.Node] = true
			mu.Unlock()
			if a.Node == "mute" {
				<-ctx.Done()
				return control.IngressPage{}, fmt.Errorf("%w: %v", errIngressOwnerSilent, ctx.Err())
			}
			return control.IngressPage{RootRevision: 7}, nil
		},
	}
	start := time.Now()
	answers := owners.collect(context.Background(), []ingressOwnerAsk{{Node: "self", Owner: ingressListKey(1)}, {Node: "down", Owner: ingressListKey(2)}, {Node: "mute", Owner: ingressListKey(3)}})
	took := time.Since(start)
	if answers[0].Silent != "" || answers[1].Silent != control.IngressSilentDisconnected || answers[2].Silent != control.IngressSilentNoAnswer || asked["down"] {
		t.Fatal(answers, asked)
	}
	if took < ingressOwnerWait || took > ingressOwnerWait+2*time.Second {
		t.Fatal("waited", took)
	}
	start = time.Now()
	owners.collect(context.Background(), []ingressOwnerAsk{{Node: "down", Owner: ingressListKey(2)}})
	if time.Since(start) > ingressOwnerWait/2 {
		t.Fatal("a disconnected node was waited for")
	}
}

// listFixture is rows mappings spread over two nodes, each with routes routes,
// and what their owners observed.
func listFixture(rows, routes int, pad string) ingressListAnswer {
	a := ingressListAnswer{page: control.IngressPage{Schema: 1, Index: 9, RootRevision: 7}, metrics: true}
	for i := range rows {
		node := fmt.Sprintf("node-%d", i%2)
		row := control.IngressMapping{Key: fmt.Sprintf("key-%03d", i), Node: node, Owner: ingressListKey(byte(i % 2)), Generation: 1}
		for r := range routes {
			row.Spec.Routes = append(row.Spec.Routes, ingress.Route{ID: fmt.Sprintf("r%d", r), Host: pad + ".example", Prefix: "/"})
		}
		a.page.Mappings = append(a.page.Mappings, row)
	}
	a.page.Nodes = []control.IngressNodeSummary{{Node: "node-0"}, {Node: "node-1"}}
	a.asks = ingressAsks(a.page, "")
	for _, ask := range a.asks {
		observed := control.IngressPage{RootRevision: 7, Nodes: []control.IngressNodeSummary{{Node: ask.Node, Connections: 3}}}
		for _, m := range a.page.Mappings {
			if m.Node == ask.Node {
				runtime := &ingress.InstanceSnapshot{}
				for n := range routes {
					runtime.Metrics.Routes = append(runtime.Metrics.Routes, ingress.Metric{ID: fmt.Sprint(n)})
				}
				observed.Mappings = append(observed.Mappings, control.IngressMapping{Key: m.Key, Owner: m.Owner, Generation: 1, Ready: true, Runtime: runtime})
			}
		}
		a.answers = append(a.answers, ingressOwnerAnswer{Page: observed})
	}
	return a
}

func TestIngressListFitsItsBudget(t *testing.T) {
	a := listFixture(32, 6, strings.Repeat("h", 100))
	size := func(l control.IngressList) int { raw, _ := json.Marshal(l); return len(raw) }
	whole := a.fit(1 << 20)
	if len(whole.Mappings) != 32 || whole.Next != "" || !whole.Mappings[0].Ready || whole.Mappings[0].Next != 4 || whole.Mappings[0].MetricsNext != 4 || len(whole.Mappings[0].Runtime.Metrics.Routes) != 4 || whole.Nodes[0].Connections != 3 {
		t.Fatalf("%+v", whole.Mappings[0])
	}
	cut := a.fit(size(whole) / 3)
	n := len(cut.Mappings)
	if n < 2 || n >= 32 || cut.Next != cut.Mappings[n-1].Key || size(cut) > size(whole)/3 {
		t.Fatal("rows", n, "next", cut.Next)
	}

	// One mapping at the route limit that does not fit comes back with
	// fewer of them and says where to read on.
	one := listFixture(1, 256, strings.Repeat("h", 200))
	full := one.fit(1 << 20)
	for budget := size(full) - 1; budget >= 0; budget -= 97 {
		got := one.fit(budget)
		if len(got.Mappings) != 1 || got.Mappings[0].Next == 0 || got.Mappings[0].RoutesTotal != 256 || len(got.Mappings[0].Spec.Routes) != int(got.Mappings[0].Next) || got.Next != "" {
			t.Fatal("budget", budget, got.Mappings[0].Next, len(got.Mappings[0].Spec.Routes))
		}
	}
	if least := one.fit(0).Mappings[0]; least.Next != 1 || least.MetricsNext == 0 || len(least.Runtime.Metrics.Routes) != 0 {
		t.Fatal(least.Next, least.MetricsNext)
	}
}

func TestIngressListRowsWithoutAnObservation(t *testing.T) {
	a := listFixture(4, 1, "h")
	a.answers[0] = ingressOwnerAnswer{Silent: control.IngressSilentNoAnswer}
	a.answers[1].Page.Mappings[0].Generation = 2
	a.answers[1].Page.Mappings = a.answers[1].Page.Mappings[:1]
	got := a.fit(1 << 20)
	states := ""
	for _, m := range got.Mappings {
		states += m.Error + "/" + m.Unreachable + " "
	}
	want := "NODE_UNREACHABLE/no-answer GENERATION_PENDING/ NODE_UNREACHABLE/no-answer OBSERVATION_UNAVAILABLE/ "
	if states != want || len(got.Silent) != 1 || got.Silent[0].Node != "node-0" || got.Nodes[0].Connections != -1 {
		t.Fatalf("%q %+v %+v", states, got.Silent, got.Nodes)
	}
}

// ownerFrame is the reply of an owner as the Management frame that carries it.
func ownerFrame(t *testing.T, page control.IngressPage) error {
	t.Helper()
	data, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	return managementFrame(t, data)
}

// managementFrame sends data as an owner's reply.
func managementFrame(t *testing.T, data []byte) error {
	t.Helper()
	body, err := json.Marshal(cluster.ManagementReply{Schema: 1, Code: "ok", Node: "node-0", Leader: "node-0", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(body)
	return sfcp.WriteFrame(io.Discard, sfcp.Frame{Purpose: sfcp.Management, Kind: sfcp.KindResponse, Request: 1, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: body}, {Tag: 2, Required: true, Value: digest[:]}}})
}

// One owner holding 32 busy mappings answers in frames that can be sent, and
// following Next shows every row once, none as unreachable or unobserved.
func TestIngressOwnerReplyFitsItsFrame(t *testing.T) {
	id := func(kind string, n int) string { return fmt.Sprintf("%s-%s-%03d", kind, strings.Repeat("x", 100), n) }
	metrics := func(kind string) []ingress.Metric {
		var out []ingress.Metric
		for n := range 6 {
			out = append(out, ingress.Metric{ID: id(kind, n), OpenConnections: 1 << 60, Requests: 1 << 60, Blocked: 1 << 60, ReceivedBytes: 1 << 60, SentBytes: 1 << 60, Rate: 123456.789, Responses: [4]uint64{1 << 60, 1 << 60, 1 << 60, 1 << 60}, P50MS: 1 << 40, P95MS: 1 << 40, P99MS: 1 << 40,
				Failures: map[string]uint64{"connect-refused": 1 << 60, "header-timeout": 1 << 60, "no-healthy-backend": 1 << 60}})
		}
		return out
	}
	rows := listFixture(32, 6, "h").page.Mappings
	for i := range rows {
		rows[i].Node, rows[i].Owner = "node-0", ingressListKey(0)
	}
	committed := control.IngressPage{Schema: 1, Index: 9, RootRevision: 7, Mappings: rows, Nodes: []control.IngressNodeSummary{{Node: "node-0"}}}
	observed := func(keys []string) control.IngressPage {
		page := control.IngressPage{Schema: 1, Index: 9, RootRevision: 7, Nodes: []control.IngressNodeSummary{{Node: "node-0"}}}
		for _, row := range rows {
			if !slices.Contains(keys, row.Key) {
				continue
			}
			runtime := &ingress.InstanceSnapshot{Metrics: ingress.Metrics{Instance: metrics("i")[0], Routes: metrics("route"), Backends: metrics("backend"), Gateways: metrics("gateway"), Conditions: metrics("condition")}}
			for n := range 6 {
				runtime.Certificates = append(runtime.Certificates, ingress.CertificateObservation{Host: id("host", n), Fingerprint: sha256.Sum256([]byte(id("cert", n)))})
			}
			row.Ready, row.Runtime = true, runtime
			page.Mappings = append(page.Mappings, row)
		}
		return page
	}
	if ownerFrame(t, observed(ingressAsks(committed, "")[0].Keys)) == nil {
		t.Fatal("the fixture does not exceed a frame")
	}
	seen := map[string]int{}
	after, pages := "", 0
	for {
		page := committed
		page.Mappings = nil
		for _, row := range rows {
			if row.Key > after {
				page.Mappings = append(page.Mappings, row)
			}
		}
		asks := ingressAsks(page, "")
		reply := fitIngressRows(observed(asks[0].Keys), ingressOwnerBudget)
		if err := ownerFrame(t, reply); err != nil {
			t.Fatal("page", pages, err)
		}
		list := ingressListAnswer{page: page, asks: asks, answers: []ingressOwnerAnswer{{Page: reply}}, metrics: true}.fit(ingressListBudget)
		for _, m := range list.Mappings {
			seen[m.Key]++
			if m.Error != "" || !m.Ready || m.Runtime == nil {
				t.Fatal(m.Key, m.Error, m.Unreachable)
			}
		}
		if pages++; list.Next == "" || pages > 32 {
			break
		}
		after = list.Next
	}
	if len(seen) != 32 || pages < 2 {
		t.Fatal(len(seen), "rows in", pages, "pages")
	}
	for key, n := range seen {
		if n != 1 {
			t.Fatal(key, "shown", n, "times")
		}
	}

	// A single row over the budget is shortened, and the reader goes on
	// from where the owner cut it.
	one := observed([]string{rows[0].Key})
	reply := fitIngressRows(one, 6<<10)
	page := committed
	page.Mappings = rows[:1]
	list := ingressListAnswer{page: page, asks: ingressAsks(page, ""), answers: []ingressOwnerAnswer{{Page: reply}}, metrics: true}.fit(ingressListBudget)
	row := list.Mappings[0]
	if row.Error != "" || row.Next == 0 || row.Next >= 4 || len(row.Runtime.Certificates) != int(row.Next) || len(row.Spec.Routes) != int(row.Next) {
		t.Fatal(row.Error, row.Next, len(row.Spec.Routes))
	}
}
