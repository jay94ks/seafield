// SPDX-License-Identifier: Apache-2.0

// Package exportbundle is the export file of the 0.1.2.x to 0.2 move (devel
// next-version/export-import.md): the cluster's fixed state, one JSON file per
// kind plus a manifest with a digest of every item. It holds no signature and
// no plaintext secret: a secret value or a certificate key is a sealed box
// (internal/exportseal) addressed to the new cluster's import key. The writer
// and the reader refuse a bundle that does not map one to one: every item is in
// the manifest once, every manifest entry has its item, and the only kinds that
// may be empty are the ones declared dropped.
package exportbundle

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/jay94ks/seafield/internal/exportseal"
)

// Kinds in the order they are re-registered (a kind needs the ones before it).
var Kinds = []string{"nodes", "tenants", "storage", "networks", "domains", "certs", "users", "user-credentials", "volumes", "group", "secrets", "registries", "apps"}

// Dropped are the old state's kinds the export declares it does not carry:
// they are not fixed state of the cluster (the request ledger, feature flags
// of the old versions, deletion tombstones, workaround rows).
var Dropped = []string{"request-ledger", "v1-flags", "tombstones", "workaround-rows"}

// Item is one exported fact. Data is the fact without any secret value; Sealed
// is the box of the value that goes with it, for the kinds that have one.
type Item struct {
	Kind        string          `json:"kind"`
	OldID       string          `json:"oldId"`
	OldRevision uint64          `json:"oldRevision"`
	Data        json.RawMessage `json:"data"`
	Sealed      []byte          `json:"sealed,omitempty"`
	// Depth orders the items of one kind for the import: shallower first (a
	// group's parent has a smaller Depth). It is not part of the item's digest
	// and not part of Data; the new cluster still refuses an item whose parent
	// it does not have.
	Depth uint32 `json:"depth,omitempty"`
}

// MaxDepth is the deepest an item may be.
const MaxDepth = 64

// Entry is an item's line in the manifest.
type Entry struct {
	Kind   string `json:"kind"`
	OldID  string `json:"oldId"`
	Digest string `json:"digest"`
}

// Manifest names every item and the bundle as a whole.
type Manifest struct {
	Schema int    `json:"schema"`
	ID     string `json:"id"`
	// SnapshotIndex and SnapshotAt (Unix milliseconds) say which moment of the
	// old cluster the facts were read at; --check prints them.
	SnapshotIndex uint64   `json:"snapshotIndex"`
	SnapshotAt    uint64   `json:"snapshotAt"`
	Dropped       []string `json:"dropped"`
	Entries       []Entry  `json:"entries"`
	Digest        string   `json:"digest"`
}

// Bundle is a set of items under one bundle ID.
type Bundle struct {
	ID    string
	Items []Item
	// SnapshotIndex and SnapshotAt: see Manifest.
	SnapshotIndex, SnapshotAt uint64
}

var (
	ErrBundle = errors.New("exportbundle: the bundle does not map one to one")
)

// Limits a bundle is read under: the file is untrusted input.
const (
	MaxFileBytes = 64 << 20
	MaxItems     = 100000
	MaxData      = 1 << 20
	MaxSealed    = exportseal.MaxPlaintext + 1 + 32 + 12 + 16
)

// compact is Data as it is digested and bound: the files are indented, the
// meaning is not.
func compact(data []byte) []byte {
	var c bytes.Buffer
	if json.Compact(&c, data) != nil {
		return data
	}
	return c.Bytes()
}

// AAD is the associated data of a sealed value: kind, old ID, the SHA-256 of
// the item's compact Data, the bundle ID and the import public key it is
// sealed to, as length-prefixed fields. A box therefore opens only for its own
// item with its own Data, in its own bundle, for its own recipient: changing
// Data (and recomputing the unsigned digests) or moving the box fails to open.
func AAD(it Item, bundleID string, recipient [32]byte) []byte {
	sum := sha256.Sum256(compact(it.Data))
	var b []byte
	for _, f := range [][]byte{[]byte("exportseal-item"), []byte(it.Kind), []byte(it.OldID), sum[:], []byte(bundleID), recipient[:]} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(f)))
		b = append(b, f...)
	}
	return b
}

func itemDigest(it Item) string {
	// Data is digested compacted: the files are indented, the meaning is not.
	data := compact(it.Data)
	h := sha256.New()
	for _, f := range [][]byte{[]byte(it.Kind), []byte(it.OldID), data, it.Sealed} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(f)))
		h.Write(n[:])
		h.Write(f)
	}
	var r [8]byte
	binary.BigEndian.PutUint64(r[:], it.OldRevision)
	h.Write(r[:])
	return hex.EncodeToString(h.Sum(nil))
}

// Check is the one-to-one test for the items alone: known kinds, no duplicate
// (kind, old ID), nothing empty. It is what the writer and the reader share.
func (b Bundle) Check() error {
	if len(b.Items) > MaxItems {
		return fmt.Errorf("%w: more than %d items", ErrBundle, MaxItems)
	}
	seen := map[[2]string]bool{}
	for _, it := range b.Items {
		if len(it.Data) > MaxData || len(it.Sealed) > MaxSealed {
			return fmt.Errorf("%w: item %s/%s is over the size limit", ErrBundle, it.Kind, it.OldID)
		}
		if !slices.Contains(Kinds, it.Kind) || it.Depth > MaxDepth || it.OldID == "" || len(it.Data) == 0 || !json.Valid(it.Data) {
			return fmt.Errorf("%w: item %s/%s is malformed", ErrBundle, it.Kind, it.OldID)
		}
		k := [2]string{it.Kind, it.OldID}
		if seen[k] {
			return fmt.Errorf("%w: item %s/%s appears twice", ErrBundle, it.Kind, it.OldID)
		}
		seen[k] = true
	}
	return nil
}

// Manifest builds the manifest of b: entries in re-registration order, then
// old ID.
func (b Bundle) Manifest() (Manifest, error) {
	if b.ID == "" {
		return Manifest{}, fmt.Errorf("%w: no bundle ID", ErrBundle)
	}
	if err := b.Check(); err != nil {
		return Manifest{}, err
	}
	m := Manifest{Schema: 1, ID: b.ID, SnapshotIndex: b.SnapshotIndex, SnapshotAt: b.SnapshotAt, Dropped: slices.Clone(Dropped)}
	items := slices.Clone(b.Items)
	sort.SliceStable(items, func(i, j int) bool {
		a, c := slices.Index(Kinds, items[i].Kind), slices.Index(Kinds, items[j].Kind)
		return a < c || a == c && items[i].OldID < items[j].OldID
	})
	h := sha256.New()
	fmt.Fprintf(h, "%d\x00%s\x00%d\x00%d\x00%s\n", m.Schema, m.ID, m.SnapshotIndex, m.SnapshotAt, strings.Join(m.Dropped, ","))
	for _, it := range items {
		e := Entry{it.Kind, it.OldID, itemDigest(it)}
		m.Entries = append(m.Entries, e)
		h.Write([]byte(e.Kind + "\x00" + e.OldID + "\x00" + e.Digest + "\n"))
	}
	m.Digest = hex.EncodeToString(h.Sum(nil))
	return m, nil
}

// Write puts the bundle under dir (created, must be empty): one file per kind
// and manifest.json.
func Write(dir string, b Bundle) error {
	m, err := b.Manifest()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if names, err := os.ReadDir(dir); err != nil || len(names) != 0 {
		return fmt.Errorf("%w: %s is not an empty directory", ErrBundle, dir)
	}
	byKind := map[string][]Item{}
	for _, it := range b.Items {
		byKind[it.Kind] = append(byKind[it.Kind], it)
	}
	for _, kind := range Kinds {
		items := byKind[kind]
		sort.Slice(items, func(i, j int) bool { return items[i].OldID < items[j].OldID })
		raw, err := json.MarshalIndent(items, "", " ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, kind+".json"), append(raw, '\n'), 0o600); err != nil {
			return err
		}
	}
	raw, err := json.MarshalIndent(m, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "manifest.json"), append(raw, '\n'), 0o600)
}

// readLimited reads one bundle file, refusing it above MaxFileBytes.
func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() > MaxFileBytes {
		return nil, fmt.Errorf("%w: %s is over the size limit", ErrBundle, filepath.Base(path))
	}
	return io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
}

// Read loads a bundle and verifies it against its manifest: every item's
// digest, no item missing from the manifest and no entry without its item,
// the declared dropped list, and the bundle digest.
func Read(dir string) (Bundle, Manifest, error) {
	var m Manifest
	if names, err := os.ReadDir(dir); err != nil {
		return Bundle{}, m, fmt.Errorf("%w: directory unreadable", ErrBundle)
	} else {
		for _, n := range names {
			if n.Name() != "manifest.json" && !slices.Contains(Kinds, strings.TrimSuffix(n.Name(), ".json")) || n.IsDir() {
				return Bundle{}, m, fmt.Errorf("%w: unknown file %q in the bundle", ErrBundle, n.Name())
			}
		}
	}
	raw, err := readLimited(filepath.Join(dir, "manifest.json"))
	if err != nil || json.Unmarshal(raw, &m) != nil || m.Schema != 1 || m.ID == "" || len(m.Entries) > MaxItems {
		return Bundle{}, m, fmt.Errorf("%w: manifest unreadable", ErrBundle)
	}
	if !slices.Equal(m.Dropped, Dropped) {
		return Bundle{}, m, fmt.Errorf("%w: the declared dropped kinds differ", ErrBundle)
	}
	b := Bundle{ID: m.ID, SnapshotIndex: m.SnapshotIndex, SnapshotAt: m.SnapshotAt}
	for _, kind := range Kinds {
		raw, err := readLimited(filepath.Join(dir, kind+".json"))
		if err != nil {
			return Bundle{}, m, fmt.Errorf("%w: %s.json missing", ErrBundle, kind)
		}
		var items []Item
		if json.Unmarshal(raw, &items) != nil {
			return Bundle{}, m, fmt.Errorf("%w: %s.json unreadable", ErrBundle, kind)
		}
		for _, it := range items {
			if it.Kind != kind {
				return Bundle{}, m, fmt.Errorf("%w: %s.json holds a %s item", ErrBundle, kind, it.Kind)
			}
		}
		b.Items = append(b.Items, items...)
	}
	again, err := b.Manifest()
	if err != nil {
		return Bundle{}, m, err
	}
	if len(again.Entries) != len(m.Entries) || again.Digest != m.Digest {
		return Bundle{}, m, fmt.Errorf("%w: items and manifest differ (a changed, missing or extra item)", ErrBundle)
	}
	for i, e := range again.Entries {
		if e != m.Entries[i] {
			return Bundle{}, m, fmt.Errorf("%w: item %s/%s differs from its manifest entry", ErrBundle, e.Kind, e.OldID)
		}
	}
	return b, m, nil
}

// Fact is one fixed fact of the old cluster, as the export reads it from the
// old view: the thing the bundle must carry exactly once.
type Fact struct{ Kind, OldID string }

// Covers is the 1:1 mapping check against the old view's facts: every fact
// maps to exactly one item, no item maps to nothing, and a fact of a kind the
// export declared dropped is skipped. A fact of an undeclared kind is an
// error: nothing leaves the old cluster by being forgotten.
func (b Bundle) Covers(facts []Fact) error {
	have := map[Fact]int{}
	for _, it := range b.Items {
		have[Fact{it.Kind, it.OldID}]++
	}
	for _, f := range facts {
		if slices.Contains(Dropped, f.Kind) {
			continue
		}
		switch have[f] {
		case 0:
			if !slices.Contains(Kinds, f.Kind) {
				return fmt.Errorf("%w: fact %s/%s is of a kind that is neither carried nor declared dropped", ErrBundle, f.Kind, f.OldID)
			}
			return fmt.Errorf("%w: fact %s/%s has no item", ErrBundle, f.Kind, f.OldID)
		case 1:
			delete(have, f)
		default:
			return fmt.Errorf("%w: fact %s/%s has %d items", ErrBundle, f.Kind, f.OldID, have[f])
		}
	}
	for f := range have {
		return fmt.Errorf("%w: item %s/%s maps to no fact of the old cluster", ErrBundle, f.Kind, f.OldID)
	}
	return nil
}
