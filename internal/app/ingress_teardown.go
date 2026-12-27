// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// teardownViews is what a teardown wait reads of the committed state.
type teardownViews interface {
	IngressLineTeardown(state.State, string, string) (bool, uint64, error)
	IngressAppliedNodes(state.State) (map[string]control.IngressApplied, error)
	IngressAppliedPending(state.State, uint64, []string) ([]string, error)
}

func (r *Runtime) teardown() teardownViews {
	if r.views != nil {
		return r.views
	}
	return r.controlPolicy
}

// ingressTeardownWait says why an app's Task may not go down yet ("" when it
// may): its Auto slots are still in the tree, or a live ingress node still
// serves a tree revision older than the one that removed them. A node that
// never reported never served the tree, and a node silent for
// ingressTreeLost is not waited for: it stopped serving its tree by then
// and applies the newest one before it takes traffic again.
func (r *Runtime) ingressTeardownWait(v cluster.View, tenant, scope string) (string, error) {
	removed, revision, err := r.controlPolicy.IngressAutoTeardown(v.State, tenant, scope)
	if err != nil {
		return "", err
	}
	if !removed {
		return "its ingress Auto slots are not removed from the tree yet", nil
	}
	return r.ingressTreeWait(v, revision)
}

// lineTeardownWait is ingressTeardownWait for the ingress of a line that left
// the file: the gateways stop serving its paths before its native goes.
func (r *Runtime) lineTeardownWait(v cluster.View, tenant, scope string) (string, error) {
	removed, revision, err := r.teardown().IngressLineTeardown(v.State, tenant, scope)
	if err != nil {
		return "", err
	}
	if !removed {
		return "the slots only its removed lines asked for are still in the tree", nil
	}
	return r.ingressTreeWait(v, revision)
}

// ingressTreeWait waits until the live ingress nodes serve tree revision. A
// removed node is not one of them: it leaves the set when it is removed.
func (r *Runtime) ingressTreeWait(v cluster.View, revision uint64) (string, error) {
	if revision == 0 {
		return "", nil
	}
	rows, err := r.teardown().IngressAppliedNodes(v.State)
	if err != nil {
		return "", err
	}
	members, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return "", err
	}
	self := r.Engine().ObservedNodeID()
	now := time.Now()
	var live []string
	for node := range rows {
		if _, gone := members.GonePhase(node); gone {
			continue
		}
		if node == self || r.Mesh != nil && now.Sub(r.Mesh.LastReceived(node)) < ingressTreeLost {
			live = append(live, node)
		}
	}
	pending, err := r.teardown().IngressAppliedPending(v.State, revision, live)
	if err != nil || len(pending) == 0 {
		return "", err
	}
	return fmt.Sprintf("ingress nodes %s do not serve tree revision %d yet", strings.Join(pending, ", "), revision), nil
}
