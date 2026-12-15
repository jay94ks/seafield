// SPDX-License-Identifier: Apache-2.0

package state

import (
	"fmt"
	"sync"

	"github.com/jay94ks/seafield/internal/logsub"
)

var moduleRefusalSaid struct {
	sync.Mutex
	last map[string]string
}

// noteModuleRefusal logs, on the node applying the entry, the module step
// that refused a report or change ("command", "cas", "reduce", "root",
// "patch-key", "patch-admit", "validate"): the committed result carries no
// reason for most of them. Once per change of (code, step) for a key; the
// committed result is unchanged. A CAS loss is a race, not a refusal.
func noteModuleRefusal(index uint64, c Command, r Result, stage string) {
	if r.Code == ConditionFailed || r.Code == Applied {
		return
	}
	said := stage
	if r.Reason != "" {
		said += ": " + r.Reason
	}
	k := c.Actor + "/" + c.Key
	moduleRefusalSaid.Lock()
	if moduleRefusalSaid.last == nil || len(moduleRefusalSaid.last) > 4096 {
		moduleRefusalSaid.last = map[string]string{}
	}
	same := moduleRefusalSaid.last[k] == said
	moduleRefusalSaid.last[k] = said
	moduleRefusalSaid.Unlock()
	if !same {
		logsub.Infof(logsub.Engine, "entry %d: %s of %s refused at module step %q: code=%d %s", index, c.Actor, c.Key, stage, r.Code, r.Reason)
	}
}

// ledgerFullResult is the LedgerFull result, logged with the ledger's use
// (receipts and report roots held) once per change for an actor and key.
func ledgerFullResult(index uint64, c Command, s State) Result {
	requests, roots, known := s.ReportLedger(c.Actor, c.Key)
	noteModuleRefusal(index, c, Result{Code: LedgerFull, Reason: fmt.Sprintf("requests=%d roots=%d root_known=%t", requests, roots, known)}, "ledger-full")
	return Result{Code: LedgerFull, Index: index}
}
