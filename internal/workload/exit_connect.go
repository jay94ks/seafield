// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"

	"github.com/jay94ks/seafield/internal/engine"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// ConnectTask connects to a port of the running container of an applied Task.
// It only reads: nothing is recorded and nothing is written to the container
// beyond what q asks.
func (m *Manager) ConnectTask(ctx context.Context, key string, generation, revision uint64, q contract.TCPProbe) (contract.TCPResult, error) {
	before, err := m.ProbeTarget(ctx, key, generation, revision)
	if err != nil {
		return contract.TCPResult{}, err
	}
	if !before.Status.Running {
		return contract.TCPResult{}, engine.ErrOwnership
	}
	address := before.IPv4
	if !address.IsValid() {
		address = before.IPv6
	}
	result, err := probeTCP(ctx, address, q)
	if err != nil {
		return contract.TCPResult{}, err
	}
	// The answer is of this container only if it is still the one there.
	after, err := m.ProbeTarget(ctx, key, generation, revision)
	if err != nil || after.Status.NativeID != before.Status.NativeID || after.Status.StartedAt != before.Status.StartedAt {
		return contract.TCPResult{}, engine.ErrOwnership
	}
	return result, nil
}
