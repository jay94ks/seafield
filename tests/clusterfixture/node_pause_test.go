// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"encoding/json"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/engine"
)

// held sends a request that the backend answers after hold, and reports its
// status (0: it failed).
func (p *prod) held(host, hold string) <-chan int { return p.heldAt(p.host, host, hold) }

// heldAt is held on the gateway at address.
func (p *prod) heldAt(address, host, hold string) <-chan int {
	out := make(chan int, 1)
	req, err := http.NewRequest(http.MethodGet, "http://"+address+"/?hold="+hold, nil)
	if err != nil {
		p.t.Fatal(err)
	}
	req.Host = host
	go func() {
		res, err := (&http.Client{Timeout: 2 * time.Minute}).Do(req)
		if err != nil {
			out <- 0
			return
		}
		defer res.Body.Close()
		if body, err := io.ReadAll(res.Body); err != nil || len(body) == 0 {
			out <- 0
			return
		}
		out <- res.StatusCode
	}()
	return out
}

// A node pause takes a backend off the gateway and waits for its requests
// before it stops the container: a resume meanwhile lets them end and the
// same container serves again, the only copy's requests are cut after 30 s,
// those of a service with a copy elsewhere end, and a realtime connection
// does not hold the pause.
func TestNodePauseWaitsForRequests(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Minute)
	defer cancel()
	p := newProd(t, ctx)
	p.must("first", shape{Image: "b", Timeout: "3m"})
	p.answersAll("before")
	node := p.c.Nodes[1]
	running := func(service string) bool {
		ids := node.Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/" + service})
		return slices.ContainsFunc(ids, func(id string) bool { return slices.Contains(node.Engine.Running(), id) })
	}
	answers := func(when string) {
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
			code, body := p.get(prodHosts[0])
			if code == 200 && running("server") {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal(when, code, body)
			}
		}
	}
	mark := uint64(0)
	change := func(id, action string, payload any) {
		p.c.Change(0, id, action, mark, payload)
		mark++
	}

	request := p.held(prodHosts[0], "20s")
	time.Sleep(2 * time.Second)
	change("pause-1", "pause-node", control.NodePauseChange{ID: prodIDs[1]})
	time.Sleep(8 * time.Second)
	if !running("server") {
		t.Fatal("stopped while its request ran")
	}
	change("resume-1", "resume-node", control.NodeSelection{ID: prodIDs[1]})
	if code := <-request; code != 200 {
		t.Fatal("request across a resume", code)
	}
	answers("after the resume")

	events, err := http.NewRequest(http.MethodGet, "http://"+p.host+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	events.Host = prodHosts[0]
	events.Header.Set("Accept", "text/event-stream")
	stream, err := http.DefaultClient.Do(events)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	single := p.held(prodHosts[0], "90s")
	var copied []<-chan int
	for range 4 {
		copied = append(copied, p.held(prodHosts[2], "45s"))
	}
	time.Sleep(2 * time.Second)
	begun := time.Now()
	change("pause-2", "pause-node", control.NodePauseChange{ID: prodIDs[1]})
	if code := <-single; code == 200 {
		t.Fatal("the only copy's long request ended with 200")
	}
	if cut := time.Since(begun); cut < 25*time.Second || cut > 75*time.Second {
		t.Fatal("the only copy's request was cut after", cut)
	}
	for _, c := range copied {
		if code := <-c; code != 200 {
			t.Fatal("request of a service with a copy elsewhere", code)
		}
	}
	for deadline := time.Now().Add(time.Minute); running("server") || running("rt-gateway/"+prodIDs[1]+"/r1"); time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			t.Fatal("still running", running("server"))
		}
	}
	change("resume-2", "resume-node", control.NodeSelection{ID: prodIDs[1]})
	answers("after the second resume")
}

// A copy that does not answer is no copy: its service keeps being served from
// the paused node until that container's own turn.
func TestNodePauseKeepsAServiceWhoseCopyIsDead(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Minute)
	defer cancel()
	p := newProd(t, ctx)
	p.must("first", shape{Image: "b", Timeout: "3m"})
	p.answersAll("before")
	other := p.c.Nodes[2].Engine
	dead := 0
	for _, id := range other.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/rt-gateway/" + prodIDs[2] + "/r1"}) {
		if slices.Contains(other.Running(), id) {
			if err := other.Exit(id, 1); err != nil {
				t.Fatal(err)
			}
			dead++
		}
	}
	if dead != 1 {
		t.Fatal("copies to kill", dead)
	}
	time.Sleep(20 * time.Second)
	p.answersAll("with one copy dead")
	// Both rows have a request open, so whichever goes first holds the pause.
	api, ws := p.held(prodHosts[0], "20s"), p.held(prodHosts[2], "20s")
	time.Sleep(2 * time.Second)
	p.c.Change(0, "pause", "pause-node", 0, control.NodePauseChange{ID: prodIDs[1]})
	time.Sleep(8 * time.Second)
	first, _ := p.get(prodHosts[0])
	second, _ := p.get(prodHosts[2])
	if first != 200 && second != 200 {
		t.Fatal("both services off the gateway at once", first, second)
	}
	if code := <-api; code != 200 {
		t.Fatal("api request", code)
	}
	if code := <-ws; code != 200 {
		t.Fatal("ws request", code)
	}
}

// A gateway that is not the app's owner serves through the backend grant: the
// pause waits for its requests too.
func TestNodePauseWaitsForASecondGateway(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Minute)
	defer cancel()
	p := newProd(t, ctx, Gateway(secondID))
	p.secondGateway()
	p.must("first", shape{Image: "b", Second: true, Timeout: "3m"})
	address, _, err := net.SplitHostPort(p.c.Nodes[4].Config.Node.Listen)
	if err != nil {
		t.Fatal(err)
	}
	if code := <-p.heldAt(address, secondHost, "1s"); code != 200 {
		t.Fatal("second gateway before", code)
	}
	request := p.heldAt(address, secondHost, "20s")
	time.Sleep(2 * time.Second)
	p.c.Change(0, "pause", "pause-node", 0, control.NodePauseChange{ID: prodIDs[2]})
	if code := <-request; code != 200 {
		t.Fatal("request through the second gateway", code)
	}
}

// A deploy that needs a paused node is accepted and waits: nothing on that node
// is started, what runs elsewhere keeps serving, and it goes on after the
// resume.
func TestNodePauseHoldsADeploy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	p := newProd(t, ctx)
	p.must("first", shape{Image: "b"})
	p.answersAll("before")
	p.c.Change(0, "pause", "pause-node", 0, control.NodePauseChange{ID: prodIDs[2]})
	for deadline := time.Now().Add(3 * time.Minute); p.running("shell"); time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			t.Fatal("shell still runs on the paused node")
		}
	}
	// The names of what stopped there leave the answers; the others stay.
	unnamed := func() (out []string) {
		apps, err := p.c.Policy.Apps(p.c.State())
		if err != nil {
			t.Fatal(err)
		}
		_, owners, known := apps.NetworkDNS(p.c.Nodes[1].Key)
		if !known || len(owners) == 0 {
			t.Fatal("no DNS view")
		}
		for _, owner := range owners {
			rows, err := p.c.Policy.AppDNSUnavailable(p.c.State(), owner.Config, uint64(time.Now().Unix()))
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range rows {
				out = append(out, row.Endpoint)
			}
		}
		return out
	}
	gone := unnamed()
	if !slices.ContainsFunc(gone, func(e string) bool { return strings.Contains(e, "/web/shell/") }) || slices.ContainsFunc(gone, func(e string) bool { return strings.Contains(e, "/web/server/") }) {
		t.Fatal("names during the pause", gone)
	}
	status := p.deploy("second", shape{Image: "b", Env: "two"}, 90*time.Second)
	if status == "second Succeeded" || status == "second Failed" || strings.Contains(status, "not accepted") {
		p.report()
		t.Fatal("deploy during the pause:", status)
	}
	if p.running("shell") {
		t.Fatal("started on a paused node")
	}
	if code, body := p.get(prodHosts[0]); code != 200 {
		p.report()
		t.Fatal("the other node does not serve during the pause", code, body)
	}
	apps, err := p.c.Policy.Apps(p.c.State())
	if err != nil {
		t.Fatal(err)
	}
	waits := p.c.Policy.PauseWaits(p.c.State(), apps, "shop", "web")
	if len(waits) != 1 || !strings.Contains(waits[0], "paused until") {
		p.report()
		i, _ := apps.Inventory("shop", "web")
		e, _ := i.Execution()
		progress, _ := e.Replacement()
		r, open := i.Retirement()
		raw, _ := json.Marshal(struct {
			E    any
			R    any
			Open bool
			S    string
		}{progress, r, open, status})
		t.Log(string(raw))
		t.Fatal("waits", waits)
	}
	p.c.Change(0, "resume", "resume-node", 1, control.NodeSelection{ID: prodIDs[2]})
	if status = p.settle("second", 10*time.Minute); status != "second Succeeded" {
		p.report()
		t.Fatal("after the resume:", status)
	}
	p.answersAll("after the deploy")
	if gone := unnamed(); len(gone) != 0 {
		t.Fatal("names after the resume", gone)
	}
}

// A node is paused with a request in progress and a deploy waiting for it,
// its engine stops and it boots again: the pause is over, what it had stopped
// runs again, and the deploy goes on.
func TestNodePauseThroughAReboot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	p := newProd(t, ctx)
	p.must("first", shape{Image: "b"})
	p.answersAll("before")
	node := p.c.Nodes[2]
	request := p.held(prodHosts[1], "15s")
	time.Sleep(2 * time.Second)
	p.c.Change(0, "pause", "pause-node", 0, control.NodePauseChange{ID: prodIDs[2], Hold: true})
	if status := p.deploy("second", shape{Image: "b", Env: "two"}, 20*time.Second); status == "second Succeeded" || status == "second Failed" || strings.Contains(status, "not accepted") {
		t.Fatal("deploy during the pause:", status)
	}
	if code := <-request; code != 200 {
		p.report()
		t.Fatal("request in progress at the pause", code)
	}
	for deadline := time.Now().Add(3 * time.Minute); p.running("shell") || p.running("scheduler"); time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			p.report()
			t.Fatal("still running on the paused node")
		}
	}
	// The engine stops, the machine boots again and sfcd starts.
	var list []string
	for _, id := range node.Engine.Running() {
		if err := node.Engine.Exit(id, 0); err != nil {
			t.Fatal(err)
		}
		list = append(list, id)
	}
	if err := engine.WriteStoppedList(node.Config.Node.StateDir, list); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(node.Config.Node.StateDir, "simulated-boot"), []byte("second-boot"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.c.RestartDaemon(2); err != nil {
		t.Fatal(err)
	}
	if status := p.settle("second", 10*time.Minute); status != "second Succeeded" {
		p.report()
		t.Fatal("after the boot:", status)
	}
	p.answersAll("after the reboot")
	d, err := p.c.Policy.Members(p.c.State())
	if err != nil {
		t.Fatal(err)
	}
	if d.Pause(prodIDs[2]).Enabled {
		t.Fatal("the pause stays after a boot")
	}
}

// pausedDeploy begins s as id and requires it to be accepted and unfinished.
func (p *prod) pausedDeploy(id string, s shape, wait time.Duration) {
	p.t.Helper()
	status := p.deploy(id, s, wait)
	if status == id+" Succeeded" || status == id+" Failed" || strings.Contains(status, "not accepted") {
		p.report()
		p.t.Fatal("deploy during the pause:", status)
	}
}

func (p *prod) runningOn(node int, service string) bool {
	engine := p.c.Nodes[node].Engine
	running := engine.Running()
	return slices.ContainsFunc(engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/" + service}), func(id string) bool { return slices.Contains(running, id) })
}

func (p *prod) until(what string, limit time.Duration, ok func() bool) {
	p.t.Helper()
	for deadline := time.Now().Add(limit); !ok(); time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			p.report()
			p.t.Fatal(what)
		}
	}
}

// A service that moves to a paused node keeps being served where it is, also
// across a restart of the leader, and is replaced only after the resume. A
// deploy that changes nothing on the paused node goes through.
func TestNodePauseHoldsAMoveToIt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	p := newProd(t, ctx)
	p.must("first", shape{Image: "b"})
	p.answersAll("before")
	p.c.Change(0, "pause", "pause-node", 0, control.NodePauseChange{ID: prodIDs[1], Hold: true})
	p.until("server still runs on the paused node", 3*time.Minute, func() bool { return !p.running("server") })
	// What changes nothing on the paused node is not held: shell is replaced.
	// The deploy ends when the unchanged Tasks there serve again.
	old := p.containers(prodHosts[1])
	p.pausedDeploy("untouched", shape{Image: "b", Touch: "shell"}, time.Minute)
	p.until("shell was not replaced during the pause", 3*time.Minute, func() bool { return p.containers(prodHosts[1]) != old && p.runningOn(2, "shell") })
	p.c.Change(0, "resume-first", "resume-node", 1, control.NodeSelection{ID: prodIDs[1]})
	if status := p.settle("untouched", 5*time.Minute); status != "untouched Succeeded" {
		p.report()
		t.Fatal("a deploy that touches nothing on the paused node:", status)
	}
	p.c.Change(0, "pause-again", "pause-node", 2, control.NodePauseChange{ID: prodIDs[1], Hold: true})
	p.until("server still runs on the paused node", 3*time.Minute, func() bool { return !p.running("server") })
	moved := shape{Image: "b", Touch: "shell", ShellAt: 1}
	serves := func(when string) {
		if code, body := p.get(prodHosts[1]); code != 200 || !p.runningOn(2, "shell") {
			p.report()
			t.Fatal(when, code, body)
		}
	}
	p.pausedDeploy("move", moved, 30*time.Second)
	for range 30 {
		serves("while the move waits")
		time.Sleep(time.Second)
	}
	for _, n := range p.c.Nodes[1:] {
		if n.ID == prodIDs[2] {
			peer := p.c.Peer(2)
			if err := p.c.Nodes[0].Runtime.Engine().TransferLeadership(ctx, n.ID, peer.Endpoint); err != nil {
				t.Fatal(err)
			}
		}
	}
	time.Sleep(45 * time.Second)
	if status := p.settle("move", 10*time.Second); status != "move Applying" || p.runningOn(1, "shell") {
		p.report()
		t.Fatal("after the leader changed:", status)
	}
	serves("after the leader changed")
	p.c.Change(0, "resume", "resume-node", 3, control.NodeSelection{ID: prodIDs[1]})
	if status := p.settle("move", 10*time.Minute); status != "move Succeeded" || !p.runningOn(1, "shell") {
		p.report()
		t.Fatal("after the resume:", status)
	}
	p.answersAll("after the move")
}

// A new line whose backend is on a paused node waits longer than five minutes
// without failing.
func TestNodePauseKeepsAWaitingLine(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	p := newProd(t, ctx, Gateway(prodIDs[1]))
	p.gatewayOnServer()
	p.must("first", shape{Image: "b"})
	p.answersAll("before")
	p.c.Change(0, "pause", "pause-node", 0, control.NodePauseChange{ID: prodIDs[2], Hold: true})
	p.until("shell still runs on the paused node", 3*time.Minute, func() bool { return !p.running("shell") })
	p.pausedDeploy("line", shape{Image: "b", ServerGateway: true}, 6*time.Minute)
	p.c.Change(0, "resume", "resume-node", 1, control.NodeSelection{ID: prodIDs[2]})
	if status := p.settle("line", 10*time.Minute); status != "line Succeeded" {
		p.report()
		t.Fatal("after the resume:", status)
	}
	p.answersAll("after the deploy")
}

// A deploy that waits with its first new containers not yet started is taken
// over by a corrected file.
func TestNodePauseTakesACorrectedFile(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	p := newProd(t, ctx)
	p.must("first", shape{Image: "b"})
	p.c.Change(0, "pause", "pause-node", 0, control.NodePauseChange{ID: prodIDs[1], Hold: true})
	p.until("server still runs on the paused node", 3*time.Minute, func() bool { return !p.running("server") })
	p.pausedDeploy("wrong", shape{Image: "c"}, 30*time.Second)
	p.pausedDeploy("corrected", shape{Image: "a"}, 30*time.Second)
	p.c.Change(0, "resume", "resume-node", 1, control.NodeSelection{ID: prodIDs[1]})
	if status := p.settle("corrected", 10*time.Minute); status != "corrected Succeeded" {
		p.report()
		t.Fatal("after the resume:", status)
	}
	p.answersAll("after the deploy")
}

// A pause that begins while a deploy is under way: the deploy waits and ends
// after the resume.
func TestNodePauseInTheMiddleOfADeploy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	p := newProd(t, ctx)
	p.must("first", shape{Image: "b"})
	p.answersAll("before")
	p.pausedDeploy("second", shape{Image: "b", Env: "two"}, 3*time.Second)
	p.c.Change(0, "pause", "pause-node", 0, control.NodePauseChange{ID: prodIDs[2], Hold: true})
	p.until("still running on the paused node", 5*time.Minute, func() bool { return !p.running("shell") && !p.running("scheduler") })
	time.Sleep(time.Minute)
	if status := p.settle("second", 10*time.Second); status == "second Failed" || p.running("shell") || p.running("scheduler") {
		p.report()
		t.Fatal("during the pause:", status)
	}
	p.c.Change(0, "resume", "resume-node", 1, control.NodeSelection{ID: prodIDs[2]})
	if status := p.settle("second", 10*time.Minute); status != "second Succeeded" {
		p.report()
		t.Fatal("after the resume:", status)
	}
	p.answersAll("after the deploy")
}

// A container the engine stopped is in its start tries when the pause begins:
// the pause stops it and nothing starts it before the pause ends.
func TestNodePauseStopsAContainerInItsStartTries(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	p := newProd(t, ctx, ShortStartTries(20*time.Second))
	p.must("first", shape{Image: "b"})
	p.answersAll("before")
	node := p.c.Nodes[2]
	var ids []string
	for _, id := range node.Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/shell"}) {
		if slices.Contains(node.Engine.Running(), id) {
			ids = append(ids, id)
			if err := node.Engine.Exit(id, 143); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := engine.WriteStoppedList(node.Config.Node.StateDir, ids); err != nil {
		t.Fatal(err)
	}
	if err := p.c.RestartDaemon(2); err != nil {
		t.Fatal(err)
	}
	p.until("not started after the engine stop", 3*time.Minute, func() bool { return p.running("shell") })
	time.Sleep(5 * time.Second)
	p.c.Change(0, "pause", "pause-node", 0, control.NodePauseChange{ID: prodIDs[2], Hold: true})
	p.until("shell still runs", 3*time.Minute, func() bool { return !p.running("shell") })
	for range 75 {
		time.Sleep(time.Second)
		if p.running("shell") {
			t.Fatal("started in the middle of the pause")
		}
	}
	p.c.Change(0, "resume", "resume-node", 1, control.NodeSelection{ID: prodIDs[2]})
	p.until("not started after the resume", 3*time.Minute, func() bool { return p.running("shell") })
}

// gatewayOnServer makes node 1, which runs tasks, a gateway with secondHost.
func (p *prod) gatewayOnServer() {
	p.t.Helper()
	c := p.c
	host, _, err := net.SplitHostPort(c.Nodes[1].Config.Node.Listen)
	if err != nil {
		p.t.Fatal(err)
	}
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(host)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: host + ":80"}}}
	c.Change(0, "gateway-1", "set-node-gateways", 0, control.NodeGatewaysChange{Node: prodIDs[1], External: &external})
	book, err := c.Policy.IngressTree(c.State())
	if err != nil {
		p.t.Fatal(err)
	}
	raw, _ := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
	c.Change(0, "domain-"+secondHost, control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: secondHost, Value: raw}}})
	time.Sleep(5 * time.Second)
}
