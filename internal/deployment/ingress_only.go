// SPDX-License-Identifier: Apache-2.0

package deployment

import "bytes"

// OnlyIngressDiffers reports whether next plans every step but its ingress
// exactly as accepted does (goal, dependencies, identity and activation),
// and otherwise the first step that differs. It does not depend on what has
// run yet, so it holds for an accepted plan whose Tasks have not started.
func OnlyIngressDiffers(accepted, next Blueprint) (string, bool) {
	before := map[string]Step{}
	for _, s := range accepted.Steps() {
		if s.Kind != "ingress" {
			before[s.Key] = s
		}
	}
	for _, s := range next.Steps() {
		if s.Kind == "ingress" {
			continue
		}
		o, ok := before[s.Key]
		if !ok || o.Kind != s.Kind || o.Node != s.Node || o.Owner != s.Owner || !bytes.Equal(o.Goal, s.Goal) || !bytes.Equal(goal(o.Dependencies), goal(s.Dependencies)) || !bytes.Equal(goal(o.Identity), goal(s.Identity)) || !bytes.Equal(goal(o.Activation), goal(s.Activation)) {
			return s.Key, false
		}
		delete(before, s.Key)
	}
	for key := range before {
		return key, false
	}
	return "", true
}
