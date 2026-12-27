// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// A file rule's answer takes no turn of the address's rotation, and a rule
// for a turned-off address can send to an app.
func TestFileRulesLeaveRotationAndAnswerWhenOff(t *testing.T) {
	g := newTreeRig(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/boom":
			w.WriteHeader(500)
		case r.URL.Path != "/health":
			io.WriteString(w, "ok "+r.URL.Path)
		}
	})
	target := tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-b", Service: "web", Port: 8080}
	entries := []tree.Entry{{ID: "e-1", Target: target}, {ID: "e-2", Target: target}, {ID: "e-3", Target: target}}
	host := "a.test:" + g.port
	slot := tree.SlotValue{Kind: tree.SlotBalance, Entries: entries}
	off := slot
	off.Off = true
	tr := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, host+"/", slot),
		treeOp(t, tree.OpSlotAdd, host+"/off", off),
	)
	var on, turned string
	for id, s := range tr.Slots {
		if s.Off {
			turned = id
		} else {
			on = id
		}
	}
	g.m.SetFileRules(map[AppSlot][]FileRule{
		{Tenant: "team", App: "app-b", Slot: on}:     {{Match: []string{"5xx"}, Target: &target}},
		{Tenant: "team", App: "app-b", Slot: turned}: {{Match: []string{"disabled"}, Target: &target}},
	})
	g.m.SetTree(2, tr, treeTestResolver)
	g.m.OpenTree()
	for range 4 {
		if code, _, _ := g.get("a.test", "/boom", ""); code != 500 {
			t.Fatal("failed request", code)
		}
	}
	if turns := g.m.tree.Load().next[on].Load(); turns != 4 {
		t.Fatal("rotation turns of 4 requests:", turns)
	}
	if code, body, _ := g.get("a.test", "/off", ""); code != 200 || body != "ok /off" {
		t.Fatal("rule of a turned-off address:", code, body)
	}
}

// A rule of an address that is held or off sends to its target for as long as
// the answer takes, and a target of a request the app already had gets no
// body.
func TestFileRuleTargetsAnswerHeldAndOffAddresses(t *testing.T) {
	g := newTreeRig(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		body, _ := io.ReadAll(r.Body)
		switch {
		case len(body) != 0:
			w.WriteHeader(500)
		case r.Method == http.MethodPost:
			fmt.Fprintf(w, "post %d", r.ContentLength)
		default:
			io.WriteString(w, "a")
			w.(http.Flusher).Flush()
			time.Sleep(1500 * time.Millisecond)
			io.WriteString(w, "b")
		}
	})
	target := tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-b", Service: "web", Port: 8080}
	entries := []tree.Entry{{ID: "e-1", Target: target}}
	host := "a.test:" + g.port
	on := tree.SlotValue{Kind: tree.SlotBalance, Entries: entries}
	off := on
	off.Off = true
	tr := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, host+"/", on),
		treeOp(t, tree.OpSlotAdd, host+"/held", on),
		treeOp(t, tree.OpSlotAdd, host+"/off", off),
	)
	rules := map[AppSlot][]FileRule{}
	var held string
	for id, s := range tr.Slots {
		rules[AppSlot{Tenant: "team", App: "app-b", Slot: id}] = []FileRule{{Match: []string{"disabled", "5xx"}, Target: &target}}
		if s.Address.Path == "/held" {
			held = id
		}
	}
	g.m.SetFileRules(rules)
	g.m.SetTree(2, tr, treeTestResolver)
	g.m.OpenTree()
	if err := g.m.HoldSlot(SlotHold{Slot: held, Until: uint64(time.Now().Unix()) + 60, By: "test"}); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	send := func(method, path, body string) string {
		req, _ := http.NewRequestWithContext(g.ctx, method, "http://"+g.address.String()+path, strings.NewReader(body))
		req.Host = "a.test"
		response, err := client.Do(req)
		if err != nil {
			return err.Error()
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		if err != nil {
			return err.Error()
		}
		return fmt.Sprint(response.StatusCode, " ", string(raw))
	}
	for _, path := range []string{"/held", "/off"} {
		if got := send("GET", path, ""); got != "200 ab" {
			t.Fatal(path, got)
		}
	}
	// Held or off, such a request stays; an address that is on again moves it.
	turned := g.m.turnedFileStandIn(held, nil, true)
	if got := turned(); got != routeStays {
		t.Fatal("while held:", got)
	}
	if err := g.m.ResumeSlot(held, ""); err != nil {
		t.Fatal(err)
	}
	if got := turned(); got != routeMoved {
		t.Fatal("after the hold:", got)
	}
	if got := send("POST", "/", "abc"); got != "200 post 0" {
		t.Fatal("after the app had the body:", got)
	}
}
