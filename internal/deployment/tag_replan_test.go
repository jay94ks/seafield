// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
)

const phpTag = "docker.io/library/php:8.3-fpm"

var (
	phpRunning = "docker.io/library/php@sha256:" + strings.Repeat("c", 64)
	phpMoved   = "docker.io/library/php@sha256:" + strings.Repeat("d", 64)
)

func tagCompose(t *testing.T) Compose {
	t.Helper()
	raw := strings.ReplaceAll(composeFixture, "DIGEST", strings.Repeat("a", 64))
	raw = strings.Replace(raw, "docker.io/library/php@sha256:"+strings.Repeat("a", 64), "php:8.3-fpm", 1)
	c, err := ParseCompose([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// tagFixture is a finished deploy of tagCompose whose web container was
// made from phpRunning and whose owner reported it.
func tagFixture(t *testing.T) (*inventoryFixture, string) {
	t.Helper()
	return tagFixtureOf(t, tagCompose(t), "web", phpTag, phpRunning)
}

// tagFixtureOf is a finished deploy of c whose service names tag and runs
// running, as its owner reported.
func tagFixtureOf(t *testing.T, c Compose, service, tag, running string) (*inventoryFixture, string) {
	t.Helper()
	f := makeFixture(t)
	ctx := contextFor(t, f)
	b, err := Compile(c, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := state.New("submitter")
	if err != nil {
		t.Fatal(err)
	}
	x := inventoryFor(t, &executionFixture{f, b, Execution{}, shared, 100}, ctx)
	x.save(x.e.ResolveImages(x.e.Revision(), []ImageResolution{{Ref: tag, Digest: running}}))
	x.all()
	key := ResourceKey("task", "tenant", "php-mysql", service)
	o := x.observation(key, true, false)
	o.TaskFact = &containerops.TaskFact{State: "running", ImageDigest: running}
	x.save(x.e.Observe(x.e.Revision(), signCompletion(x.executionFixture, o), x.now))
	x.sync()
	if at := x.a.claim(key); at < 0 || x.a.runningDigest(stepMap(x.b)[key]) != running {
		t.Fatal("claim has no running digest", key)
	}
	return x, key
}

func (x *inventoryFixture) redeploy(replan bool) {
	x.f.t.Helper()
	b, ctx := x.current(tagCompose(x.f.t))
	ctx.Features[FeatureTaskSurge] = true
	if replan {
		ctx.Features[FeatureTagReplan] = true
	}
	x.keep(x.a.BeginDeploy(x.a.Revision(), x.f.c, ctx, b, "redeploy", "submitter", 1, false))
	x.e, _ = x.a.Execution()
}

func (x *inventoryFixture) resolve(digest string) (*Execution, error) {
	x.f.t.Helper()
	_, ctx := x.current(tagCompose(x.f.t))
	ctx.Features[FeatureTaskSurge] = true
	n, next, err := x.a.ResolveDeployImages(x.f.c, ctx, []ImageResolution{{Ref: phpTag, Digest: digest}})
	if err != nil || next != nil {
		return next, err
	}
	x.keep(n, nil)
	x.e, _ = x.a.Execution()
	return nil, nil
}

// The same app.yaml deployed again after its tag moved re-creates the
// service: the deploy holds every step until the tag is resolved, then
// plans the moved Task as a replacement.
func TestRedeployReplacesTheTaskWhoseTagMoved(t *testing.T) {
	x, web := tagFixture(t)
	x.redeploy(true)
	if !x.e.TagHeld() {
		t.Fatal("deploy not held for its tags")
	}
	for i := range x.e.d.Stages {
		if x.e.imagesReady(i) {
			t.Fatal("a step may start before the tags are resolved", x.e.d.Stages[i].Key)
		}
	}
	next, err := x.resolve(phpMoved)
	if err != nil || next != nil {
		t.Fatal("moved tag not planned again", err)
	}
	moves := x.e.TagMoves()
	if len(moves) != 1 || moves[0].Key != web || moves[0].From != phpRunning || moves[0].To != phpMoved || moves[0].Refused != "" {
		t.Fatalf("moves %+v", moves)
	}
	if p, replacing := x.e.Replacement(); !replacing || p.Waves != 1 || p.Node != srvA {
		t.Fatalf("moved Task is not replaced %v %+v", replacing, p)
	}
	if x.e.TagHeld() || x.e.ImagesPending() || x.e.ActiveOperation() != "redeploy" {
		t.Fatal("re-planned deploy state")
	}
	if r, ok := x.e.Image(phpTag); !ok || r.Digest != phpMoved {
		t.Fatal("re-planned deploy lost its resolution")
	}
	if n := len(x.a.d.History); n != 1 || x.a.d.History[0].ID != "operation" {
		t.Fatalf("history %+v", x.a.d.History)
	}
}

// A tag that still names the running digest keeps the plan made at Begin.
func TestRedeployKeepsTheTaskWhoseTagDidNotMove(t *testing.T) {
	x, _ := tagFixture(t)
	x.redeploy(true)
	next, err := x.resolve(phpRunning)
	if err != nil || next == nil {
		t.Fatal("unmoved tag planned again", err)
	}
	if next.TagHeld() || len(next.TagMoves()) != 0 || next.d.TagHold != nil {
		t.Fatal("resolution kept the hold")
	}
	if _, replacing := next.Replacement(); replacing {
		t.Fatal("kept Task replaced")
	}
	x.e = *next
	x.sync()
}

// An entry without the feature, and a resolution that failed, keep the
// running container (#1380).
func TestRedeployWithoutTheFeatureOrResolutionKeepsTheTask(t *testing.T) {
	x, _ := tagFixture(t)
	x.redeploy(false)
	if x.e.TagHeld() {
		t.Fatal("held without the feature")
	}
	y, _ := tagFixture(t)
	y.redeploy(true)
	_, ctx := y.current(tagCompose(t))
	_, next, err := y.a.ResolveDeployImages(y.f.c, ctx, []ImageResolution{{Ref: phpTag, Code: "UNREACHABLE"}})
	if err != nil || next == nil || len(next.TagMoves()) != 0 {
		t.Fatal("failed resolution planned again", err)
	}
}

// A deploy that changes one Task while another keeps a tag that did not move
// still replaces the changed Task in the waves Begin planned. Without them
// its command would write over the running generation.
func TestRedeployWithAnUnmovedTagKeepsTheReplacementWaves(t *testing.T) {
	for _, tc := range []struct {
		name    string
		feature bool
	}{{"named", true}, {"entries before the feature", false}} {
		t.Run(tc.name, func(t *testing.T) {
			tag, running := dbTag, dbRunning
			raw := strings.ReplaceAll(composeFixture, "DIGEST", strings.Repeat("a", 64))
			raw = strings.Replace(raw, "docker.io/library/mysql@sha256:"+strings.Repeat("a", 64), tag, 1)
			c, err := ParseCompose([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			x, _ := tagFixtureOf(t, c, "db", tag, running)
			// db keeps its tag; only web's environment changes.
			c.Services["web"].Environment["MODE"] = "edited"
			b, ctx := x.current(c)
			ctx.Features[FeatureTaskSurge] = true
			ctx.Features[FeatureTagReplan] = true
			begun, err := x.a.begin(x.a.Revision(), x.f.c, ctx, b, "edit", "submitter", 1, false, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			first, _ := begun.Execution()
			want, planned := first.Replacement()
			x.keep(x.a.BeginDeploy(x.a.Revision(), x.f.c, ctx, b, "edit", "submitter", 1, false))
			x.e, _ = x.a.Execution()
			if !planned || !x.e.TagHeld() {
				t.Fatal("the edit must be planned in waves and held", planned, x.e.TagHeld())
			}
			ctx.Features[FeatureTagHoldPlan] = tc.feature
			n, next, err := x.a.ResolveDeployImages(x.f.c, ctx, []ImageResolution{{Ref: tag, Digest: running}})
			if err != nil {
				t.Fatal(err)
			}
			if !tc.feature {
				if next == nil {
					t.Fatal("an old entry must keep its verdict")
				}
				if _, replacing := next.Replacement(); replacing {
					t.Fatal("an old entry must keep its verdict")
				}
				return
			}
			if next != nil {
				t.Fatal("the held deploy went on without its waves")
			}
			x.keep(n, nil)
			x.e, _ = x.a.Execution()
			got, replacing := x.e.Replacement()
			if !replacing || got.Waves != want.Waves || got.Node != want.Node || x.e.TagHeld() || x.e.ImagesPending() || len(x.e.TagMoves()) != 0 {
				t.Fatalf("waves %v %+v, want %+v", replacing, got, want)
			}
		})
	}
}
