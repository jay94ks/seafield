// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The apps book is one checkpoint that every app command rewrites, so every
// node decoded and checked every app's row on each apply although a command
// changes one app (devel/design/incremental-validation.md 3.2, S2). A row's
// own checks (decode, origin signature, operation, claims, metadata, local
// grant, delivery without an upload) read only the row's bytes and the
// Policy, so a row whose exact bytes passed them under the same Policy
// passes them again. appRowsChecked keeps those rows; decodeApps still runs
// the checks that read the catalog, the order of rows and the uploads.

func canonicalAppRow(app string, raw []byte) (appRow, bool) {
	key := sha256.Sum256(raw)
	if row, ok := appRowsDecoded.get(app, key); ok {
		return row, true
	}
	var row appRow
	if canonical(raw, &row) != nil {
		return appRow{}, false
	}
	appRowsDecoded.put(app, key, row)
	return row, true
}

func appRowMemoKey(policy [32]byte, raw []byte) [32]byte {
	h := sha256.New()
	h.Write(policy[:])
	h.Write(raw)
	return [32]byte(h.Sum(nil))
}

// formsPerApp is how many decoded forms of one app's row a memo keeps: the
// current book's and the previous one's (a reader still on the older book, or
// a command that is about to replace the row, finds its form). This bound does
// not depend on how many steps a deploy takes.
const formsPerApp = 2

// formMemo is a memo from exact bytes to a value that is never changed after
// it is stored, kept per app and bounded to formsPerApp forms of each app,
// newest first. Only successes are stored; dropping anything only costs work.
type formMemo[T any] struct {
	mu sync.Mutex
	m  map[string][]memoForm[T]
}

type memoForm[T any] struct {
	key [32]byte
	v   T
}

func (r *formMemo[T]) get(app string, key [32]byte) (T, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, f := range r.m[app] {
		if f.key == key {
			return f.v, true
		}
	}
	var zero T
	return zero, false
}

func (r *formMemo[T]) put(app string, key [32]byte, v T) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[string][]memoForm[T]{}
	}
	forms := r.m[app]
	if i := slices.IndexFunc(forms, func(f memoForm[T]) bool { return f.key == key }); i >= 0 {
		forms = slices.Delete(forms, i, i+1)
	}
	forms = append([]memoForm[T]{{key, v}}, forms...)
	if len(forms) > formsPerApp {
		clear(forms[formsPerApp:])
		forms = forms[:formsPerApp]
	}
	r.m[app] = forms
}

// retain drops the apps that are not live (a deleted app's forms) so the memo
// never holds more than formsPerApp forms of each live app.
func (r *formMemo[T]) retain(live []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for app := range r.m {
		if !slices.Contains(live, app) {
			delete(r.m, app)
		}
	}
}

// count is the number of forms held (tests).
func (r *formMemo[T]) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, forms := range r.m {
		n += len(forms)
	}
	return n
}

func (r *formMemo[T]) forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m = nil
}

// appRowsDecoded holds rows decoded canonically. The values are read only:
// decodeApps copies the row into its own appEntry fields and never changes
// the row.
var appRowsDecoded formMemo[appRow]

// appRowsChecked holds the entry of a row that passed every check that
// reads only the row, keyed by appRowMemoKey. Entries are shared by the
// borrowed Apps views that hold them, like the single decoded book in
// permitAppsDecoded: nobody changes a borrowed entry, and Apps.owned copies.
var appRowsChecked formMemo[appEntry]

// retainAppForms drops every memo's forms (and the remembered stored refs of the
// row) of apps that are no longer in the book, called after a book decodes.
func retainAppForms(live []string) {
	appRowsDecoded.retain(live)
	appRowsChecked.retain(live)
	inventoryMemo.retain(live)
	storedRefsRead.retainRows(live)
}

// shadowDecodeApps decodes the book both ways and panics when they differ.
func (p Policy) shadowDecodeApps(s state.State, rd appRootRead, revision uint64, prev *permitAppsDecode) (Apps, error) {
	memo, memoErr := p.decodeAppsWith(s, rd, revision, true, prev)
	full, fullErr := p.decodeAppsWith(s, rd, revision, false, nil)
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
	if a.Revision != b.Revision || !slices.Equal(slices.Sorted(a.keys()), slices.Sorted(b.keys())) {
		return "rows"
	}
	for key, x := range a.each() {
		y := b.entry(key)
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
