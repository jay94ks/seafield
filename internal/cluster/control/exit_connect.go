// SPDX-License-Identifier: Apache-2.0

package control

import (
	"maps"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/schema"
)

// ExitTask names one generation of a Task in a question of an exit check.
type ExitTask struct {
	Key        string
	Generation uint64
}

// ExitConnectFacts is what the target's server reads from its own state about
// one question of an exit check to connect.
type ExitConnectFacts struct {
	AskerHoldsEnded, EndedCurrent, ExitCheck, Capability bool
	SameTenant, Shared                                   bool
	TargetHere, TargetCurrent                            bool
	TargetRevision                                       uint64
}

// ExitTaskScope is the tenant, app and service of a Task's key.
func ExitTaskScope(key string) (tenant, app, service string, ok bool) {
	parts := strings.Split(key, "/")
	if len(parts) < 5 || parts[0] != "workload" || parts[1] != "task" {
		return "", "", "", false
	}
	return parts[2], parts[3], parts[4], true
}

// ExitConnectFacts reads the facts about asker's question for the Task ended
// to connect to target, as the server self.
func (p Policy) ExitConnectFacts(s state.State, asker, self [32]byte, ended, target ExitTask, readBytes int) (ExitConnectFacts, error) {
	var f ExitConnectFacts
	tenant, app, _, ok := ExitTaskScope(ended.Key)
	other, targetApp, _, found := ExitTaskScope(target.Key)
	if !ok || !found {
		return f, ErrCatalog
	}
	f.SameTenant = tenant == other
	members, err := p.Members(s)
	if err != nil {
		return f, err
	}
	// A server that changed its node key still holds what its old key was
	// given.
	holds := func(current, owner [32]byte) bool {
		return current == owner || members.OwnsResource(current, owner)
	}
	from := s.Object(ended.Key)
	goal, err := schema.Decode[deployment.GoalCommand]([]byte(from.Value))
	if err != nil || !from.Present || goal.Kind != "task" {
		return f, nil
	}
	f.AskerHoldsEnded = holds(asker, goal.Owner)
	f.EndedCurrent = from.Generation == ended.Generation
	declared, err := schema.Decode[deployment.ComposeService](goal.Config)
	if err != nil {
		return f, err
	}
	f.ExitCheck = declared.LifecycleProgram != nil && declared.LifecycleProgram.Exit != nil
	book, err := p.Lifecycles(s)
	if err != nil {
		return f, err
	}
	policy, has := book.Policy(tenant, 0)
	f.Capability = has && policy.Enabled && readBytes <= policy.Execution.ProbeBytes && slices.Contains(policy.Execution.Capabilities, "exit-connect")

	to := s.Object(target.Key)
	there, err := schema.Decode[deployment.GoalCommand]([]byte(to.Value))
	if err != nil || !to.Present || there.Kind != "task" {
		return f, nil
	}
	f.TargetHere = holds(self, there.Owner)
	f.TargetCurrent = to.Generation == target.Generation
	f.TargetRevision = to.Revision
	apps, err := p.Apps(s)
	if err != nil {
		return f, err
	}
	mine, ok := apps.Execution(tenant, app)
	theirs, found := apps.Execution(other, targetApp)
	if !ok || !found {
		return f, nil
	}
	reached := deployment.TaskNetworks(theirs.Steps(), target.Key)
	f.Shared = slices.ContainsFunc(slices.Collect(maps.Keys(deployment.TaskNetworks(mine.Steps(), ended.Key))), func(network string) bool {
		_, used := reached[network]
		return used
	})
	return f, nil
}
