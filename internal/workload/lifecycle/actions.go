// SPDX-License-Identifier: Apache-2.0

package lifecycle

import contract "github.com/jay94ks/seafield/lifecycle/v1"

// ContainerAction is chosen by Seafield Cluster from a check result and the current
// Docker state. Scripts return observations; they do not receive this control
// interface or a Docker socket.
type ContainerAction string

const (
	KeepContainer    ContainerAction = "keep"
	StartContainer   ContainerAction = "start"
	StopContainer    ContainerAction = "stop"
	RestartContainer ContainerAction = "restart"
	// RetryContainer asks again later; only an exit check has it.
	RetryContainer ContainerAction = "retry"
)

type ActionPolicy struct {
	OnAlive ContainerAction `yaml:"alive,omitempty" json:"on_alive,omitempty"`
	OnDead  ContainerAction `yaml:"dead,omitempty" json:"on_dead,omitempty"`
	// The answers of an exit check.
	OnReady ContainerAction `yaml:"ready,omitempty" json:"on_ready,omitempty"`
	OnWait  ContainerAction `yaml:"wait,omitempty" json:"on_wait,omitempty"`
	OnStop  ContainerAction `yaml:"stop,omitempty" json:"on_stop,omitempty"`
}

// exitActions is the only policy an exit check takes.
var exitActions = ActionPolicy{OnReady: RestartContainer, OnWait: RetryContainer, OnStop: KeepContainer}

func (p ActionPolicy) Validate() error {
	if p.OnReady != "" || p.OnWait != "" || p.OnStop != "" {
		return ErrContract
	}
	for _, action := range []ContainerAction{p.OnAlive, p.OnDead} {
		if action != "" && action != KeepContainer && action != StartContainer && action != StopContainer && action != RestartContainer {
			return ErrContract
		}
	}
	return nil
}

// Decide never treats an unknown observation as dead. The caller must still
// check the original Task and current desired state before a Docker effect.
func (p ActionPolicy) Decide(status contract.Status, running bool) (ContainerAction, error) {
	if p.Validate() != nil || !validStatus(status) {
		return KeepContainer, ErrContract
	}
	if status == contract.Unknown {
		return KeepContainer, nil
	}
	action := p.OnAlive
	if status == contract.Fail {
		action = p.OnDead
	}
	if action == "" || action == StartContainer && running || action == StopContainer && !running {
		return KeepContainer, nil
	}
	if action == RestartContainer && !running {
		return StartContainer, nil
	}
	return action, nil
}

func validCheckActions(scope string, phase contract.Phase, actions *ActionPolicy) bool {
	if phase == contract.Exit {
		return scope != "" && actions != nil && *actions == exitActions
	}
	return actions == nil || scope != "" && phase == contract.Liveness && actions.Validate() == nil
}
