// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"errors"

	"github.com/jay94ks/seafield/internal/engine"
)

// StopRootTasks stops every running root-mode Task that allowed refuses,
// with the Task's own stop policy (signal, grace, then kill). It is the
// "허가를 거두면 즉시 중지" rule of devel/design/root-containers.md: a grant
// revoked, or a node.yaml that no longer lists the tenant. The Task is not
// started again: Create and Start pass rootGate and the Task authority.
// It returns the stopped Task keys.
func (m *Manager) StopRootTasks(ctx context.Context, allowed func(key, tenant string) bool) ([]string, error) {
	if m == nil || allowed == nil {
		return nil, ErrPlacement
	}
	var stopped []string
	var errs []error
	for _, key := range m.journal.Keys() {
		record, err := m.journal.Read(key)
		if err != nil {
			continue
		}
		resource := record.State.Desired.Resource
		s, err := DecodeContainer(resource.Spec)
		if err != nil || !s.Root() || allowed(key, TaskTenant(key)) {
			continue
		}
		native, running, err := m.NativeIdentity(ctx, key)
		if err != nil || !running || native == "" {
			if err != nil {
				errs = append(errs, err)
			}
			continue
		}
		policy, err := engine.StopPolicyFromSpec(resource.Spec)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err = m.driver.Engine.StopContainer(ctx, native, policy); err != nil {
			errs = append(errs, err)
			continue
		}
		stopped = append(stopped, key)
	}
	return stopped, errors.Join(errs...)
}
