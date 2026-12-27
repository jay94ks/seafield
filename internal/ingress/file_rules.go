// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// FileRule is one rule of an app.yaml line's `errors`: exactly one of
// Static, Target and Seafield answers.
type FileRule struct {
	Match    []string
	Static   *tree.Static
	Target   *tree.Target
	Seafield bool
}

// SetFileRules installs the error rules of the apps' own ingress lines. Each
// applies to requests of its app's slot, after the rules set by hand.
func (m *Manager) SetFileRules(rules map[AppSlot][]FileRule) { m.fileRules.Store(&rules) }

// fileRulePrefix marks the target of a rule that stands for a FileRule.
const fileRulePrefix = "\x00file/"

// ownRules are the file rules of the app that was picked for the request,
// and of the first app at slot with rules while none was.
func (x *treeExchange) ownRules(slot string) []FileRule {
	rules := x.g.manager.fileRules.Load()
	if rules == nil || x.rt.appOf == nil {
		return nil
	}
	for _, e := range x.rt.view.Tree().Slots[slot].Entries {
		if x.chosen != "" && e.ID != x.chosen {
			continue
		}
		tenant, app, ok := x.rt.appOf(e.Target)
		if !ok {
			continue
		}
		if own := (*rules)[AppSlot{tenant, app, slot}]; own != nil || x.chosen != "" {
			return own
		}
	}
	return nil
}

// asRules writes file rules as tree rules, for one matching order.
func asRules(own []FileRule) []tree.ErrorRule {
	out := make([]tree.ErrorRule, len(own))
	for i, r := range own {
		out[i] = tree.ErrorRule{Match: r.Match, To: fileRulePrefix + strconv.Itoa(i)}
	}
	return out
}

// fileRule is the FileRule a rule's target stands for.
func fileRule(own []FileRule, to string) (FileRule, bool) {
	n, ok := strings.CutPrefix(to, fileRulePrefix)
	if !ok {
		return FileRule{}, false
	}
	i, err := strconv.Atoi(n)
	if err != nil || i < 0 || i >= len(own) {
		return FileRule{}, false
	}
	return own[i], true
}
