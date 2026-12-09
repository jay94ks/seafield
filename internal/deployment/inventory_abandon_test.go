// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/schema"
)

// A node cleanup stands for the Gone of a removed server's originals: the
// drained original goes straight to Delete, survives a restore, and never
// mixes with a signed Gone.
func TestInventoryAbandonStandsForGoneOfARemovedServer(t *testing.T) {
	x := newInventoryFixture(t)
	x.all()
	gone := public(x.f.nb)
	x.keep(x.a.Retire(x.a.Revision(), x.f.c, "alice", "down", "submitter", 1, nil, true))
	abandoned := 0
	for _, step := range x.b.ReleaseOrder() {
		if step.Retain {
			if step.Owner == ([32]byte{}) {
				x.keep(x.a.Retained(x.a.Revision(), step.Key, nil))
				continue
			}
			// Retained data stays; the removed owner's receipt it can no longer
			// sign is stood for by the cleanup, and never without one.
			_, err := x.a.Abandon(x.a.Revision(), step.Key, 0)
			deny(t, err)
			x.keep(x.a.Abandon(x.a.Revision(), step.Key, 5))
			i := x.a.claim(step.Key)
			if tg := x.a.d.Retirement.Targets[x.a.target(step.Key)]; !tg.Closed || tg.Retained != nil || tg.Abandoned != 5 || !x.a.d.Claims[i].Retained || x.a.d.Claims[i].RetainProof != nil || x.a.d.Claims[i].Removed {
				t.Fatalf("abandoned retain not recorded: %+v", tg)
			}
			_, err = x.a.Abandon(x.a.Revision(), step.Key, 6)
			deny(t, err)
			continue
		}
		if step.Owner != gone {
			x.remove(step.Key)
			continue
		}
		m, ok := x.a.Removal(step.Key, "drain")
		if !ok {
			t.Fatal("drain missing", step.Key)
		}
		// Not before the drain committed, and never without a cleanup.
		_, err := x.a.Abandon(x.a.Revision(), step.Key, 1)
		deny(t, err)
		x.phase(step.Key, "drain")
		_, err = x.a.Abandon(x.a.Revision(), step.Key, 0)
		deny(t, err)
		x.keep(x.a.Abandon(x.a.Revision(), step.Key, 3))
		// The signed Gone can no longer be mixed in, nor a second cleanup.
		c := x.a.d.Retirement.Targets[x.a.target(step.Key)].Original
		proof := ed25519.Sign(x.f.nb, schema.GoneBytes(x.f.cluster, step.Key, c.Result.Generation, []byte(m.Command.Value)))
		_, err = x.a.Gone(x.a.Revision(), step.Key, proof)
		deny(t, err)
		_, err = x.a.Abandon(x.a.Revision(), step.Key, 4)
		deny(t, err)
		if _, ok := x.a.Removal(step.Key, "proof"); ok {
			t.Fatal("an abandoned original wrote a proof")
		}
		x.phase(step.Key, "delete")
		i := x.a.claim(step.Key)
		if !x.a.d.Claims[i].Removed || x.a.d.Claims[i].Removal == nil || x.a.d.Claims[i].Removal.Abandoned != 3 || len(x.a.d.Claims[i].Removal.Gone) != 0 {
			t.Fatalf("abandoned removal not recorded: %+v", x.a.d.Claims[i].Removal)
		}
		abandoned++
	}
	if abandoned == 0 {
		t.Fatal("fixture has no step owned by the removed server")
	}
	x.keep(x.a.FinishRetirement(x.a.Revision()))
}

// Decode refuses a removal that carries both a cleanup and a signature.
func TestInventoryRemovalRefusesAbandonedAndGoneTogether(t *testing.T) {
	x := newInventoryFixture(t)
	c := Claim{Step: Step{Key: "k", Kind: "task", Owner: public(x.f.nb)}}
	if x.a.validRemoval(c, RemovalProof{ID: "down", Revision: 1, Superseded: true, Abandoned: 1, Gone: make([]byte, ed25519.SignatureSize)}) {
		t.Fatal("abandoned and gone together accepted")
	}
	if !x.a.validRemoval(c, RemovalProof{ID: "down", Revision: 1, Superseded: true, Abandoned: 1}) {
		t.Fatal("abandoned superseded removal refused")
	}
}
