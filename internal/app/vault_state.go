// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/secrets"
)

// vaultState is the secret vault part of the Runtime (R18 S7): external
// vault backends, the builtin value store with its upkeep log state, and
// the vault approval journal. Its zero value is ready.
type vaultState struct {
	backends map[string]*vaultBackend
	builtin  *secrets.BuiltinStore
	upkeepAt time.Time
	// upkeepCounts is the last logged value/holding counts.
	upkeepCounts string
	// upkeepWhy is the last reason upkeep stopped early, "" when it ran through.
	upkeepWhy      string
	approvalLife   sync.RWMutex
	approvals      *reconcile.Journal
	approvalBudget *credentials.Budget
	// hand is the state of the data key hand-overs and their upkeep (data_keys_upkeep.go).
	hand dataHandState
}
