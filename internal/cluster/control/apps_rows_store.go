// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// The apps book is stored as a small root and one checkpoint per app
// (devel/design/apps-per-key.md):
//
//	control/apps                         the root: shared parts and the app keys
//	control/apps/<digest>/<i>            blob parts of the root's skeleton
//	control/apps/app/<tenant>/<app>      the row of one app (a checkpoint)
//	control/apps/app/<tenant>/<app>/...  blob parts of that row
//
// A command rewrites the root (its Revision is the CAS number every report
// carries) and the rows it changed. A command that changes no row and no
// shared part writes nothing: the root keeps its bytes and its revision
// (R14). A row is a checkpoint like any book, so its unchanged parts keep
// their blobs.
const appRowPrefix = AppsKey + "/app/"

// appRowKey is the key of one app's row; key is appKey(tenant, app).
func appRowKey(key string) string { return appRowPrefix + key }

// checkpointForeign reports whether k, under the checkpoint root, belongs to
// another checkpoint stored below it: the rows of the apps book.
func checkpointForeign(root, k string) bool {
	return root == AppsKey && strings.HasPrefix(k, appRowPrefix)
}

// appRoot is the stored root of the apps book.
type appRoot struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Uploads  []deployment.Upload
	// Keys are the apps of the book, ascending (appKey).
	Keys     []string
	Bindings json.RawMessage    `json:",omitempty"`
	Sources  []AppBindingSource `json:",omitempty"`
	Network  json.RawMessage    `json:",omitempty"`
}

const appRootSchema = 2

// maxAppRow bounds one app's stored row.
const maxAppRow = 8 << 20

// appRootRead is the verified root of a stored apps book.
type appRootRead struct {
	root appRoot
	raw  []byte
}

// readAppsRoot reads the root of the stored book: nil root and raw when no
// book was ever written. Every row object must be reachable from the root.
func (p Policy) readAppsRoot(s state.State) (appRootRead, uint64, error) {
	raw, revision, err := readCheckpointShared(s, AppsKey, p.Cluster, p.TrustRoot)
	if err != nil || len(raw) > maxAppCheckpoint {
		return appRootRead{}, 0, ErrCatalog
	}
	if raw == nil {
		for k, o := range s.RangeObjects(appRowPrefix) {
			if o.Present {
				return appRootRead{}, 0, fmt.Errorf("%w: row %s without a root", ErrCatalog, k)
			}
		}
		return appRootRead{}, 0, nil
	}
	var root appRoot
	if canonical(raw, &root) != nil || root.Schema != appRootSchema || root.Cluster != p.Cluster || root.Revision != revision || revision == 0 || len(root.Uploads) > maxAppUploads || len(root.Keys) > maxApps || !slices.IsSorted(root.Keys) || len(slices.Compact(slices.Clone(root.Keys))) != len(root.Keys) {
		return appRootRead{}, 0, invariantFailure("book-header")
	}
	return appRootRead{root, raw}, revision, nil
}

// strayRow names a row object that no key of the root lists, or "".
func strayRow(s state.State, keys []string) string {
	for k, o := range s.RangeObjects(appRowPrefix) {
		if !o.Present {
			continue
		}
		rest := strings.SplitN(strings.TrimPrefix(k, appRowPrefix), "/", 3)
		if len(rest) < 2 || !slices.Contains(keys, rest[0]+"/"+rest[1]) {
			return k
		}
	}
	return ""
}

// readAppRow reads the stored row of one app.
func (p Policy) readAppRow(s state.State, key string, rootRevision uint64) (json.RawMessage, error) {
	raw, revision, err := readCheckpointShared(s, appRowKey(key), p.Cluster, p.TrustRoot)
	if err != nil || raw == nil || len(raw) > maxAppRow || revision > rootRevision {
		return nil, invariantFailure("row-missing app=" + key)
	}
	return raw, nil
}

// appBookWrite is what one commit stores: the root, and the rows it changed
// or removed.
type appBookWrite struct {
	Root appRoot
	// Rows are the stored bytes of every app of the book; Changed names the
	// ones that differ from the committed book.
	Rows    map[string]json.RawMessage
	Changed []string
	Removed []string
}

// bytes is the root followed by the rows in key order: one comparable form
// of what a commit would store (tests, and the bound on a book).
func (w appBookWrite) bytes() []byte {
	out, _ := json.Marshal(w.Root)
	for _, key := range w.Root.Keys {
		out = append(out, w.Rows[key]...)
	}
	return out
}

// writes are the objects the commit writes (nil deletes). The module step of
// a reduction on the apps key requires its root in the writes, so force writes
// the root (with the next revision) even when nothing changed; a patch from
// another book passes false and writes nothing for an unchanged book.
func (p Policy) writeAppsBook(s state.State, w appBookWrite, previousRoot []byte, force bool) (map[string][]byte, state.Code) {
	rootRaw, err := json.Marshal(w.Root)
	if err != nil {
		return nil, state.Invalid
	}
	writes := map[string][]byte{}
	for _, key := range w.Changed {
		more, code := writeCheckpoint(s, appRowKey(key), p.Cluster, p.TrustRoot, w.Root.Revision, w.Rows[key])
		if code != state.Applied {
			return nil, code
		}
		for k, v := range more {
			writes[k] = v
		}
	}
	for _, key := range w.Removed {
		rowKey := appRowKey(key)
		refs, err := storedRefs(s, rowKey)
		if err != nil {
			return nil, state.Invalid
		}
		for ref := range refs {
			digest, length, _ := parseBlobRef(ref)
			for i := 0; i < blobParts(length); i++ {
				writes[blobPartKey(rowKey, digest, i)] = nil
			}
		}
		writes[rowKey] = nil
	}
	if !force && len(writes) == 0 && previousRoot != nil {
		// Nothing but the revision could differ: compare the root with the
		// committed one at the committed revision.
		same := w.Root
		same.Revision--
		if again, err := json.Marshal(same); err == nil && bytes.Equal(again, previousRoot) {
			return map[string][]byte{}, state.Applied
		}
	}
	more, code := writeCheckpoint(s, AppsKey, p.Cluster, p.TrustRoot, w.Root.Revision, rootRaw)
	if code != state.Applied {
		return nil, code
	}
	for k, v := range more {
		writes[k] = v
	}
	return writes, state.Applied
}
