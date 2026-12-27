// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// ?sections reads only what it names, with the values of the whole summary,
// and costs no more sfcd calls than pinned here.
func TestHomeSections(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	var calls atomic.Int32
	f.srv.readDone = func(_ string, n int) { calls.Store(int32(n)) }
	get := func(uri string) map[string]any {
		code, out := f.do("GET", uri, nil)
		if code != 200 {
			t.Fatal(uri, code, out)
		}
		return out
	}
	whole := get("/api/v1/home")
	all := calls.Load()
	if _, ok := whole["sections"]; ok {
		t.Fatal("a tab that asks for everything gets no sections list")
	}
	cluster := whole["cluster"].(map[string]any)

	for _, c := range []struct {
		sections string
		cluster  []string
		bound    int32
	}{
		{"nodes", []string{"nodes", "resources"}, 6},
		{"consensus", []string{"consensus"}, 2},
		{"ingress", []string{"ingress"}, 8},
		{"certificates", []string{"certificates"}, 2},
		{"vps", []string{"vps"}, 2},
		{"alarms", nil, 1},
		{"tenants", nil, 17},
	} {
		out := get("/api/v1/home?sections=" + c.sections)
		if n := calls.Load(); n > c.bound || n >= all {
			t.Errorf("%s: %d sfcd calls (whole %d), bound %d", c.sections, n, all, c.bound)
		}
		if got := out["sections"].([]any); len(got) != 1 || got[0] != c.sections {
			t.Fatal(c.sections, got)
		}
		part := out["cluster"].(map[string]any)
		for name, v := range part {
			if name == "admin" || v == nil {
				continue
			}
			found := false
			for _, want := range c.cluster {
				found = found || want == name
			}
			if !found {
				t.Error(c.sections, "also answered", name)
			}
		}
		for _, name := range c.cluster {
			if !reflect.DeepEqual(part[name], cluster[name]) {
				t.Error(c.sections, name, part[name], cluster[name])
			}
		}
		if c.sections == "tenants" && !reflect.DeepEqual(out["tenants"], whole["tenants"]) {
			t.Error("tenants", out["tenants"], whole["tenants"])
		}
	}

	cards := whole["tenants"].([]any)
	one := cards[0].(map[string]any)["id"].(string)
	got := get("/api/v1/home?sections=tenants&tenant=" + one)["tenants"].([]any)
	if len(got) != 1 || !reflect.DeepEqual(got[0], cards[0]) {
		t.Fatal(one, got)
	}
	if got := get("/api/v1/home?sections=tenants&tenant=no-such")["tenants"].([]any); len(got) != 0 {
		t.Fatal("a tenant that is not mine", got)
	}
}

// A section that does not answer in time is empty with its own line; the
// rest of the summary still comes.
func TestHomeSectionTimeLimit(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	f.srv.homeWait = time.Nanosecond
	code, out := f.do("GET", "/api/v1/home", nil)
	if code != 200 || out["alarms"] == nil {
		t.Fatal(code, out)
	}
	if errs, _ := out["errors"].([]any); len(errs) == 0 {
		t.Fatal("no section said why it is empty", out)
	}
}

func TestHomeReadsAtMostFourSectionsAtOnce(t *testing.T) {
	f, _ := newFakeFixture(t)
	var mu sync.Mutex
	running, most := 0, 0
	release := make(chan struct{})
	var jobs []homeJob
	for _, section := range homeSections {
		jobs = append(jobs, homeJob{section, func(context.Context) (func(*homeView) error, error) {
			mu.Lock()
			running++
			most = max(most, running)
			mu.Unlock()
			<-release
			mu.Lock()
			running--
			mu.Unlock()
			return func(*homeView) error { return nil }, nil
		}})
	}
	done := make(chan error)
	go func() { done <- f.srv.runHomeJobs(context.Background(), &homeView{}, jobs, time.Second) }()
	for range jobs {
		release <- struct{}{}
	}
	if err := <-done; err != nil || most > homeAtOnce {
		t.Fatal(err, most)
	}
}

// With every sfcd call hanging, the answer still goes out at the read's end
// time, each section with its line.
func TestHomeAnswersByItsEndTime(t *testing.T) {
	f, fake := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	f.srv.homeWait = 200 * time.Millisecond
	fake.Hang(true)
	started := time.Now()
	code, out := f.do("GET", "/api/v1/home", nil)
	if took := time.Since(started); code != 200 || took > 2*time.Second {
		t.Fatal(code, took, out)
	}
	seen := errorSections(out["errors"])
	for _, want := range []string{"tenants", "cluster.nodes", "cluster.consensus", "cluster.ingress", "cluster.certificates", "cluster.vps", "previousLogin"} {
		if seen[want] != 1 {
			t.Error(want, "lines:", seen[want], seen)
		}
	}

	// The end time is shared: five hung cards do not add to it.
	ctx, cancel := context.WithTimeout(context.Background(), f.srv.homeWait)
	defer cancel()
	conn, err := fake.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var cards []sfc.TenantView
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		cards = append(cards, sfc.TenantView{ID: id})
	}
	var h homeView
	started = time.Now()
	if err := f.srv.runHomeJobs(ctx, &h, []homeJob{f.srv.homeTenantsJob(conn, cards)}, f.srv.homeWait); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took > 2*time.Second || len(h.Tenants) != 5 {
		t.Fatal(took, h.Tenants)
	}
}

func errorSections(v any) map[string]int {
	seen := map[string]int{}
	list, _ := v.([]any)
	for _, x := range list {
		seen[x.(map[string]any)["section"].(string)]++
	}
	return seen
}

// The nodes of a non-administrator are their tenants': without the list the
// tile is left empty and says so, not counted over none.
func TestHomeNodesWithoutTheTenantList(t *testing.T) {
	f, fake := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	fake.FailNext("tenants", sfc.CodeUnavailable)
	code, out := f.do("GET", "/api/v1/home?sections=nodes", nil)
	cluster, _ := out["cluster"].(map[string]any)
	if code != 200 || cluster["admin"] != false || cluster["nodes"] != nil {
		t.Fatal(code, out)
	}
	if seen := errorSections(out["errors"]); seen["cluster.nodes"] != 1 || len(seen) != 1 {
		t.Fatal(seen)
	}
}
