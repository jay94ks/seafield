// SPDX-License-Identifier: Apache-2.0

package state

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"

	iradix "github.com/hashicorp/go-immutable-radix"
)

var ErrSnapshot = errors.New("invalid shared state snapshot")

type objectRow struct {
	Key                  string
	Revision, Generation uint64
	Value                []byte
	Present              bool
}
type principalRow struct {
	Actor     string
	Principal principal
}
type receiptRow struct {
	Actor, ID string
	Digest    [32]byte
	Result    Result
}
type snapshot struct {
	Schema       uint8
	Index        uint64
	Objects      []objectRow
	Principals   []principalRow
	Receipts     []receiptRow
	Window       *moduleWindow      `json:",omitempty"`
	Reports      []reportReceiptRow `json:",omitempty"`
	ReportFloors []reportFloorRow   `json:",omitempty"`
}

// Encode excludes every node-local journal, key and native resource. Sorted rows
// give an unambiguous artifact; this is a snapshot checksum, not a hash chain.
func rows(s State) snapshot {
	d := rowsWithoutObjects(s)
	s.objects.walk("", func(k string, v Object) bool {
		d.Objects = append(d.Objects, objectRow{k, v.Revision, v.Generation, []byte(v.Value), v.Present})
		return true
	})
	return d
}

// rowsWithoutObjects is every canonical row except the objects, which
// EncodeTo streams from the tree instead of copying all of them first.
func rowsWithoutObjects(s State) snapshot {
	d := snapshot{Schema: 1, Index: s.index, Window: s.window}
	d.Reports, d.ReportFloors = reportRows(s)
	for k, v := range s.principals {
		d.Principals = append(d.Principals, principalRow{k, v})
	}
	s.requests.walk("", func(k string, v receipt) bool {
		key, _ := parseRequestKey(k)
		d.Receipts = append(d.Receipts, receiptRow{key.actor, key.id, v.digest, v.result})
		return true
	})
	sort.Slice(d.Principals, func(i, j int) bool { return d.Principals[i].Actor < d.Principals[j].Actor })
	sort.Slice(d.Receipts, func(i, j int) bool {
		a, b := d.Receipts[i], d.Receipts[j]
		return a.Actor < b.Actor || a.Actor == b.Actor && a.ID < b.ID
	})
	return d
}

// EncodeTo streams canonical rows. Wire receive budgets belong to the caller;
// serialization must never impose a hidden limit on committed database state.
func EncodeTo(w io.Writer, s State) error {
	d := rowsWithoutObjects(s)
	if _, err := fmt.Fprintf(w, `{"Schema":1,"Index":%d,"Objects":`, d.Index); err != nil {
		return err
	}
	if err := writeObjects(w, s); err != nil {
		return err
	}
	if _, err := io.WriteString(w, `,"Principals":`); err != nil {
		return err
	}
	if err := writeRows(w, d.Principals); err != nil {
		return err
	}
	if _, err := io.WriteString(w, `,"Receipts":`); err != nil {
		return err
	}
	if err := writeRows(w, d.Receipts); err != nil {
		return err
	}
	if d.Window != nil {
		b, err := json.Marshal(d.Window)
		if err != nil {
			return err
		}
		if _, err = io.WriteString(w, `,"Window":`+string(b)); err != nil {
			return err
		}
	}
	if len(d.Reports) != 0 {
		if _, err := io.WriteString(w, `,"Reports":`); err != nil {
			return err
		}
		if err := writeRows(w, d.Reports); err != nil {
			return err
		}
	}
	if len(d.ReportFloors) != 0 {
		if _, err := io.WriteString(w, `,"ReportFloors":`); err != nil {
			return err
		}
		if err := writeRows(w, d.ReportFloors); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, `}`)
	return err
}

// writeObjects writes the objects exactly as writeRows would write the
// slice rows(s) builds, one row at a time: no copy of the whole state is held.
func writeObjects(w io.Writer, s State) error {
	first := true
	var failed error
	s.objects.walk("", func(k string, v Object) bool {
		prefix := ","
		if first {
			prefix = "["
		}
		b, err := json.Marshal(objectRow{k, v.Revision, v.Generation, []byte(v.Value), v.Present})
		if err == nil {
			_, err = io.WriteString(w, prefix)
		}
		if err == nil {
			var n int
			if n, err = w.Write(b); err == nil && n != len(b) {
				err = io.ErrShortWrite
			}
		}
		if err != nil {
			failed = err
			return false
		}
		first = false
		return true
	})
	if failed != nil {
		return failed
	}
	if first {
		_, err := io.WriteString(w, "null")
		return err
	}
	_, err := io.WriteString(w, "]")
	return err
}
func writeRows[T any](w io.Writer, rows []T) error {
	if rows == nil {
		_, err := io.WriteString(w, "null")
		return err
	}
	if _, err := io.WriteString(w, "["); err != nil {
		return err
	}
	for i, row := range rows {
		if i > 0 {
			if _, err := io.WriteString(w, ","); err != nil {
				return err
			}
		}
		b, err := json.Marshal(row)
		if err != nil {
			return err
		}
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		if n != len(b) {
			return io.ErrShortWrite
		}
	}
	_, err := io.WriteString(w, "]")
	return err
}
func Encode(s State) ([]byte, error) {
	var b bytes.Buffer
	if err := EncodeTo(&b, s); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
func Decode(b []byte) (State, error) { return DecodeFrom(bytes.NewReader(b)) }

// DecodeFrom validates the same canonical bytes without keeping a second copy
// of the entire artifact. The caller bounds the source and owns disk/memory I/O.
func DecodeFrom(source io.Reader) (State, error) {
	input := sha256.New()
	source = io.TeeReader(source, input)
	var d snapshot
	decoder := json.NewDecoder(source)
	decoder.DisallowUnknownFields()
	// Objects go into the tree as they are read: the rows of the whole
	// state are never held a second time.
	load := newObjectLoader()
	sink := func(r objectRow) error { return load.add(d.Index, r) }
	if readDocument(decoder, &d, sink) != nil || decoder.Decode(new(any)) != io.EOF || d.Schema != 1 {
		return State{}, ErrSnapshot
	}
	s := clone(State{})
	s.index = d.Index
	load.commit(&s)
	s, err := finishRows(s, d)
	if err != nil {
		return State{}, err
	}
	// Reject duplicate JSON fields, alternate order/number spellings and omitted
	// fields by requiring our one canonical representation.
	canonical := sha256.New()
	if err := EncodeTo(canonical, s); err != nil || !bytes.Equal(input.Sum(nil), canonical.Sum(nil)) {
		return State{}, ErrSnapshot
	}
	return s, nil
}

// fromRows checks every row of a snapshot or stored state and builds it.
func fromRows(d snapshot) (State, error) {
	s := clone(State{})
	s.index = d.Index
	load := newObjectLoader()
	for _, r := range d.Objects {
		if err := load.add(d.Index, r); err != nil {
			return State{}, err
		}
	}
	load.commit(&s)
	d.Objects = nil
	return finishRows(s, d)
}

// objectLoader builds the object tree of a snapshot or stored state in one
// transaction: a path-copying insert per row allocated every node of every
// path again (about 3 KB of garbage per object). Nothing reads the tree until
// commit. Rows come one at a time, so the caller never holds them all.
type objectLoader struct {
	txn *iradix.Txn
	n   int
}

func newObjectLoader() *objectLoader { return &objectLoader{txn: iradix.New().Txn()} }

// add checks one snapshot object row and inserts it.
func (l *objectLoader) add(index uint64, r objectRow) error {
	o := Object{Revision: r.Revision, Generation: r.Generation, Value: string(r.Value), Present: r.Present}
	if r.Key == "" || len(r.Key) > 512 || len(o.Value) > 64*1024 || o.Revision == 0 || o.Revision > index || o.Generation == 0 || o.Generation > o.Revision || !o.Present && o.Value != "" {
		return ErrSnapshot
	}
	if _, ok := l.txn.Get([]byte(r.Key)); ok {
		return ErrSnapshot
	}
	l.txn.Insert([]byte(r.Key), o)
	l.n++
	return nil
}

func (l *objectLoader) commit(s *State) {
	if l.n > 0 {
		s.objects.root = l.txn.Commit()
	}
}

// finishRows checks and adds everything but the objects, which s holds already.
func finishRows(s State, d snapshot) (State, error) {
	if d.Window != nil {
		w := *d.Window
		if w.Epoch < 2 || !strings.HasPrefix(w.Actor, "user/") || len(w.Actor) > 256 || !utf8.ValidString(w.Actor) || w.ID == "" || len(w.ID) > 256 || !utf8.ValidString(w.ID) || w.Digest == ([32]byte{}) || w.Result.Code != Applied || w.Result.Index == 0 || w.Result.Index > d.Index || w.Result.Revision != w.Result.Index || w.Result.Generation == 0 || w.Result.Generation > w.Result.Index {
			return State{}, ErrSnapshot
		}
		s.window = &w
	}
	admins := 0
	for _, r := range d.Principals {
		if r.Actor == "" || len(r.Actor) > 256 || r.Principal.Epoch == 0 || r.Principal.Revision > d.Index || r.Principal.Rights & ^allRights != 0 {
			return State{}, ErrSnapshot
		}
		if _, ok := s.principals[r.Actor]; ok {
			return State{}, ErrSnapshot
		}
		s.principals[r.Actor] = r.Principal
		if s.window != nil && r.Principal.Rights == 0 && moduleActor(r.Actor) && r.Principal.Epoch != s.ModuleEpoch() {
			return State{}, ErrSnapshot
		}
		if r.Principal.Rights&Admin != 0 {
			admins++
		}
	}
	if admins == 0 {
		return State{}, ErrSnapshot
	}
	counts := map[string]int{}
	for _, r := range d.Receipts {
		k := requestKey{r.Actor, r.ID}
		base := strings.TrimPrefix(r.Actor, tombstoneMark)
		_, known := s.principals[base]
		if isTombstoneActor(r.Actor) && (base == "" || !strings.HasPrefix(base, "user/")) {
			return State{}, ErrSnapshot
		}
		if !known || r.ID == "" || len(r.ID) > 256 || r.Result.Index == 0 || r.Result.Index > d.Index || !r.Result.ValidReason() || r.Result.Revision > d.Index || r.Result.Generation > d.Index {
			return State{}, ErrSnapshot
		}
		if _, ok := s.request(k); ok {
			return State{}, ErrSnapshot
		}
		counts[r.Actor]++
		limit := LedgerLimit
		if isTombstoneActor(r.Actor) {
			limit = TombstoneLimit
		}
		if counts[r.Actor] > limit {
			return State{}, ErrSnapshot
		}
		s.putRequest(k, receipt{r.Digest, r.Result})
	}
	if err := restoreReportRows(&s, d.Reports, d.ReportFloors); err != nil {
		return State{}, err
	}
	s.touched = nil
	return s, nil
}

// Decode rows individually: json.Decoder.Decode on the top-level object would
// buffer the whole snapshot before producing even its first row.
func readDocument(d *json.Decoder, s *snapshot, sink func(objectRow) error) error {
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return ErrSnapshot
	}
	field := func(name string, target any) error {
		token, err := d.Token()
		if err != nil || token != name {
			return ErrSnapshot
		}
		return d.Decode(target)
	}
	if err = field("Schema", &s.Schema); err != nil {
		return err
	}
	if err = field("Index", &s.Index); err != nil {
		return err
	}
	token, err = d.Token()
	if err != nil || token != "Objects" {
		return ErrSnapshot
	}
	if sink != nil {
		err = streamRows(d, sink)
	} else {
		s.Objects, err = readRows[objectRow](d)
	}
	if err != nil {
		return err
	}
	token, err = d.Token()
	if err != nil || token != "Principals" {
		return ErrSnapshot
	}
	if s.Principals, err = readRows[principalRow](d); err != nil {
		return err
	}
	token, err = d.Token()
	if err != nil || token != "Receipts" {
		return ErrSnapshot
	}
	if s.Receipts, err = readRows[receiptRow](d); err != nil {
		return err
	}
	token, err = d.Token()
	if err == nil && token == "Window" {
		if err = d.Decode(&s.Window); err != nil {
			return err
		}
		token, err = d.Token()
	}
	if err == nil && token == "Reports" {
		if s.Reports, err = readRows[reportReceiptRow](d); err != nil {
			return err
		}
		token, err = d.Token()
	}
	if err == nil && token == "ReportFloors" {
		if s.ReportFloors, err = readRows[reportFloorRow](d); err != nil {
			return err
		}
		token, err = d.Token()
	}
	if err != nil || token != json.Delim('}') {
		return ErrSnapshot
	}
	return nil
}

// streamRows reads a row array and hands each row to sink.
func streamRows(d *json.Decoder, sink func(objectRow) error) error {
	token, err := d.Token()
	if err != nil {
		return err
	}
	if token == nil {
		return nil
	}
	if token != json.Delim('[') {
		return ErrSnapshot
	}
	for d.More() {
		var row objectRow
		if err = d.Decode(&row); err != nil {
			return err
		}
		if err = sink(row); err != nil {
			return err
		}
	}
	token, err = d.Token()
	if err != nil || token != json.Delim(']') {
		return ErrSnapshot
	}
	return nil
}
func readRows[T any](d *json.Decoder) ([]T, error) {
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	if token == nil {
		return nil, nil
	}
	if token != json.Delim('[') {
		return nil, ErrSnapshot
	}
	result := make([]T, 0)
	for d.More() {
		var row T
		if err = d.Decode(&row); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	token, err = d.Token()
	if err != nil || token != json.Delim(']') {
		return nil, ErrSnapshot
	}
	return result, nil
}
