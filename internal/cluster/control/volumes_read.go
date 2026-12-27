// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// volumesReadInputs are the object prefixes Policy.Volumes reads: its own
// checkpoint, the catalog it is checked against (tenants, users, node keys)
// and the native volume rows the original-storage check counts. They are the
// inputs of the "volumes" validation stage; under SFC_VALIDATE=shadow every
// decode runs on a recording State and panics on a read outside them.
var volumesReadInputs = validateCheck{name: "volumes-read", inputs: []string{"control/access", "control/members", VolumesKey, "workload/volume"}}

// readVolumes is the one decoded and checked volume book a read-only caller
// shares. The book is a pure function of the policy and the objects named by
// volumesReadInputs, so the same object marks mean the same book.
type readVolumes struct {
	policy  [32]byte
	genesis config.Peer
	pass    validatePass
	book    Volumes
}

var (
	volumesRead    atomic.Pointer[readVolumes]
	volumesDecoded atomic.Uint64 // decodes behind volumesRead (tests)
)

// readOnlyVolumes is Policy.Volumes for a caller that only reads the result:
// it returns the book decoded for the current objects, shared by every such
// caller, and decodes again only when a prefix of volumesReadInputs changed.
// The returned book and everything in it are shared and must not be changed
// or published: a caller that changes the book, or hands a row out, uses
// Policy.Volumes or copies what it hands out (cloneNative).
func (p Policy) readOnlyVolumes(s state.State) (Volumes, error) {
	pass := volumesReadInputs.pass(s, [32]byte{})
	id := p.ID()
	if c := volumesRead.Load(); c != nil && c.policy == id && c.genesis == p.Genesis && c.pass.same(pass) {
		return c.book, nil
	}
	var book Volumes
	var err error
	if validateMode() == validateShadow {
		log := &state.ReadLog{}
		book, err = p.Volumes(s.Recording(log))
		if read := volumesReadInputs.undeclared(log); read != "" {
			panic("volumes decode read undeclared " + read)
		}
	} else {
		book, err = p.Volumes(s)
	}
	volumesDecoded.Add(1)
	if err != nil {
		// A refusal is not kept: the next read decides again.
		return book, err
	}
	volumesRead.Store(&readVolumes{id, p.Genesis, pass, book})
	return book, nil
}

// cloneNative is a native volume row that shares nothing with the book.
func cloneNative(n volumes.NativeReady) volumes.NativeReady {
	n.Signature = append([]byte(nil), n.Signature...)
	if n.Fixed != nil {
		// Its directories hold byte slices: copy through the encoding, as
		// the published copies of a row always were.
		raw, _ := json.Marshal(n.Fixed)
		var fixed nodestorage.FixedDirectory
		_ = json.Unmarshal(raw, &fixed)
		n.Fixed = &fixed
	}
	return n
}
