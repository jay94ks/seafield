// SPDX-License-Identifier: Apache-2.0

package deployment

// HoldsGeneration reports that something of the app still speaks for this
// generation of key: a claim, a stage of the running deploy (the new one,
// the original it replaces, or an abandoned one not let go yet) or a target
// of the current retirement. An address of a generation nothing holds has no
// retirement that would release it.
func (a Inventory) HoldsGeneration(key string, generation uint64) bool {
	for _, c := range a.d.Claims {
		if !c.Removed && c.Step.Key == key && c.Result.Generation == generation {
			return true
		}
	}
	if r := a.d.Retirement; r != nil {
		for _, t := range r.Targets {
			if t.Original.Step.Key == key && t.Original.Result.Generation == generation {
				return true
			}
		}
	}
	e, ok := a.Execution()
	if !ok {
		return false
	}
	at := e.index(key)
	if at < 0 {
		return false
	}
	s := e.d.Stages[at]
	return s.Result != nil && s.Result.Generation == generation ||
		s.Previous != nil && !s.Previous.Removed && s.Previous.Result.Generation == generation ||
		s.Abandoned.open() && s.Abandoned.Result.Generation == generation
}
