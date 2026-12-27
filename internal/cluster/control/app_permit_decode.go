// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"sync"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
)

// Only read-only runtime/permit/planning/projection/validation paths may borrow
// this view. Apps gives reducers an owned metadata copy. Returned
// results must own their mutable fields and never publish borrowed Apps
// internals. A single entry bounds retained data;
// eviction changes cost, never authority. No permit or state-dependent grant
// is retained here.
type permitAppsDecode struct {
	policy   [32]byte
	revision uint64
	raw      []byte
	apps     Apps
	current  atomic.Pointer[permitAppsCurrent]
	// revisions is each row's Inventory revision at decode, kept only under
	// SFC_VALIDATE=shadow (shadowBorrowedApps).
	revisions map[string]uint64
}

// Structural validation is a pure function of these exact committed inputs.
// This record contains no caller, permit, clock, current role or native result.
// Keep one success only.
type permitAppsCurrent struct {
	genesis config.Peer
	// pass holds the marks of permitAppsCurrentInputs: the same marks mean
	// the same catalog and volumes, so the recheck is skipped. Raft entries
	// that change neither (most of a deploy) skip it.
	pass validatePass
}

// permitAppsCurrentInputs are the object prefixes validatePermitAppsCurrent
// reads: the catalog (tenants, users) and, for move origins, the volumes
// view. Under SFC_VALIDATE=shadow every recheck runs on a recording State
// and panics on a read outside them.
var permitAppsCurrentInputs = validateCheck{name: "apps-current", inputs: []string{"control/access", "control/members", "control/volumes", "workload/volume"}}

var permitAppsDecoded atomic.Pointer[permitAppsDecode]

// permitAppsOlderCount is how many earlier decodes are kept beside the
// latest. Callers read the book of different states at once (a reconcile pass
// holds the state it started on while the FSM applies later entries and reads
// the state before and after each): one entry would be replaced by every
// alternate call and the whole book decoded again each time.
const permitAppsOlderCount = 2

var (
	permitAppsOlderMu sync.Mutex
	permitAppsOlder   []*permitAppsDecode // the most recent last
)

// matchesApps reports whether d is the decode of exactly this book.
func (d *permitAppsDecode) matchesApps(id [32]byte, revision uint64, raw []byte) bool {
	return d != nil && d.policy == id && d.revision == revision && sameBytes(d.raw, raw)
}

// findOlderApps returns an earlier decode of this book and makes it the
// latest one again; the decode it replaces moves to the older ones.
func findOlderApps(id [32]byte, revision uint64, raw []byte) *permitAppsDecode {
	permitAppsOlderMu.Lock()
	defer permitAppsOlderMu.Unlock()
	for i := len(permitAppsOlder) - 1; i >= 0; i-- {
		if d := permitAppsOlder[i]; d.matchesApps(id, revision, raw) {
			permitAppsOlder = append(permitAppsOlder[:i], permitAppsOlder[i+1:]...)
			replaceLatestApps(d)
			return d
		}
	}
	return nil
}

// replaceLatestApps makes d the latest decode. The one it replaces stays among
// the older ones, which hold at most permitAppsOlderCount.
func replaceLatestApps(d *permitAppsDecode) {
	if prior := permitAppsDecoded.Swap(d); prior != nil && prior != d {
		permitAppsOlder = append(permitAppsOlder, prior)
		if len(permitAppsOlder) > permitAppsOlderCount {
			permitAppsOlder[0] = nil
			permitAppsOlder = permitAppsOlder[1:]
		}
	}
}

// resetPermitAppsDecodes drops every kept decode (tests).
func resetPermitAppsDecodes() {
	permitAppsOlderMu.Lock()
	permitAppsOlder = nil
	permitAppsOlderMu.Unlock()
	permitAppsDecoded.Store(nil)
}

// ReadApps returns checked metadata for read-only runtime scheduling. Its
// exported accessors return owned mutable outputs. The interpretation may be
// shared, so control reducers must use Apps instead. This grants no authority:
// actual work still needs the current quorum permit and native checks.
func (p Policy) ReadApps(s state.State) (Apps, error) {
	return p.readOnlyApps(s)
}

func (p Policy) readOnlyApps(s state.State) (Apps, error) {
	// Even a hit must verify the current root, every part, and the digest.
	raw, revision, err := readCheckpointShared(s, AppsKey, p.Cluster, p.TrustRoot)
	if err != nil || len(raw) > maxAppCheckpoint {
		return Apps{}, ErrCatalog
	}
	if raw == nil {
		return p.emptyApps(), nil
	}
	id := p.ID()
	cached := permitAppsDecoded.Load()
	if !cached.matchesApps(id, revision, raw) {
		cached = findOlderApps(id, revision, raw)
	}
	if cached != nil {
		// Compare every current structural input, including state outside Apps.
		if err := cached.validateCurrent(p, s); err != nil {
			return Apps{}, err
		}
		if cached.revisions != nil {
			shadowBorrowedApps(cached)
		}
		return cached.apps, nil
	}
	a, err := p.decodeApps(s, raw, revision)
	if err != nil {
		return Apps{}, err
	}
	decoded := &permitAppsDecode{policy: id, revision: revision, raw: raw, apps: a}
	if validateMode() == validateShadow {
		decoded.revisions = map[string]uint64{}
		for key, entry := range a.entries {
			decoded.revisions[key] = entry.Inventory.Revision()
		}
	}
	// decodeApps already checked the same structural dependencies.
	decoded.current.Store(&permitAppsCurrent{p.Genesis, permitAppsCurrentInputs.pass(s, [32]byte{})})
	permitAppsOlderMu.Lock()
	replaceLatestApps(decoded)
	permitAppsOlderMu.Unlock()
	return a, nil
}

func (d *permitAppsDecode) validateCurrent(p Policy, s state.State) error {
	pass := permitAppsCurrentInputs.pass(s, [32]byte{})
	if current := d.current.Load(); current != nil && current.genesis == p.Genesis && current.pass.same(pass) {
		return nil
	}
	if validateMode() == validateShadow {
		log := &state.ReadLog{}
		err := p.validatePermitAppsCurrent(s.Recording(log), d.apps)
		if read := permitAppsCurrentInputs.undeclared(log); read != "" {
			panic("apps recheck read undeclared " + read)
		}
		if err != nil {
			return err
		}
	} else if err := p.validatePermitAppsCurrent(s, d.apps); err != nil {
		return err
	}
	d.current.Store(&permitAppsCurrent{p.Genesis, pass})
	return nil
}

func (p Policy) validatePermitAppsCurrent(s state.State, a Apps) error {
	c, err := p.Catalog(s)
	if err != nil {
		return err
	}
	for _, upload := range a.uploads {
		_, tenant := c.Tenant(upload.Tenant)
		_, user := c.User(upload.User)
		if !tenant || !user {
			return ErrCatalog
		}
	}
	for _, entry := range a.entries {
		_, tenant := c.Tenant(entry.Inventory.Scope().Tenant)
		_, user := c.User(entry.Origin.Session.User)
		if !tenant || !user {
			return ErrCatalog
		}
	}
	return p.validateMoveAppOrigins(s, a)
}

// shadowBorrowedApps panics when the shared decoded Apps no longer has the
// rows and Inventory revisions it was decoded with: some borrower changed
// it in place (every Inventory change clones and raises its revision).
// Tests only (SFC_VALIDATE=shadow).
func shadowBorrowedApps(d *permitAppsDecode) {
	if len(d.apps.entries) != len(d.revisions) {
		panic("a borrower changed the shared apps entries")
	}
	for key, entry := range d.apps.entries {
		if revision, ok := d.revisions[key]; !ok || revision != entry.Inventory.Revision() {
			panic("a borrower changed the shared apps entry " + key)
		}
	}
}

// sameBytes is bytes.Equal with the shared-slice case answered by identity.
func sameBytes(a, b []byte) bool {
	if len(a) == len(b) && len(a) > 0 && &a[0] == &b[0] {
		return true
	}
	return bytes.Equal(a, b)
}
