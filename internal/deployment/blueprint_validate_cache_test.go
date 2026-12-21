// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/sha256"
	"slices"
	"testing"
)

func TestValidateBlueprintDecodesACanonicalPlanOnce(t *testing.T) {
	f := makeFixture(t)
	b, err := Compile(smallCompose(t), f.c, contextFor(t, f))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	before := blueprintDecodes.Load()
	for i := 0; i < 500; i++ {
		if err := ValidateBlueprint(raw); err != nil {
			t.Fatal(err)
		}
	}
	// 500 checks of the same bytes cost one decode, however big the plan is.
	if n := blueprintDecodes.Load() - before; n > 1 {
		t.Fatalf("%d decodes for one plan, want at most 1", n)
	}
}

func TestValidateBlueprintNeverCachesARefusal(t *testing.T) {
	bad := []byte(`{"Schema":1}`)
	before := blueprintDecodes.Load()
	for i := 0; i < 3; i++ {
		if ValidateBlueprint(bad) == nil {
			t.Fatal("an invalid plan was accepted")
		}
	}
	if n := blueprintDecodes.Load() - before; n != 3 {
		t.Fatalf("a refusal was cached: %d decodes for 3 checks", n)
	}
}

func TestValidateBlueprintAltersNothingAndIsExact(t *testing.T) {
	f := makeFixture(t)
	b, err := Compile(smallCompose(t), f.c, contextFor(t, f))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := b.Encode()
	if err := ValidateBlueprint(raw); err != nil {
		t.Fatal(err)
	}
	// One changed byte is another digest: it is decoded (and refused) afresh.
	changed := append([]byte(nil), raw...)
	changed[len(changed)/2] ^= 0x20
	before := blueprintDecodes.Load()
	_ = ValidateBlueprint(changed)
	if blueprintDecodes.Load() == before {
		t.Fatal("an altered plan was judged by its original's digest")
	}
}

func TestValidateBlueprintCacheIsBounded(t *testing.T) {
	f := makeFixture(t)
	b, err := Compile(smallCompose(t), f.c, contextFor(t, f))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := b.Encode()
	_ = ValidateBlueprint(raw)
	for i := 0; i < validBlueprintKeep+5; i++ {
		validBlueprints.Lock()
		validBlueprints.seen[[32]byte{1, byte(i), byte(i >> 8)}] = struct{}{}
		validBlueprints.order = append(validBlueprints.order, [32]byte{1, byte(i), byte(i >> 8)})
		validBlueprints.Unlock()
	}
	// Admitting one more valid plan trims to the bound.
	validBlueprints.Lock()
	delete(validBlueprints.seen, sha256.Sum256(raw))
	validBlueprints.order = slices.DeleteFunc(validBlueprints.order, func(d [32]byte) bool { return d == sha256.Sum256(raw) })
	validBlueprints.Unlock()
	if err := ValidateBlueprint(raw); err != nil {
		t.Fatal(err)
	}
	validBlueprints.Lock()
	n := len(validBlueprints.seen)
	validBlueprints.Unlock()
	if n > validBlueprintKeep {
		t.Fatalf("the cache holds %d digests", n)
	}
}
