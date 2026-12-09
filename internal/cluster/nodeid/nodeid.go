// SPDX-License-Identifier: Apache-2.0

// Package nodeid is a server's internal id: one 64-bit integer the cluster
// gives it when it is added (genesis or invite) and never gives again, not
// even after the server is removed. Every record that names a server holds
// its id; the server's name is only how people refer to it, resolved to
// the id of the live server of that name (devel/design/node-internal-id.md,
// Jay 2026-12-03 12:31–12:34 KST).
package nodeid

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strconv"
	"sync"
)

// Name is how people call a server (node.yaml name, sfcli and web
// input). It is its own type so that a name is never passed where an id
// is read, or the other way round, without a visible conversion: an id
// looked up in a name-keyed table broke every VPS join after the move to
// internal ids (lab iwtest1 2026-12-05, #1607). Its JSON and YAML form is
// the plain string, so no stored record changes.
type Name string

// String is the name itself.
func (n Name) String() string { return string(n) }

// ID is a server's internal id. 0 is no server.
type ID uint64

// String is the id's text: 16 lowercase hex digits. Records, Raft server
// ids and object keys hold this text (a JSON number would lose precision
// past 2^53 in the web).
func (i ID) String() string {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(i))
	return hex.EncodeToString(b[:])
}

// Parse reads an id's text. Only the exact 16-digit form is an id.
func Parse(s string) (ID, bool) {
	if !Text(s) {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 16, 64)
	if err != nil || v == 0 {
		return 0, false
	}
	return ID(v), true
}

// Text reports whether s is in the id's text form (16 lowercase hex
// digits, not all zero).
func Text(s string) bool {
	if len(s) != 16 {
		return false
	}
	zero := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
		zero = zero && c == '0'
	}
	return !zero
}

// Derive is the id of the server added by join operation joinID (or
// "genesis") in cluster: the same on every replica, so a reducer can give
// it without a random draw. A clash with an id already given is refused
// by the caller, never resolved by drawing again.
func Derive(cluster [32]byte, joinID string) ID {
	h := sha256.New()
	h.Write([]byte("sfc-node-id-1\x00"))
	h.Write(cluster[:])
	h.Write([]byte(joinID))
	v := binary.BigEndian.Uint64(h.Sum(nil))
	if v == 0 {
		v = 1
	}
	return ID(v)
}

// labels is the process's id → name table for logs, kept from the last
// membership directory this process read.
var labels struct {
	sync.Mutex
	revision uint64
	names    map[string]string
}

// Remember keeps the names of membership revision for Label; names is
// called only when revision moved.
func Remember(revision uint64, names func() map[string]string) {
	labels.Lock()
	defer labels.Unlock()
	if revision == 0 || revision == labels.revision && labels.names != nil {
		return
	}
	labels.revision, labels.names = revision, names()
}

// Label is how a log names server id: "name(first 8 digits)", or the
// reference as it is when it is not an id or its name is not known.
func Label(id string) string {
	if !Text(id) {
		return id
	}
	labels.Lock()
	name := labels.names[id]
	labels.Unlock()
	if name == "" || name == id {
		return id
	}
	return name + "(" + id[:8] + ")"
}
