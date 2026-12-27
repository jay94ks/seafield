// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/logsub"
	"slices"
	"sort"
	"sync"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/tenancy"
)

var errNetworkLeaveRefused = errors.New("network leave report refused")

// drainedMembers are this server's drained workspace network members that
// are not in a planned change: a user removed them (drain-network) and they
// only wait for their native sources to go. A member drained for a planned
// change is fenced instead, and the system network leaves on its own steps
// (reconcileSystemNetwork).
func drainedMembers(networks tenancy.Networks, node string, owners ...[32]byte) []tenancy.Network {
	var out []tenancy.Network
	for _, m := range networks.AllNetworks() {
		if m.Node == node && slices.Contains(owners, m.Owner) && m.Tenant != "" && !m.System && m.Logical != "" && m.Draining && m.PendingChange == 0 {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Tenant != out[j].Tenant {
			return out[i].Tenant < out[j].Tenant
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// reconcileNetworkLeaves sends at most one network-leave report per pass:
// the first drained member whose native sources are gone leaves on this
// server's own closure, so a network delete or a server removal finishes
// without the client that started it.
func (r *Runtime) reconcileNetworkLeaves(ctx context.Context, v cluster.View) error {
	if r.historicalOwner || !r.networkEnabled || r.network == nil || r.tunnel == nil || r.installation == nil {
		return nil
	}
	node := r.installation.record.Root.Self.ID
	resources, err := r.controlPolicy.Resources(v.State)
	if err != nil {
		return err
	}
	// After node rotate-key a member keeps the key it joined with: its
	// retained owner signs the closure (closureOwner).
	var keys [][32]byte
	for _, owner := range r.physicalOwners() {
		keys = append(keys, owner.Identity.Public)
	}
	members := drainedMembers(resources.Networks, node, keys...)
	if len(members) == 0 {
		return nil
	}
	projection, err := r.controlPolicy.BorrowedProjection(v.State)
	if err != nil {
		return err
	}
	// One report a pass. A member that cannot be looked at, or whose leave
	// was refused, does not hold the members after it.
	id := func(i int) (string, string) {
		return members[i].Tenant + "/" + members[i].ID, fmt.Sprint(members[i].Revision)
	}
	var failures error
	for _, i := range r.networkLeaves.order.order(len(members), id) {
		m := members[i]
		owner, err := r.closureOwner(m)
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("network %s/%s: %w", m.Tenant, m.ID, err))
			continue
		}
		closure, err := owner.managedNetworkClosure(ctx, v, projection, m)
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("network %s/%s: %w", m.Tenant, m.ID, err))
			continue
		}
		if closure == nil {
			continue // something still uses it
		}
		key, mark := id(i)
		refused, err := r.publishNetworkLeave(ctx, v, m, *closure)
		if err == nil && refused {
			r.networkLeaves.order.sent(key, mark, errNetworkLeaveRefused)
		} else {
			r.networkLeaves.order.sent(key, mark, err)
		}
		return errors.Join(failures, err)
	}
	return failures
}

func (r *Runtime) publishNetworkLeave(ctx context.Context, v cluster.View, m tenancy.Network, closure tenancy.NetworkClosure) (refused bool, err error) {
	report := control.NetworkLeaveReport{Schema: 1, Kind: "network-leave", Cluster: r.controlPolicy.Cluster, Reporter: r.Identity.Public,
		Expected: m.Revision, Epoch: v.State.ModuleEpoch(), RootRevision: v.State.Object(control.ResourcesKey).Revision, Closure: closure}
	report.Signature = ed25519.Sign(r.Identity.Private, control.NetworkLeaveReportBytes(report))
	raw, _ := json.Marshal(report)
	reply, err := r.appCall(ctx, "network-leave-report", raw)
	if err != nil {
		return false, err
	}
	switch {
	case reply.Committed == nil:
		return false, fmt.Errorf("%w: network %s/%s: no committed result (reply %s %s)", errNetworkLeaveRefused, m.Tenant, m.Logical, reply.Code, reply.Message)
	case reply.Committed.Result.Code == state.ConditionFailed:
		// Usually the view moved meanwhile and the next pass reads again
		// (for the last member: its DNS is still on). Said once.
		r.networkLeaves.refused(m)
		return true, nil
	case reply.Committed.Result.Code != state.Applied:
		// Say which result: Forbidden is the report's own check at apply,
		// Invalid an unreadable policy or root, Expired a report behind the
		// actor's epoch or report floor.
		res := reply.Committed.Result
		why := ""
		if cmd, err := report.Command(); err == nil {
			// Replay on this view: the module step refusing it now. A result
			// at an older index than this view is the retained answer of the
			// same report sent before.
			why = r.explainModuleCommand(v.State, cmd)
		}
		return false, fmt.Errorf("%w: network %s/%s result %d %s at index %d, here now %q at index %d (member revision %d, root revision %d, epoch %d)", errNetworkLeaveRefused, m.Tenant, m.Logical, res.Code, res.Reason, res.Index, why, v.State.Index(), report.Expected, report.RootRevision, report.Epoch)
	}
	logsub.Infof(logsub.Network, "network %s/%s: this server left (drained, nothing uses it)", m.Tenant, m.Logical)
	return false, nil
}

// waiting logs why a drained member cannot leave yet, once per member
// revision and reason (the closure returns nothing while it waits).
func (p *networkLeaveProblem) waiting(m tenancy.Network, reason string) {
	key := fmt.Sprintf("%s/%s/%d/%s", m.Tenant, m.ID, m.Revision, reason)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastWait == key {
		return
	}
	p.lastWait = key
	logsub.Infof(logsub.Network, "network %s/%s: drained member waits to leave: %s", m.Tenant, m.Logical, reason)
}

// networkLeaveProblem logs a leave the cluster refused as a condition
// failure once per member revision, not on every pass.
type networkLeaveProblem struct {
	mu       sync.Mutex
	last     string
	lastWait string
	order    reportOrder
}

func (p *networkLeaveProblem) refused(m tenancy.Network) {
	key := fmt.Sprintf("%s/%s/%d", m.Tenant, m.ID, m.Revision)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last == key {
		return
	}
	p.last = key
	logsub.Warnf(logsub.Network, "network %s/%s: leave refused at revision %d (condition failed; the last server leaves only once the network's DNS is off); retrying", m.Tenant, m.Logical, m.Revision)
}
