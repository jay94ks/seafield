// SPDX-License-Identifier: Apache-2.0

package services

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/reconcile"
)

type referenceScope struct {
	Scope    string
	Consumer [32]byte
	Floor    uint64
}
type referenceSnapshot struct {
	Schema    uint8
	Pins      reconcile.LeaseJournal
	Scopes    []referenceScope
	Consumers []ReferenceConsumer
	Fences    []ReferenceRetirement
}

func (a Authority) referencesSnapshot() (*referenceSnapshot, error) {
	out, why := a.referencesSnapshotWhy()
	if why != "" {
		return nil, ErrLease
	}
	return out, nil
}

// referencesSnapshotWhy is referencesSnapshot naming the first failed check;
// the words are for a log only.
func (a Authority) referencesSnapshotWhy() (*referenceSnapshot, string) {
	s := a.references
	if s.Pins.Schema == 0 {
		return nil, "references: no pin journal"
	}
	pins, e := reconcile.RestoreLeases(s.Pins)
	if e != nil || s.Pins.Generation != 1 || s.Pins.Capacity != maxRecords || s.Pins.Draining || len(s.Consumers) > maxRecords || len(s.Floors) > maxRecords || len(s.Fences) > maxRecords {
		return nil, "references: pin journal shape or record counts"
	}
	out := &referenceSnapshot{Schema: 1, Pins: s.Pins}
	out.Pins.Active = slices.Clone(s.Pins.Active)
	active := map[uint64]bool{}
	for scope, floor := range s.Floors {
		if len(scope) < 1 || len(scope) > 512 || strings.ContainsRune(scope, 0) || floor == 0 || floor > a.revision {
			return nil, "references: scope floor"
		}
		latest := s.Scopes[scope]
		if latest != ([32]byte{}) {
			c, ok := s.Consumers[latest]
			if !ok || c.Scope != scope || c.Generation != floor {
				return nil, "references: scope latest consumer"
			}
		}
		out.Scopes = append(out.Scopes, referenceScope{scope, latest, floor})
	}
	for scope := range s.Scopes {
		if _, ok := s.Floors[scope]; !ok {
			return nil, "references: scope without a floor"
		}
	}
	for id, c := range s.Consumers {
		if c.ID != id || id != referenceID(c.Scope, c.Generation) || c.Generation == 0 || c.Generation > a.revision || c.Generation > s.Floors[c.Scope] || c.Local.Cluster != a.cluster || !idValidReferenceConsumer(c) || c.Lifetime.Generation != 1 || c.Lifetime.Token == 0 || c.Lifetime.Token > s.Pins.Next || len(c.Members) < 1 || len(c.Members) > 64 || c.ClosedRevision > a.revision || c.DesiredSource == 0 || c.DesiredHash == ([32]byte{}) {
			return nil, "references: consumer identity, generation, lifetime or members"
		}
		for i, m := range c.Members {
			if !validReferenceSource(m.Source, a.cluster) || m.Since < c.Generation || m.Since > a.revision || i > 0 && compareMember(c.Members[i-1], m) >= 0 {
				return nil, "references: consumer member source or order"
			}
		}
		if !consumerCovers(c, c.Local, 0) {
			return nil, "references: consumer does not cover its local source"
		}
		if c.Closed == nil {
			if c.ClosedRevision != 0 || active[c.Lifetime.Token] {
				return nil, "references: two open consumers share a lifetime"
			}
			active[c.Lifetime.Token] = true
		} else if c.ClosedRevision <= c.Generation || c.Closed.Target != ([32]byte{}) || c.Closed.Epoch != 0 || !validReferenceClose(a.cluster, c, *c.Closed) {
			return nil, "references: consumer close"
		}
		out.Consumers = append(out.Consumers, ownReferenceConsumer(c))
	}
	if len(active) != pins.Count() {
		return nil, "references: open consumers differ from active pins"
	}
	for _, p := range s.Pins.Active {
		if !active[p.Token] {
			return nil, "references: active pin without an open consumer"
		}
	}
	for id, f := range s.Fences {
		t := f.Target
		if id != f.ID || id != ReferenceTargetID(t) || f.Epoch == 0 || f.Epoch > a.revision || f.At <= 0 || f.At > a.at || !validReferenceSource(t.Source, a.cluster) || t.Allocation.Owner != poolOwner(t.Source) || t.Allocation.Pool != fullPool(t.Source) || t.Allocation.Endpoint == "" || t.Allocation.Generation == 0 || !t.Source.Prefix.Contains(t.Allocation.Address) || len(f.Required) > maxRecords || len(f.Closures) > len(f.Required) {
			return nil, fenceWhy(f, fmt.Sprintf("identity, epoch %d (revision %d), time %d (at %d) or target", f.Epoch, a.revision, f.At, a.at))
		}
		// Recompute the complete required set from every original instance and
		// its coverage epoch. A later extension cannot erase an earlier owner.
		expected := map[[32]byte]ReferenceNeed{}
		for _, c := range s.Consumers {
			if c.Generation <= f.Epoch && (c.ClosedRevision == 0 || c.ClosedRevision > f.Epoch) && consumerNeedsAddress(c, t, f.Epoch) {
				expected[c.ID] = ReferenceNeed{c.ID, c.Generation, c.Lifetime, c.Local.Owner}
			}
		}
		for i, n := range f.Required {
			if n != expected[n.Consumer] || i > 0 && bytes.Compare(f.Required[i-1].Consumer[:], n.Consumer[:]) >= 0 {
				return nil, fenceWhy(f, "required set differs from the consumers")
			}
			delete(expected, n.Consumer)
		}
		if len(expected) != 0 {
			return nil, fenceWhy(f, fmt.Sprintf("%d consumers need the address but are not required", len(expected)))
		}
		for i, p := range f.Closures {
			c, ok := s.Consumers[p.Consumer]
			if !ok || p.Target != id || p.Epoch != f.Epoch || p.At < f.At || !validReferenceClose(a.cluster, c, p) || i > 0 && bytes.Compare(f.Closures[i-1].Consumer[:], p.Consumer[:]) >= 0 {
				return nil, fenceWhy(f, "closure")
			}
			found := false
			for _, n := range f.Required {
				if n.Consumer == p.Consumer {
					found = true
				}
			}
			if !found {
				return nil, fenceWhy(f, "closure of a consumer that is not required")
			}
		}
		alloc, held := a.book.AllocationOf(t.Allocation.Endpoint, t.Allocation.Generation)
		if f.ReclaimedRevision == 0 {
			if !held || alloc != t.Allocation || f.OwnerClose != nil || f.Abandoned != 0 {
				return nil, fenceWhy(f, fmt.Sprintf("open fence: held %t, allocation same %t, owner close %t, abandoned %d", held, alloc == t.Allocation, f.OwnerClose != nil, f.Abandoned))
			}
		} else {
			if f.ReclaimedRevision <= f.Epoch || f.ReclaimedRevision > a.revision || held && alloc == t.Allocation {
				return nil, fenceWhy(f, fmt.Sprintf("reclaimed revision %d outside epoch %d..%d, or still held (%t)", f.ReclaimedRevision, f.Epoch, a.revision, held && alloc == t.Allocation))
			}
			if f.Abandoned != 0 {
				// A node cleanup stood for the closes; the control book
				// judged the record. Here only the shape is checked.
				if f.OwnerClose != nil {
					return nil, fenceWhy(f, "abandoned fence has an owner close")
				}
			} else if !a.referencesSettled(f) || f.OwnerClose == nil || !validAddressOwnerClose(a.cluster, f, *f.OwnerClose, f.OwnerClose.At) {
				return nil, fenceWhy(f, fmt.Sprintf("released fence: references settled %t, owner close %t", a.referencesSettled(f), f.OwnerClose != nil))
			}
		}
		out.Fences = append(out.Fences, ownReferenceRetirement(f))
	}
	slices.SortFunc(out.Scopes, func(a, b referenceScope) int { return strings.Compare(a.Scope, b.Scope) })
	slices.SortFunc(out.Consumers, func(a, b ReferenceConsumer) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	slices.SortFunc(out.Fences, func(a, b ReferenceRetirement) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	return out, ""
}

// fenceWhy names a fence by its allocation for a log line.
func fenceWhy(f ReferenceRetirement, why string) string {
	a := f.Target.Allocation
	return fmt.Sprintf("references: fence %s (%s generation %d endpoint %s): %s", hex.EncodeToString(f.ID[:8]), a.Address, a.Generation, a.Endpoint, why)
}
func compareMember(a, b ReferenceMember) int {
	x, y := ReferenceTargetID(ReferenceTarget{Source: a.Source}), ReferenceTargetID(ReferenceTarget{Source: b.Source})
	return bytes.Compare(x[:], y[:])
}
func validReferenceSource(s Source, cluster [32]byte) bool {
	return s.Cluster == cluster && id(s.Tenant) && id(s.Network) && id(s.Pool) && node(s.Node) && s.Owner != ([32]byte{}) && s.NetworkGeneration > 0 && s.Prefix.IsValid() && s.Prefix == s.Prefix.Masked() && s.Prefix.Contains(s.Gateway) && s.Gateway != s.Prefix.Addr() && s.MTU >= 1280 && s.MTU <= 65535
}
func idValidReferenceConsumer(c ReferenceConsumer) bool {
	if c.RouteClosed != nil && !validRouteClosed(c, *c.RouteClosed) {
		return false
	}
	if c.Dispatch != nil && !validRouteDispatch(c, *c.Dispatch) {
		return false
	}
	if c.Native != nil && c.Route == nil {
		return false
	}
	if len(c.UnsupportedDHCP) != 0 {
		return false
	}
	if c.Route != nil {
		return validRouteReference(c)
	}
	return id(c.Name) && validReferenceSource(c.Local, c.Local.Cluster) && c.Scope == "dns/"+dnsKey(c.Local.Tenant, c.Name)+"/"+fullPool(c.Local)
}
func decodeReferences(s *referenceSnapshot) (referenceState, error) {
	if s == nil {
		return referenceState{}, ErrLease
	}
	if s.Schema != 1 || len(s.Scopes) > maxRecords || len(s.Consumers) > maxRecords || len(s.Fences) > maxRecords {
		return referenceState{}, ErrLease
	}
	r := referenceState{Pins: s.Pins, Consumers: map[[32]byte]ReferenceConsumer{}, Scopes: map[string][32]byte{}, Floors: map[string]uint64{}, Fences: map[[32]byte]ReferenceRetirement{}}
	r.Pins.Active = slices.Clone(s.Pins.Active)
	for _, v := range s.Scopes {
		if _, dup := r.Floors[v.Scope]; dup {
			return r, ErrLease
		}
		r.Floors[v.Scope] = v.Floor
		if v.Consumer != ([32]byte{}) {
			r.Scopes[v.Scope] = v.Consumer
		}
	}
	for _, v := range s.Consumers {
		if _, dup := r.Consumers[v.ID]; dup {
			return r, ErrLease
		}
		r.Consumers[v.ID] = ownReferenceConsumer(v)
	}
	for _, v := range s.Fences {
		if _, dup := r.Fences[v.ID]; dup {
			return r, ErrLease
		}
		r.Fences[v.ID] = ownReferenceRetirement(v)
	}
	return r, nil
}
