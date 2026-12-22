// SPDX-License-Identifier: Apache-2.0

package deployment

import "testing"

// A claim names the action that minted its generation: the intent's ActionID,
// copied through the planning context; a Noop re-sync keeps the old one; an
// execution no user began still names a derived action that differs.
func TestClaimsNameTheActionThatMintedTheGeneration(t *testing.T) {
	deploy := ActionID{1}
	redo := ActionID{2}
	x := runFixture(t)
	ctx := contextFor(t, x.f)
	ctx.Action = deploy
	y := inventoryFor(t, x, ctx)
	if e, _ := y.a.Execution(); e.d.Action == nil || *e.d.Action != deploy {
		t.Fatal("the execution did not copy the intent's action")
	}
	y.all()
	claims := y.a.Claims()
	if len(claims) == 0 {
		t.Fatal("no claims")
	}
	for _, c := range claims {
		if c.Action == nil || *c.Action != deploy {
			t.Fatalf("claim %s: action %v, want the deploy's", c.Step.Key, c.Action)
		}
	}

	// The same plan again, another action: every step is a Noop, no generation
	// is minted, so no claim changes hands.
	b, again := y.current(smallCompose(t))
	again.Action = redo
	y.keep(y.a.Begin(y.a.Revision(), y.f.c, again, b, "redo", "submitter", 1, false))
	y.b = b
	y.e, _ = y.a.Execution()
	y.all()
	for _, c := range y.a.Claims() {
		if c.Action == nil || *c.Action != deploy {
			t.Fatalf("a Noop replaced claim %s's action with %v", c.Step.Key, c.Action)
		}
	}

	// An execution nobody's intent began (a node drain) still gets an action,
	// derived from its submitter and operation, and it is not the deploy's.
	drain := again
	drain.Action = ActionID{}
	e, err := NewExecution(y.b, y.f.c, drain, "drain-1", "node-key", 1)
	if err != nil {
		t.Fatal(err)
	}
	if e.d.Action == nil || *e.d.Action == (ActionID{}) || *e.d.Action == deploy || *e.d.Action == redo {
		t.Fatalf("a system execution's action: %v", e.d.Action)
	}
	other, _ := NewExecution(y.b, y.f.c, drain, "drain-2", "node-key", 1)
	if *other.d.Action == *e.d.Action {
		t.Fatal("two operations share a derived action")
	}
}

// The stored forms round trip with the action, and a record without one (any
// claim written before this) decodes as no action.
func TestActionSurvivesTheInventoryCodec(t *testing.T) {
	x := runFixture(t)
	ctx := contextFor(t, x.f)
	ctx.Action = ActionID{9}
	y := inventoryFor(t, x, ctx)
	y.all() // keep() round-trips through Encode/Decode at every step
	for _, c := range y.a.Claims() {
		if c.Action == nil || *c.Action != (ActionID{9}) {
			t.Fatal("the action was lost across the codec", c.Step.Key)
		}
	}
}
