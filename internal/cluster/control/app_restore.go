// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// restoreRefused is access.ErrDenied with the check that refused.
func restoreRefused(why string) error {
	return fmt.Errorf("the values of this generation cannot be read again: %s: %w", why, access.ErrDenied)
}

// AppRestorePermit allows reading again the values of a binding a container
// on the caller's node already has, after the node lost them with a reboot.
// It is for the exact source generation while its claim and binding stand
// and the running deploy has not discarded it, under the source's own
// origin. It only serves the input fetch: it never starts, changes or writes
// anything, and no reducer calls it.
func (p Policy) AppRestorePermit(s state.State, caller [32]byte, request AppBindingRequest) (AppBindingPermit, error) {
	members, err := p.Members(s)
	if request.At < 0 || err != nil || !members.WorkKey(caller) {
		return AppBindingPermit{}, restoreRefused("the server may not ask")
	}
	a, err := p.readOnlyApps(s)
	if err != nil {
		return AppBindingPermit{}, err
	}
	b, ok := a.Binding(request.Task)
	if !ok || b.Digest() != request.Digest {
		return AppBindingPermit{}, restoreRefused("the binding no longer stands")
	}
	if !p.ownsResource(s, caller, b.Needs().Use.NodeKey) {
		return AppBindingPermit{}, restoreRefused("the binding is another server's")
	}
	n := b.Needs()
	entry := a.entries[appKey(n.Use.Tenant, n.Use.App)]
	if retirement, retiring := entry.Inventory.Retirement(); retiring && !retirement.Preserves(request.Task.Key) {
		return AppBindingPermit{}, restoreRefused("the app is retiring")
	}
	if e, ok := entry.Inventory.Execution(); !ok || e.Status() == "Stopping" || e.Status() == "Closed" {
		return AppBindingPermit{}, restoreRefused("the deploy is stopping or closed")
	}
	var source AppBindingSource
	for _, row := range a.sources {
		if row.Digest == request.Digest {
			source = row
		}
	}
	if source.Task != request.Task {
		return AppBindingPermit{}, restoreRefused("the binding moved to another revision")
	}
	refs := []deployment.ObjectRef{source.Task}
	if source.Inputs.Key != "" {
		refs = append(refs, source.Inputs)
	}
	for _, ref := range refs {
		if _, gone := entry.Inventory.AbandonedClaim(ref); gone {
			return AppBindingPermit{}, restoreRefused("the deploy discarded " + ref.Key)
		}
		claim, found := bindingClaim(entry, ref)
		if !found || claim.Removed || claim.Observation != nil && claim.Observation.Released {
			return AppBindingPermit{}, restoreRefused("no claim of " + ref.Key + " stands")
		}
	}
	c, err := p.Catalog(s)
	if err != nil || c.AuthorizeAccepted(source.Origin.Session, p.Cluster, source.Origin.At, n.Use.Tenant, access.Deploy, n.Use.Node) != nil {
		return AppBindingPermit{}, restoreRefused("the right to deploy was taken away")
	}
	registry, err := p.Volumes(s)
	if err != nil {
		return AppBindingPermit{}, err
	}
	accepted := entry
	accepted.Origin, accepted.Sync = source.Origin, source.Sync
	if p.authorizeBindingVolumes(s, c, registry, accepted, n) != nil {
		return AppBindingPermit{}, restoreRefused("the right to use its volumes was taken away")
	}
	vault, err := p.Vault(s)
	if err != nil {
		return AppBindingPermit{}, err
	}
	if err := b.Check(a.bindings, c, vault.Trees, vault.Approvals, volumeStates(registry), request.At); err != nil {
		return AppBindingPermit{}, restoreRefused(err.Error())
	}
	raw, err := b.Encode()
	if err != nil {
		return AppBindingPermit{}, err
	}
	reads, err := p.bindingReads(s, vault, c, b, request.At)
	if err != nil {
		return AppBindingPermit{}, restoreRefused(err.Error())
	}
	readBytes, _ := json.Marshal(reads)
	return AppBindingPermit{Task: source.Task, Inputs: source.Inputs, Binding: raw, MaxConsumers: 1, ReadSet: sha256.Sum256(readBytes), CommandIndex: s.Index()}, nil
}

// AppRestoreReads is AppInputReads under a restore permit.
func (p Policy) AppRestoreReads(s state.State, caller [32]byte, request AppBindingRequest, permit AppBindingPermit) ([]AppInputRead, error) {
	local, err := p.AppRestorePermit(s, caller, request)
	if err != nil {
		return nil, err
	}
	if s.Index() < permit.CommandIndex || local.Task != permit.Task || local.Inputs != permit.Inputs || local.ReadSet != permit.ReadSet || !bytes.Equal(local.Binding, permit.Binding) {
		return nil, restoreRefused("this server's view does not match the permit")
	}
	a, err := p.Apps(s)
	if err != nil {
		return nil, err
	}
	b, ok := a.Binding(request.Task)
	if !ok {
		return nil, restoreRefused("the binding no longer stands")
	}
	v, err := p.Vault(s)
	if err != nil {
		return nil, err
	}
	c, err := p.Catalog(s)
	if err != nil {
		return nil, err
	}
	return p.bindingReads(s, v, c, b, request.At)
}

// MaterializeRestoredInputs is MaterializeAppInputs under a restore permit.
func (p Policy) MaterializeRestoredInputs(s state.State, caller [32]byte, request AppBindingRequest, permit AppBindingPermit, values []deployment.Fetched, maxBytes int) (deployment.Stage, error) {
	if _, err := p.AppRestoreReads(s, caller, request, permit); err != nil {
		return deployment.Stage{}, err
	}
	a, err := p.Apps(s)
	if err != nil {
		return deployment.Stage{}, err
	}
	b, ok := a.Binding(request.Task)
	if !ok {
		return deployment.Stage{}, access.ErrDenied
	}
	v, err := p.Vault(s)
	if err != nil {
		return deployment.Stage{}, err
	}
	c, err := p.Catalog(s)
	if err != nil {
		return deployment.Stage{}, err
	}
	volumes, err := p.Volumes(s)
	if err != nil {
		return deployment.Stage{}, err
	}
	return b.Materialize(a.bindings, c, v.Trees, v.Approvals, volumeStates(volumes), request.At, values, maxBytes)
}
