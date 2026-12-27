// SPDX-License-Identifier: Apache-2.0

package deployment

import "github.com/jay94ks/seafield/internal/cluster/state"

// AppliedResult is the result of a command as the object it wrote records it:
// the object holds the command's value (or, for a delete, is gone) at a
// revision past the one the command was made against. It reports false
// otherwise, which says nothing about why.
func AppliedResult(shared state.State, c state.Command) (state.Result, bool) {
	o := shared.Object(c.Key)
	if o.Present == c.Delete || !c.Delete && o.Value != c.Value || o.Revision <= c.Expected {
		return state.Result{}, false
	}
	return state.Result{Code: state.Applied, Index: o.Revision, Revision: o.Revision, Generation: o.Generation}, true
}
