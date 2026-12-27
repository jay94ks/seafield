// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"

	"github.com/jay94ks/seafield/internal/bootstrap"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportopen"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/nodeseal"
)

// errImportWindow is the one answer when the export was sealed for another
// cluster or another window than the one that is open now: the operator opens
// the window again and exports again against the current recipients.
var errImportWindow = errors.New("the export was sealed for another import window, or the cluster is not open to an import")

// openImportBox opens a's box for this voter with this node's own seal key
// (nodeseal.NewKey of its identity seed). The window must be the open one:
// the cluster and the epoch the export names. A box sealed for the identity
// this one replaced (it was listed before the node published its new seal key)
// opens with the previous identity's key, as the store copy does. The caller
// clears the plaintext. Failures are exportopen.ErrNoBox (the export has no
// box for this voter), errImportWindow or exportopen.ErrOpen, and nothing else:
// no refusal names a voter or a part of the box.
func (r *Runtime) openImportBox(view cluster.View, a exportbundle.Adoption) ([]byte, error) {
	open, err := r.controlPolicy.ImportKey(view.State)
	if err != nil || !open.Open || a.ImportCluster != r.controlPolicy.Cluster || a.ImportEpoch != open.Epoch {
		return nil, errImportWindow
	}
	if r.Identity == nil {
		return nil, exportopen.ErrNoBox
	}
	key, err := nodeseal.NewKey(r.Identity.Private.Seed())
	if err != nil {
		return nil, exportopen.ErrOpen
	}
	plain, err := key.OpenImport(a, r.Identity.Public)
	if !errors.Is(err, exportopen.ErrNoBox) {
		return plain, err
	}
	// The identity this one replaced, if its box is the one the export holds.
	old, ok := r.predecessorOf()
	if !ok || r.installation == nil {
		return nil, err
	}
	path, ok := bootstrap.OwnerIdentityPath(r.installation.config, r.installation.record, old)
	if !ok {
		return nil, err
	}
	prev, perr := identity.Load(path)
	if perr != nil {
		return nil, err
	}
	defer clear(prev.Private)
	pkey, perr := nodeseal.NewKey(prev.Private.Seed())
	if perr != nil {
		return nil, err
	}
	return pkey.OpenImport(a, prev.Public)
}
