// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// eachApp runs one for the apps until one of them sends a report (sent). The
// failure of one app is returned with those of the others and does not stop
// them; an app that failed is tried after the others until its record changes.
// A missing answer or a stale view ends the pass, since every further app
// would meet the same, and counts as sent: nothing more is done with the view.
func (r *Runtime) eachApp(ctx context.Context, order *reportOrder, apps []control.AppView, one func(control.AppView) (bool, error)) (sent bool, failed error) {
	id := func(i int) (string, string) {
		return apps[i].Tenant + "/" + apps[i].App, fmt.Sprint(apps[i].Revision)
	}
	for _, i := range order.order(len(apps), id) {
		key, mark := id(i)
		reported, err := one(apps[i])
		if reported || err != nil {
			order.sent(key, mark, err)
		}
		if err == nil {
			if reported {
				return true, failed
			}
			continue
		}
		failed = errors.Join(failed, fmt.Errorf("app %s: %w", key, err))
		var unanswered unansweredCall
		var stale staleViewReport
		if errors.As(err, &unanswered) || errors.As(err, &stale) || ctx.Err() != nil {
			return true, failed
		}
		if reported {
			return true, failed
		}
	}
	return false, failed
}
