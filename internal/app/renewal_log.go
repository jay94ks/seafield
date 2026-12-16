// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync"

	"github.com/jay94ks/seafield/internal/logsub"
)

// changeLog says a line once per change of its text for a key, and once more
// when the key recovers: the entry and the exit of a wait point, not every
// retry. Logging only; it never changes a decision.
type changeLog struct {
	mu   sync.Mutex
	last map[string]string
}

const changeLogKeys = 4096

// changed records text for key and reports whether it differs from the last
// one said (a key never said counts as different).
func (c *changeLog) changed(key, text string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last == nil || len(c.last) > changeLogKeys {
		c.last = map[string]string{}
	}
	if c.last[key] == text {
		return false
	}
	c.last[key] = text
	return true
}

// cleared forgets key and reports whether something had been said for it.
func (c *changeLog) cleared(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, said := c.last[key]
	delete(c.last, key)
	return said
}

// ownerRenewalSaid and leaderRenewalSaid are the said-state of the two sides
// of a health renewal (app_renewal.go); a node can be both.
var ownerRenewalSaid, leaderRenewalSaid changeLog

// sayOwnerRenewalFailed logs, once per change, that this owner's renewal of
// the stage did not reach the leader.
func sayOwnerRenewalFailed(stage string, err error) {
	if ownerRenewalSaid.changed(stage, err.Error()) {
		logsub.Warnf(logsub.Engine, "health renewal of %s to the leader failed: %v", stage, err)
	}
}

// sayOwnerRenewalWorks logs the exit of that wait point.
func sayOwnerRenewalWorks(stage string) {
	if ownerRenewalSaid.cleared(stage) {
		logsub.Infof(logsub.Engine, "health renewal of %s to the leader works again", stage)
	}
}

// sayLeaderRenewalIgnored logs, once per change, why the leader did not take
// a renewal; sayLeaderRenewalTaken logs the exit.
func sayLeaderRenewalIgnored(stage, why string) {
	if leaderRenewalSaid.changed(stage, why) {
		logsub.Warnf(logsub.Engine, "health renewal of %s ignored by the leader: %s", stage, why)
	}
}

func sayLeaderRenewalTaken(stage string) {
	if leaderRenewalSaid.cleared(stage) {
		logsub.Infof(logsub.Engine, "health renewals of %s are accepted by the leader again", stage)
	}
}
