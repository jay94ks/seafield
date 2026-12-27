// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// One app's failure holds only that app, and it is tried last while its record
// stands; a missing answer or a stale view ends the pass.
func TestOneAppFailureDoesNotHoldTheOthers(t *testing.T) {
	apps := []control.AppView{{Tenant: "a", App: "one", Revision: 1}, {Tenant: "b", App: "two", Revision: 1}}
	var r Runtime
	for name, c := range map[string]struct {
		err  error
		ends bool
	}{
		"refused":    {errors.New("refused"), false},
		"unanswered": {unansweredCall{errors.New("no leader")}, true},
		"stale view": {reportRefusal(state.ConditionFailed, errors.New("stale")), true},
	} {
		var order reportOrder
		var seen []string
		pass := func() (bool, error) {
			seen = nil
			return r.eachApp(context.Background(), &order, apps, func(app control.AppView) (bool, error) {
				seen = append(seen, app.App)
				if app.App == "one" {
					return false, c.err
				}
				return true, nil
			})
		}
		sent, failed := pass()
		want := []string{"one", "two"}
		if c.ends {
			want = want[:1]
		}
		if !sent || failed == nil || !strings.Contains(failed.Error(), "app a/one") || !slices.Equal(seen, want) {
			t.Fatal(name, "first pass", sent, failed, seen)
		}
		if sent, failed = pass(); !sent || failed != nil || !slices.Equal(seen, []string{"two"}) {
			t.Fatal(name, "second pass", sent, failed, seen)
		}
		apps[0].Revision++
		if pass(); seen[0] != "one" {
			t.Fatal(name, "a changed record is tried in its place again", seen)
		}
	}
}
