// SPDX-License-Identifier: Apache-2.0

package app

import (
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress"
)

// A gateway that restarted hears its owners one after another: the backends of
// an owner that has not reported yet stay beside the reported ones.
func TestUnreportedBackendsStayUntilTheirOwnerSpeaks(t *testing.T) {
	a, b := [32]byte{1}, [32]byte{2}
	order := []ingress.Ordered{{Task: "ta", Generation: 5, Owner: a}, {Task: "tb", Generation: 6, Owner: b}}
	ba, bb := ingress.BackendSpec{ID: "a", Task: "ta", Generation: 5}, ingress.BackendSpec{ID: "b", Task: "tb", Generation: 6}
	kept := ingress.Spec{Services: []ingress.Service{{ID: "web", Backends: []ingress.BackendSpec{ba, bb}}}}
	for _, c := range []struct {
		name     string
		ranked   []ingress.BackendSpec
		reported []string
		lost     [32]byte
		want     []string
	}{
		{"nobody spoke", nil, nil, [32]byte{}, []string{"a", "b"}},
		{"only the second spoke", []ingress.BackendSpec{bb}, []string{"tb"}, [32]byte{}, []string{"a", "b"}},
		{"both spoke, one gone", []ingress.BackendSpec{bb}, []string{"ta", "tb"}, [32]byte{}, []string{"b"}},
		{"the silent owner is lost", []ingress.BackendSpec{bb}, []string{"tb"}, a, []string{"b"}},
	} {
		reported := func(of []ingress.Ordered) bool {
			return slices.ContainsFunc(of, func(o ingress.Ordered) bool { return slices.Contains(c.reported, o.Task) })
		}
		var got []string
		for _, row := range withUnreported(c.ranked, "web", order, kept, reported, func(o [32]byte) bool { return o == c.lost }) {
			got = append(got, row.ID)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: serves %v, want %v", c.name, got, c.want)
		}
	}
}
