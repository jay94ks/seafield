// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
)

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
	if revision == 0 {
		return "", nil
	}
	rows, err := r.controlPolicy.IngressAppliedNodes(v.State)
	if err != nil {
		return "", err
	}
	self := r.Engine().ObservedNodeID()
	now := time.Now()
	var live []string
	for node := range rows {
		if node == self || r.Mesh != nil && now.Sub(r.Mesh.LastReceived(node)) < ingressTreeLost {
			live = append(live, node)
		}
	}
	pending, err := r.controlPolicy.IngressAppliedPending(v.State, revision, live)
	if err != nil || len(pending) == 0 {
		return "", err
	}
	return fmt.Sprintf("ingress nodes %s do not serve tree revision %d yet", strings.Join(pending, ", "), revision), nil
}
