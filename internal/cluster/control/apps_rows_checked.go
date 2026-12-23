// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// The apps book is one checkpoint that every app command rewrites, so every
// node decoded and checked every app's row on each apply although a command
// changes one app (devel/design/incremental-validation.md 3.2, S2). A row's
// own checks (decode, origin signature, operation, claims, metadata, local
// grant, delivery without an upload) read only the row's bytes and the
// Policy, so a row whose exact bytes passed them under the same Policy
// passes them again. appRowsChecked keeps those rows; decodeApps still runs
// the checks that read the catalog, the order of rows and the uploads.

// appCheckpointRows is appCheckpoint with each app row kept as its stored
// bytes. A book is canonical exactly when this header form is canonical and
// every row is: the row bytes are then what Marshal writes for the row, so
// the header re-encodes to the same bytes as the whole book would.
type appCheckpointRows struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Uploads  []deployment.Upload
	Apps     []json.RawMessage
	Bindings json.RawMessage    `json:",omitempty"`
	Sources  []AppBindingSource `json:",omitempty"`
	Network  json.RawMessage    `json:",omitempty"`
}

// decodeAppsBookByRow is canonical(raw, &appCheckpoint) row by row. A row
// whose bytes were already decoded canonically is taken from the memo.
func decodeAppsBookByRow(raw []byte) (appCheckpoint, []json.RawMessage, bool) {
	if pb := primedBooks.Load(); pb != nil && bytes.Equal(pb.raw, raw) {
		// The writer of these exact bytes already holds them decoded.
		disk := pb.disk
		disk.Apps = slices.Clone(disk.Apps)
		disk.Uploads = cloneUploads(disk.Uploads)
		return disk, pb.rows, true
	}
	return parseAppsBookByRow(raw)
}

func parseAppsBookByRow(raw []byte) (appCheckpoint, []json.RawMessage, bool) {
	var parts appCheckpointRows
	if canonical(raw, &parts) != nil {
		return appCheckpoint{}, nil, false
	}
	disk := appCheckpoint{Schema: parts.Schema, Cluster: parts.Cluster, Revision: parts.Revision, Uploads: parts.Uploads, Bindings: parts.Bindings, Sources: parts.Sources, Network: parts.Network}
	if parts.Apps != nil {
		disk.Apps = make([]appRow, len(parts.Apps))
	}
	for i, rowRaw := range parts.Apps {
		row, ok := canonicalAppRow(rowRaw)
		if !ok {
			return appCheckpoint{}, nil, false
		}
		disk.Apps[i] = row
	}
	return disk, parts.Apps, true
}

func canonicalAppRow(raw []byte) (appRow, bool) {
	key := sha256.Sum256(raw)
	if row, ok := appRowsDecoded.get(key); ok {
		return row, true
	}
	var row appRow
	if canonical(raw, &row) != nil {
		return appRow{}, false
	}
	appRowsDecoded.put(key, row)
	return row, true
}

// appRowMemoKey is the key of a checked row: the Policy and the row's sum.
func appRowMemoKey(policy, sum [32]byte) [32]byte {
	return sha256.Sum256(append(policy[:], sum[:]...))
}

// rowMemo maps exact bytes to a value that is never changed after it is
// stored. Only successes are stored; losing an entry only costs work. Every
// app command stores a new form of its app's row, and a decoded row is large,
// so a decode of the book calls retain: only the rows of that book and of the
// book retained before it stay (an apply reads the book before and after its
// command).
type rowMemo[T any] struct {
	mu    sync.Mutex
	m     map[[32]byte]T
	books [2]map[[32]byte]struct{}
}

func (r *rowMemo[T]) get(key [32]byte) (T, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.m[key]
	return v, ok
}

func (r *rowMemo[T]) put(key [32]byte, v T) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil || len(r.m) >= 4*maxApps {
		r.m = map[[32]byte]T{}
	}
	r.m[key] = v
}

// retain drops every row that is neither in keys, the rows of the book just
// decoded, nor in the other book retained last.
func (r *rowMemo[T]) retain(keys map[[32]byte]struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case maps.Equal(r.books[0], keys):
	case maps.Equal(r.books[1], keys):
		r.books[0], r.books[1] = r.books[1], r.books[0]
	default:
		r.books[0], r.books[1] = keys, r.books[0]
	}
	maps.DeleteFunc(r.m, func(key [32]byte, _ T) bool {
		_, now := r.books[0][key]
		_, before := r.books[1][key]
		return !now && !before
	})
}

func (r *rowMemo[T]) forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m, r.books = nil, [2]map[[32]byte]struct{}{}
}

// appRowsDecoded holds rows decoded canonically. The values are read only:
// decodeApps copies the row into its own appEntry fields and never changes
// the row.
var appRowsDecoded rowMemo[appRow]

// appRowsChecked holds the entry of a row that passed every check that
// reads only the row, keyed by appRowMemoKey. Entries are shared by the
// borrowed Apps views that hold them, like the single decoded book in
// permitAppsDecoded: nobody changes a borrowed entry, and Apps.owned copies.
var appRowsChecked rowMemo[appEntry]

// shadowDecodeApps decodes the book both ways and panics when they differ.
func (p Policy) shadowDecodeApps(s state.State, raw []byte, revision uint64) (Apps, error) {
	memo, memoErr := p.decodeAppsWith(s, raw, revision, true)
	full, fullErr := p.decodeAppsWith(s, raw, revision, false)
	appsShadowCompared.Add(1)
	if fmt.Sprint(memoErr) != fmt.Sprint(fullErr) {
		panic(fmt.Sprintf("apps book decode differs: by row %v, whole %v", memoErr, fullErr))
	}
	if fullErr == nil {
		if why := sameApps(memo, full); why != "" {
			panic("apps book decode differs: " + why)
		}
	}
	return memo, memoErr
}

var appsShadowCompared atomic.Int64

func sameApps(a, b Apps) string {
	if a.Revision != b.Revision || !slices.Equal(slices.Sorted(maps.Keys(a.entries)), slices.Sorted(maps.Keys(b.entries))) {
		return "rows"
	}
	for key, x := range a.entries {
		y := b.entries[key]
		xi, err1 := x.Inventory.Encode()
		yi, err2 := y.Inventory.Encode()
		xm, err3 := json.Marshal(x)
		ym, err4 := json.Marshal(y)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil || !bytes.Equal(xi, yi) || !bytes.Equal(xm, ym) || (x.Delivery == nil) != (y.Delivery == nil) {
			return "row " + key
		}
		if x.Delivery != nil {
			xd, err1 := x.Delivery.Encode()
			yd, err2 := y.Delivery.Encode()
			if err1 != nil || err2 != nil || !bytes.Equal(xd, yd) {
				return "row " + key + " delivery"
			}
		}
	}
	return ""
}
