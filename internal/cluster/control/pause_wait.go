// SPDX-License-Identifier: Apache-2.0

package control

import (
	"cmp"
	"fmt"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// admitPaused lifts the refusal a node pause alone puts on a server: a deploy
// is accepted for it and waits. A cordon, a drain and a server without its
// work key stay refused.
func (p Policy) admitPaused(s state.State, ctx *deployment.PlanningContext) error {
	d, err := p.Members(s)
	if err != nil {
		return err
	}
	for _, nodes := range []map[string]deployment.PlanningNode{ctx.Nodes, ctx.GatewayNodes} {
		for id, n := range nodes {
			if n.Draining && d.Pause(id).Enabled && !d.Cordon(id).Enabled && d.WorkKey(n.Key) {
				n.Draining = false
				nodes[id] = n
			}
		}
	}
	return nil
}

// PauseWaits says which paused server the app's deploy waits for.
func (p Policy) PauseWaits(s state.State, a Apps, tenant, app string) []string {
	d, err := p.Members(s)
	if err != nil {
		return nil
	}
	inventory, ok := a.Inventory(tenant, app)
	if !ok {
		return nil
	}
	node := inventory.PausedNode(func(n string) bool { return d.Pause(n).Enabled })
	if node == "" {
		return nil
	}
	return []string{PausedReason(d, node)}
}

// PausedReason is what a deploy that waits for a paused server says.
func PausedReason(d membership.Directory, node string) string {
	until := "it is resumed, or its pause ends by itself after its containers stopped"
	if d.Pause(node).Hold {
		until = "it is resumed or rebooted"
	}
	return fmt.Sprintf("node %s paused until %s", cmp.Or(string(d.Name(node)), node), until)
}

// refuseBegin refuses a deploy that cannot begin. A deploy refused because the
// running one stands still for a node pause says so instead. The reason is
// committed, so only an entry that names app-pause-wait words it that way.
func (p Policy) refuseBegin(s state.State, cmd state.Command, inventory deployment.Inventory, err error) (map[string][]byte, state.Code) {
	if cmd.Uses(buildinfo.From(buildinfo.AppPauseWaitV1)) {
		if d, merr := p.Members(s); merr == nil {
			err = pausedTakeover(d, inventory.PausedNode(func(n string) bool { return d.Pause(n).Enabled }), err)
		}
	}
	return appRefusal("the deployment cannot begin", err)
}

// pausedTakeover is err worded for a running deploy that waits for node, or
// err when it is not refused for the running deploy or nothing waits.
func pausedTakeover(d membership.Directory, node string, err error) error {
	refused, ok := deployment.PendingRefusal(err)
	if !ok || node == "" {
		return err
	}
	return fmt.Errorf("%s; it waits for paused node %s: resume it, or deploy again after the pause", refused, cmp.Or(string(d.Name(node)), node))
}
