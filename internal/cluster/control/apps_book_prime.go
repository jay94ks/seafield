// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/json"
	"slices"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/deployment"
)

// Every app command wrote the apps book and the next reader then parsed all
// of it again (canonical: Decode + Marshal + compare, 130ms for a 15MiB book
// on a dev machine) although the writer had just built it from decoded parts.
// decodeAppsBookByRow is a pure function of the stored bytes, so the writer
// remembers the exact bytes it produced with their decoded rows; a reader of
// the same bytes takes them instead of parsing. Only the last written book is
// kept. Under test and SFC_VALIDATE=shadow every primed book is compared with
// the parse of the same bytes.
type primedBook struct {
	raw  []byte
	disk appCheckpoint // Apps are the decoded rows, as canonicalAppRow gives them
	rows []json.RawMessage
}

var primedBooks atomic.Pointer[primedBook]

// appBookPrime turns priming off for the timing comparison in tests.
var appBookPrime = true

func rowRaw(rows []json.RawMessage, i int) json.RawMessage {
	if rows == nil {
		return nil
	}
	return rows[i]
}

func cloneUploads(in []deployment.Upload) []deployment.Upload {
	out := slices.Clone(in)
	for i := range out {
		out[i].Parts = slices.Clone(out[i].Parts)
		for j, part := range out[i].Parts {
			out[i].Parts[j] = bytes.Clone(part)
		}
	}
	return out
}

// primeWrittenBook remembers raw (which must not be changed by the caller)
// with its rows. raws[i] is the stored bytes of disk.Apps[i] when it is
// reused from the previous book (disk.Apps[i] is then its decoded form), else
// nil.
func primeWrittenBook(disk appCheckpoint, raws []json.RawMessage, raw []byte) {
	if !appBookPrime || len(disk.Apps) == 0 || len(raws) != len(disk.Apps) {
		return
	}
	rows := make([]json.RawMessage, len(raws))
	decoded := make([]appRow, len(raws))
	for i, r := range raws {
		if r == nil {
			var err error
			if r, err = json.Marshal(disk.Apps[i]); err != nil {
				return
			}
			row, ok := canonicalAppRow(r)
			if !ok {
				return
			}
			decoded[i] = row
		} else {
			decoded[i] = disk.Apps[i]
		}
		rows[i] = r
	}
	off := bytes.Index(raw, rows[0])
	if off < 0 {
		return
	}
	for i, r := range rows {
		end := off + len(r)
		if end >= len(raw) || !bytes.Equal(raw[off:end], r) || raw[end] != ',' && raw[end] != ']' {
			if appRowReuseVerify {
				panic("control: apps book rows are not the written bytes")
			}
			return
		}
		rows[i] = raw[off:end]
		off = end + 1
	}
	primed := disk
	primed.Apps = decoded
	primed.Uploads = cloneUploads(disk.Uploads)
	if appRowReuseVerify {
		fresh, freshRows, ok := parseAppsBookByRow(raw)
		a, errA := json.Marshal(fresh)
		b, errB := json.Marshal(primed)
		if !ok || errA != nil || errB != nil || !bytes.Equal(a, b) || len(freshRows) != len(rows) {
			panic("control: primed apps book differs from its parse")
		}
		for i := range rows {
			if !bytes.Equal(rows[i], freshRows[i]) {
				panic("control: primed apps row differs from its parse")
			}
		}
	}
	primedBooks.Store(&primedBook{raw: raw, disk: primed, rows: rows})
}
