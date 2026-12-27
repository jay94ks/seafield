// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"sync"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// ReleaseMemory holds, in memory, the requests one login has sent, for a
// client that keeps no journal on disk (Client.Home). The client's next
// operation releases settled ones from the cluster ledger by the rules of
// ReleasableOperations. A request without a definite result is never
// released. It is safe for use by several copies of a Client at once.
type ReleaseMemory struct {
	mu   sync.Mutex
	sent map[string]sentRequest
}

type sentRequest struct {
	releaseRecord
	release []string
}

// note records that op was sent and, when result is definite, how it ended.
// Once an operation that released others is applied, those are forgotten.
func (m *ReleaseMemory) note(op control.UserOperation, result *state.Result) {
	settled := result != nil && settledManagementResult(*result)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sent == nil {
		m.sent = map[string]sentRequest{}
	}
	entry, known := m.sent[op.RequestID]
	if !known {
		entry = sentRequest{releaseRecordOf(op, false), op.Release}
	}
	entry.settled = entry.settled || settled
	m.sent[op.RequestID] = entry
	if settled && result.Code == state.Applied {
		for _, id := range entry.release {
			if m.sent[id].settled {
				delete(m.sent, id)
			}
		}
	}
}

func (m *ReleaseMemory) releasable(epoch uint64) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	records := make([]releaseRecord, 0, len(m.sent))
	for _, entry := range m.sent {
		records = append(records, entry.releaseRecord)
	}
	return chooseReleasable(records, epoch)
}
