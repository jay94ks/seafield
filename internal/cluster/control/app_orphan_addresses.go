// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/hex"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/network"
)

// Phases of retire-addresses that release an address no retirement covers:
// one of a generation a takeover left behind. The steps and proofs are those
// of an app retirement.
const (
	orphanFence   = "orphan-fence"
	orphanRelease = "orphan-release"
	// orphanAbandon releases it for a server that left the cluster for good.
	orphanAbandon = "orphan-abandon"
)

// OrphanAddresses are the committed addresses of the app's Tasks whose
// generation nothing holds any more and that the Task's object has passed.
// It is read from the stored state alone, so whoever looks next goes on.
func (a Apps) OrphanAddresses(s state.State, tenant, app string) []network.Allocation {
	entry, ok := a.entries[appKey(tenant, app)]
	if !ok || a.network == nil {
		return nil
	}
	prefix := "workload/task/" + tenant + "/" + app + "/"
	var out []network.Allocation
	for _, alloc := range a.network.Authority.AddressBook().Checkpoint().Allocations {
		key, ok := taskOfEndpoint(alloc.Endpoint)
		if !ok || !strings.HasPrefix(key, prefix) || entry.Inventory.HoldsGeneration(key, alloc.Generation) {
			continue
		}
		// An object still at this generation or an older one has not passed it.
		if o := s.Object(key); o.Present && o.Generation <= alloc.Generation {
			continue
		}
		out = append(out, alloc)
	}
	slices.SortFunc(out, func(x, y network.Allocation) int { return strings.Compare(x.Endpoint, y.Endpoint) })
	return out
}

// AddressRoom reports that endpoint can hold one more generation
// (network.Book.Room).
func (a Apps) AddressRoom(endpoint string) bool {
	return a.network == nil || a.network.Authority.AddressBook().Room(endpoint)
}

// taskOfEndpoint is the Task key of an endpoint "<task>/<alias>/<family>".
func taskOfEndpoint(endpoint string) (string, bool) {
	parts := strings.Split(endpoint, "/")
	if len(parts) < 3 {
		return "", false
	}
	return strings.Join(parts[:len(parts)-2], "/"), true
}

// releaseOrphanAddresses is retire-addresses for one Task's orphans, with no
// retirement: fence, the consumers close, release on the owner's proof.
//
// uses buildinfo.AppTakeoverAddressesV1.
func (p Policy) releaseOrphanAddresses(s state.State, r AppProgress, a Apps, entry appEntry) (map[string][]byte, state.Code) {
	refuse := state.Refuse
	if !r.OrphanAddresses || a.network == nil {
		return refuse("the report does not name app-takeover-addresses")
	}
	projection, err := p.ProjectResources(s)
	if err != nil {
		return p.noteAt(state.Invalid)
	}
	catalog, err := p.Catalog(s)
	if err != nil {
		return p.noteAt(state.Invalid)
	}
	cleaned := p.cleanedKey(s)
	var cleanup uint64
	if r.Retire.Phase == orphanAbandon {
		book, err := p.NodeCleanups(s)
		if err != nil {
			return p.noteAt(state.Invalid)
		}
		cleanup = book.Revision
	}
	n := *a.network
	changed := 0
	for _, alloc := range a.OrphanAddresses(s, r.Tenant, r.App) {
		if key, _ := taskOfEndpoint(alloc.Endpoint); key != r.Key {
			continue
		}
		var owner [32]byte
		raw, err := hex.DecodeString(alloc.Owner)
		if err != nil || len(raw) != len(owner) {
			return refuse("allocation owner is not a key")
		}
		copy(owner[:], raw)
		if r.Retire.Phase == orphanAbandon {
			if !cleaned(owner) {
				continue
			}
		} else if !p.ownsResource(s, r.Reporter, owner) {
			continue
		}
		f, fenced := n.Authority.AddressRetirement(alloc)
		switch r.Retire.Phase {
		case orphanFence, orphanAbandon:
			if !fenced {
				n.Authority, err = n.Authority.BeginStaticRetirement(catalog, projection.Resources.Networks, entry.Origin.Session.User, n.Authority.Revision(), alloc, int64(r.At))
			} else if r.Retire.Phase == orphanFence {
				continue
			}
			if err == nil && r.Retire.Phase == orphanAbandon {
				released, held := n.Authority.ReleaseAbandoned(alloc, cleanup, cleaned, int64(r.At))
				switch {
				case held == nil:
					n.Authority = released
				case !fenced:
					// A server still in the cluster has to close first:
					// keep the fence and release on a later report.
				default:
					err = held
				}
			}
		case orphanRelease:
			at := -1
			for i, proof := range r.Retire.Addresses {
				if fenced && proof.Target == f.ID {
					at = i
				}
			}
			if at < 0 {
				continue
			}
			proof := r.Retire.Addresses[at]
			if proof.Owner != owner || proof.At < f.At || proof.At > int64(r.At) || !n.Authority.AddressConsumersSettled(alloc) {
				return refuse("the release proof does not fit the fence, or its consumers are not closed")
			}
			n.Authority, err = n.Authority.ReleaseStatic(alloc, proof, int64(r.At))
		}
		if err != nil {
			return refuse(r.Retire.Phase + ": " + err.Error())
		}
		if changed++; changed == 16 {
			break
		}
	}
	if changed == 0 || r.Retire.Phase == orphanRelease && changed != len(r.Retire.Addresses) {
		return refuse(r.Retire.Phase + " changed nothing, or not every proof matched")
	}
	a.network = &n
	return p.appsCheckpoint(s, a, r.At)
}
