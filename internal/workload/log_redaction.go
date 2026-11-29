// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"maps"
	"slices"

	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// logRedactionValues uses the same original native consumer pin as Status;
// logging never acquires a new Secret grant or reads an arbitrary host path.
func (m *Manager) logRedactionValues(ctx context.Context, target containerops.Target) ([]containerops.RedactionValue, error) {
	r, err := m.journal.Read(target.Instance)
	if err != nil {
		return nil, err
	}
	spec, err := probeTaskRecord(r, target.Generation, target.Revision)
	if err != nil {
		return nil, err
	}
	_, id, err := m.driver.parameters(target.Instance, reconcile.Operation{ID: 1, Kind: reconcile.Apply, Target: r.State.Applied})
	if err != nil {
		return nil, err
	}
	lease, err := m.driver.inputLease(ctx, spec, id, target.Instance, target.Generation, "inspect")
	if err != nil {
		return nil, err
	}
	var values []containerops.RedactionValue
	total := 0
	for _, file := range secretValueFiles(lease.Files) {
		value, readErr := readInputValue(ctx, file, containerops.MaxRedactionBytes-total)
		if readErr != nil {
			destroyLogValues(values)
			return nil, containerops.ErrRedaction
		}
		total += len(value)
		values = append(values, containerops.RedactionValue{Reference: file.Reference, Value: value})
	}
	if spec.SecretSocket {
		// What the container reads over sfev.sock is masked too; without
		// those values the logs are refused, never shown unmasked.
		socket, err := m.socketRedactionValues(ctx, target.Instance, containerops.MaxRedactionBytes-total)
		if err != nil {
			destroyLogValues(values)
			return nil, err
		}
		values = append(values, socket...)
	}
	return values, nil
}

// socketRedactionValues are task key's current sfev values, at most budget
// bytes in all, in key order. Any failure is ErrRedaction.
func (m *Manager) socketRedactionValues(ctx context.Context, key string, budget int) ([]containerops.RedactionValue, error) {
	if m.driver.Sockets == nil || m.driver.Sockets.Values == nil {
		return nil, containerops.ErrRedaction
	}
	socket, err := m.driver.Sockets.Values(ctx, key)
	if err != nil {
		return nil, containerops.ErrRedaction
	}
	values := make([]containerops.RedactionValue, 0, len(socket))
	for _, name := range slices.Sorted(maps.Keys(socket)) {
		value := socket[name]
		if len(value) > budget {
			for _, v := range socket {
				clear(v)
			}
			return nil, containerops.ErrRedaction
		}
		budget -= len(value)
		values = append(values, containerops.RedactionValue{Reference: "sfev/" + name, Value: value})
	}
	return values, nil
}

func destroyLogValues(values []containerops.RedactionValue) {
	for _, value := range values {
		clear(value.Value)
	}
}
