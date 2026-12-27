// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"slices"
	"testing"
)

// The table names every kind, names only kinds, and has no cycle; for the kinds
// of today it gives the order of Kinds, so no digest and no import changes.
func TestTheImportOrderTableNamesEveryKindAndHasNoCycle(t *testing.T) {
	for _, k := range Kinds {
		if _, ok := Needs[k]; !ok {
			t.Errorf("kind %s has no line in Needs", k)
		}
	}
	for k, deps := range Needs {
		if !slices.Contains(Kinds, k) {
			t.Errorf("Needs names %s, which is not a kind", k)
		}
		for _, d := range deps {
			if !slices.Contains(Kinds, d) {
				t.Errorf("%s needs %s, which is not a kind", k, d)
			}
			if d == k {
				t.Errorf("%s needs itself", k)
			}
		}
	}
	order, ok := orderKinds(Kinds, Needs)
	if !ok {
		t.Fatal("the table has a cycle")
	}
	// Today only LastKind, which kinds appended after it pass, leaves its
	// place.
	want := append(slices.DeleteFunc(slices.Clone(Kinds), func(k string) bool { return k == LastKind }), LastKind)
	if !slices.Equal(order, want) {
		t.Fatalf("the order of today's kinds changed:\n%v\n%v", order, want)
	}
	for i, k := range order {
		for _, d := range Needs[k] {
			if slices.Index(order, d) >= i {
				t.Errorf("%s comes before %s, which it needs", k, d)
			}
		}
	}
}

// A kind appended after the others that is needed first is adopted first; one
// that needs a later kind is adopted after it; a cycle or an unknown kind is
// reported.
func TestAKindAppendedLaterCanBeAdoptedEarlier(t *testing.T) {
	kinds := []string{"a", "b", "c", "late"}
	order, ok := orderKinds(kinds, map[string][]string{"a": {}, "b": {"late"}, "c": {"b"}, "late": {}})
	if !ok || !slices.Equal(order, []string{"a", "late", "b", "c"}) {
		t.Fatalf("%v %v", order, ok)
	}
	if _, ok = orderKinds(kinds, map[string][]string{"a": {"b"}, "b": {"a"}}); ok {
		t.Fatal("a cycle was accepted")
	}
	if _, ok = orderKinds(kinds, map[string][]string{"a": {"nowhere"}}); ok {
		t.Fatal("an unknown kind was accepted")
	}
}

// access-settings is last whatever is appended; and holding any kind back (a
// kind appended later that it needs) keeps every kind after the ones it names.
func TestAccessSettingsIsLastAndHoldingAKindBackKeepsTheTable(t *testing.T) {
	kinds := append(slices.Clone(Kinds), "appended")
	needs := map[string][]string{"appended": {}}
	for k, v := range Needs {
		needs[k] = v
	}
	order, ok := orderKinds(kinds, needs)
	if !ok || order[len(order)-1] != LastKind {
		t.Fatalf("access-settings is not last: %v %v", order, ok)
	}
	for _, held := range Kinds {
		kinds := append(slices.Clone(Kinds), "late")
		needs := map[string][]string{"late": {}}
		for k, v := range Needs {
			needs[k] = slices.Clone(v)
		}
		needs[held] = append(needs[held], "late")
		order, ok := orderKinds(kinds, needs)
		if !ok {
			t.Fatalf("holding %s back: no order", held)
		}
		at := func(k string) int { return slices.Index(order, k) }
		if at("late") > at(held) {
			t.Errorf("holding %s back: late comes after it", held)
		}
		for k, deps := range needs {
			for _, d := range deps {
				if at(k) < at(d) {
					t.Errorf("holding %s back: %s comes before %s, which it needs", held, k, d)
				}
			}
		}
		if order[len(order)-1] != LastKind && held != LastKind {
			t.Errorf("holding %s back: access-settings is not last: %v", held, order)
		}
	}
}
