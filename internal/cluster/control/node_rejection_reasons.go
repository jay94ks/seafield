// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// refuseErr is the NotMet answer for a change that does not apply at this
// state, with what was refused and the error's own words (root problem
// 4·5). An access.ErrConflict is a lost revision race and stays
// ConditionFailed. err comes from the committed state only, so every
// replica stores the same reason.
func refuseErr(what string, err error) (map[string][]byte, state.Code) {
	switch {
	case err == nil:
		return state.Refuse(what)
	case errors.Is(err, access.ErrConflict):
		return nil, state.ConditionFailed
	}
	return state.Refuse(what + ": " + err.Error())
}
