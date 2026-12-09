// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"crypto/sha256"

	"github.com/jay94ks/seafield/internal/userauth/api"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// SetLifecycleTrial fixes what the next trial runs report (nil: pass on
// node-a, instance "1", no console).
func (f *Fake) SetLifecycleTrial(r *api.LifecycleTrialResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.w.lifecycleTrial = r
}

// TrialLifecycle models lifecycle-trial: ManageServices, a valid query, the
// tenant policy on (else unknown lifecycle-disabled); the run itself is the
// fixture's.
func (c *fakeConn) TrialLifecycle(ctx context.Context, q api.LifecycleTrialQuery, source []byte) (api.LifecycleTrialResult, error) {
	const m = "lifecycle-trial"
	q.Input = api.ServiceCallInput{Length: len(source), Digest: sha256.Sum256(source)}
	if !q.Valid() {
		return api.LifecycleTrialResult{}, fail(m, CodeInvalid, "")
	}
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return api.LifecycleTrialResult{}, err
	}
	defer c.unlock()
	if !c.f.w.canManage(user, q.Tenant) {
		return api.LifecycleTrialResult{}, fail(m, CodeDenied, "")
	}
	enabled := false
	for _, e := range c.f.w.lifecycleEntries(q.Tenant) {
		if e.Key == "policy" && e.Policy != nil {
			enabled = e.Policy.Enabled
		}
	}
	if !enabled {
		return api.LifecycleTrialResult{Status: contract.Unknown, Reason: "lifecycle-disabled"}, nil
	}
	if r := c.f.w.lifecycleTrial; r != nil {
		return *r, nil
	}
	instance := q.Instance
	if instance == "" {
		instance = "1"
	}
	return api.LifecycleTrialResult{Status: contract.Pass, Node: "node-a", Instance: instance, DurationMS: 3}, nil
}
