// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/sha256"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/storage/memory"
	"gopkg.in/yaml.v3"

	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// movedTag redeploys dependentApp's app with side named by a tag that moved
// since the running container was made, and resolves it.
type movedTag struct {
	replan bool
	begin  func(*PlanningContext)
	again  func(*PlanningContext)
}

func (m movedTag) deploy(t *testing.T) *inventoryFixture {
	t.Helper()
	features := func(ctx *PlanningContext) {
		ctx.Features[FeatureTagReplan] = true
		ctx.Features[FeatureSurgeReplan] = m.replan
		if m.begin != nil {
			m.begin(ctx)
		}
	}
	app := dependentApp{on: true, split: true, context: features}
	app.change = func(*Compose) {}
	app.setup = func(f *fixture, input *Compose, ctx *PlanningContext) {
		s := input.Services["side"]
		s.Image = phpTag
		input.Services["side"] = s
		f.tags = []ImageResolution{{Ref: phpTag, Digest: phpRunning}}
		f.running = map[string]string{ResourceKey("task", "tenant", "php-mysql", "side"): phpRunning}
	}
	x := app.redeploy(t)
	original := x.b
	begun := original.Digest()
	if !x.e.TagHeld() {
		t.Fatal("deploy not held for its tags")
	}
	ctx := x.ctx
	if m.again != nil {
		m.again(&ctx)
	}
	n, next, err := x.a.ResolveDeployImages(x.f.c, ctx, []ImageResolution{{Ref: phpTag, Digest: phpMoved}})
	if err != nil || next != nil {
		t.Fatal("moved tag not planned again", err)
	}
	x.keep(n, nil)
	x.e, _ = x.a.Execution()
	x.original, x.b = original, x.e.Blueprint()
	moves := x.e.TagMoves()
	if len(moves) != 1 || moves[0].To != phpMoved || moves[0].Refused != "" {
		t.Fatalf("moves %+v", moves)
	}
	// It stays the deploy it began as.
	summary, _ := x.a.Operation("rolling")
	if x.e.PlanID() != begun || summary.Plan != begun || (x.e.Blueprint().Digest() != begun) != (x.e.d.Begun != [32]byte{}) {
		t.Fatal("not the deploy it began as")
	}
	// A report made for a step of the held plan can't stand for the step
	// planned again: its command is another.
	if begun != x.b.Digest() {
		key := ResourceKey("task", "tenant", "php-mysql", "side")
		index := x.e.index(key)
		held, ok := goalCommandDigest(original, key)
		now, ok2 := goalCommandDigest(x.b, key)
		if index < 0 || !ok || !ok2 || held == now {
			t.Fatal("the moved Task's command did not change")
		}
	}
	return x
}

func replacedKeys(x *inventoryFixture) []string {
	var out []string
	for _, key := range x.e.Blueprint().d.Replaced {
		out = append(out, key[strings.LastIndex(key, "/")+1:])
	}
	slices.Sort(out)
	return out
}

// A service whose tag moved is replaced side by side, with the unchanged
// services that depend on it.
func TestSurgeReplanMovedTag(t *testing.T) {
	without := movedTag{}.deploy(t)
	if surging(t, without, "side") {
		t.Fatal("without the feature it stops first", without.e.d.Replacement.Plan.Waves)
	}
	with := movedTag{replan: true}.deploy(t)
	if !surging(t, with, "side", "dep", "top") || !slices.Equal(replacedKeys(with), []string{"side"}) {
		t.Fatal("does not surge", replacedKeys(with), with.e.d.Replacement.Plan.Waves)
	}
	runRollout(t, with)
	// The same begin sent again is the same deploy.
	if again, err := with.a.BeginDeploy(with.a.Revision(), with.f.c, with.ctx, with.original, "rolling", "submitter", 1, false); err != nil || again.Revision() != with.a.Revision() {
		t.Fatal("the begin sent again is not the same operation", err)
	}
}

// With the network full by the time the tag resolves, or full from the start,
// the moved service is stopped first as before: the deploy goes on.
func TestSurgeReplanAddressesExhausted(t *testing.T) {
	var prefix netip.Prefix
	for _, step := range (movedTag{}).deploy(t).b.Steps() {
		var service ComposeService
		if step.Kind == "task" && strings.HasSuffix(step.Key, "/side") && json.Unmarshal(step.Goal, &service) == nil {
			prefix = netip.PrefixFrom(netip.MustParseAddr(service.Networks["app"].IPv4), 24).Masked()
		}
	}
	for name, m := range map[string]movedTag{
		"filled after begin": {replan: true, again: leaveFree(prefix, 0)},
		"full at begin":      {replan: true, begin: leaveFree(prefix, 0), again: leaveFree(prefix, 0)},
	} {
		x := m.deploy(t)
		if surging(t, x, "side") || len(replacedKeys(x)) != 0 {
			t.Fatal(name, x.e.d.Replacement.Plan.Waves)
		}
		runRollout(t, x)
	}
}

// A service whose goal is unchanged but whose binding holds other needs than
// the plan's surges too, with what depends on it.
func TestSurgeReplanBindingNeeds(t *testing.T) {
	app := dependentApp{on: true, split: true}
	app.change = func(*Compose) {}
	app.context = func(ctx *PlanningContext) { ctx.Features[FeatureSurgeReplan] = true }
	x := app.redeploy(t)
	side := ResourceKey("task", "tenant", "php-mysql", "side")
	bound := x.a.WithBoundNeeds(func(task string) (Needs, bool) {
		service, _ := ResourceIDFromKey("task", "tenant", "php-mysql", task)
		n, err := x.b.inputMetadata(service, [32]byte{1})
		if err != nil {
			t.Fatal(err)
		}
		n.Consumer, n.Generation = "consumer/"+task, 7
		if task == side {
			n.RegistrySources = append(n.RegistrySources, Source{Realm: "tenant", Object: "registry-login"})
		}
		return n, true
	})
	plan, err := bound.SurgeReplaced(x.b, x.ctx, func(ctx PlanningContext) (Blueprint, error) {
		return CompileApp(x.input, x.f.c, ctx)
	})
	if err != nil || !slices.Equal(plan.d.Replaced, []string{side}) || !plan.SurgeDependents() {
		t.Fatal("not planned side by side", err, plan.d.Replaced)
	}
	// The stored plan is current as it is.
	ctx := x.ctx
	if err := plan.ValidateCurrent(x.f.c, ctx); err != nil {
		t.Fatal("plan not reproducible", err)
	}
	ctx.Features[FeatureSurgeReplan] = false
	if plan.ValidateCurrent(x.f.c, ctx) == nil {
		t.Fatal("taken without the feature")
	}
}

// goalCommandDigest is the digest of the goal a plan has for key.
func goalCommandDigest(b Blueprint, key string) ([32]byte, bool) {
	for _, step := range b.d.Steps {
		if step.Key == key {
			return sha256.Sum256(step.Goal), true
		}
	}
	return [32]byte{}, false
}

// A deploy planned again stays the deploy it began as across a restore of its
// stored records, and a later move of its app's volume, as a node drain also
// asks for, is planned anew: it names no replaced Task of its own.
func TestSurgeReplanRestoredThenVolumeMoved(t *testing.T) {
	x := movedTag{replan: true}.deploy(t)
	raw, err := x.a.Encode()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := DecodeInventory(raw)
	if err != nil {
		t.Fatal(err)
	}
	x.a = restored
	x.e, _ = restored.Execution()
	if x.e.PlanID() != x.original.Digest() || x.e.Blueprint().Digest() != x.b.Digest() || !slices.Equal(replacedKeys(x), []string{"side"}) {
		t.Fatal("restored as another deploy", replacedKeys(x))
	}
	runRollout(t, x)
	if x.e.PlanID() != x.original.Digest() {
		t.Fatal("finished as another deploy")
	}

	v := x.f.v["tenant/php-mysql/mysql-data"]
	owner, revision := v.Owner()
	to, key := srvA, public(x.f.na)
	if owner.Node == srvA {
		t.Fatal("the fixture's volume is on the move's target already")
	}
	move := VolumeMovePlacement{Scope: v.Scope(), Source: owner, SourceOwnerRevision: revision, Target: volumes.Owner{Node: to, Key: key, Native: "target-native"}}
	input := x.input
	db := input.Services["db"]
	db.Sfc.Node = to
	for alias, attachment := range db.Networks {
		attachment.IPv4 = ""
		db.Networks[alias] = attachment
	}
	input.Services["db"] = db
	volume := input.Volumes["mysql-data"]
	volume.Sfc.Node = to
	input.Volumes["mysql-data"] = volume
	preview, err := CompileAppVolumeMove(input, x.f.c, x.ctx, move)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.d.Replaced) != 0 {
		t.Fatal("a move carried the replaced Tasks over", preview.d.Replaced)
	}
	if err = preview.ValidateVolumeMove(x.f.c, x.ctx, move); err != nil {
		t.Fatal(err)
	}
}

// An app with a CD policy deployed with a Task replaced for its binding needs
// is accepted as its delivery's running selection, finishes, and the next
// commit is planned from the source alone.
func TestSurgeReplanBindingNeedsUnderDelivery(t *testing.T) {
	side := ResourceKey("task", "tenant", "php-mysql", "side")
	app := dependentApp{on: true, split: true}
	app.change = func(*Compose) {}
	var source []byte
	app.setup = func(f *fixture, input *Compose, ctx *PlanningContext) {
		declared, err := ParseCompose(deliveryBody(t, "manual"))
		if err != nil || declared.Sfc.Delivery == nil {
			t.Fatal("no delivery policy", err)
		}
		input.Sfc.Delivery = declared.Sfc.Delivery
		ctx.Features["git-cd"] = true
	}
	app.context = func(ctx *PlanningContext) {
		ctx.Features[FeatureSurgeReplan] = true
		ctx.Replaced = map[string]bool{side: true}
	}
	x := app.redeploy(t)
	if !surging(t, x, "side", "dep", "top") || !slices.Equal(replacedKeys(x), []string{"side"}) {
		t.Fatal("does not surge", replacedKeys(x))
	}
	d, err := NewAcceptedDelivery(x.b, x.a, x.f.c)
	if err != nil {
		t.Fatal("not accepted", err)
	}
	runRollout(t, x)
	d, err = d.FollowInventory(d.Revision(), x.a)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if d, err = DecodeDelivery(raw); err != nil {
		t.Fatal(err)
	}
	if d.d.LastSuccess == nil {
		t.Fatal("the replacement is not the delivery's last success")
	}
	source, err = yaml.Marshal(x.input)
	if err != nil {
		t.Fatal(err)
	}
	fs := memfs.New()
	repo, err := git.Init(memory.NewStorage(), fs)
	if err != nil {
		t.Fatal(err)
	}
	ctx := x.ctx
	ctx.Replaced = nil
	next := &deliveryFixture{x.executionFixture, d, ctx, repo, fs, source, 0}
	next.receive(source)
	candidate := next.d.d.Candidate
	if candidate == nil || candidate.Artifact.Kind != "git" || len(candidate.Plan.Replaced) != 0 {
		t.Fatalf("next commit: %+v", candidate)
	}
	next.approve()
}
