// SPDX-License-Identifier: Apache-2.0

// Package exportbundle is the export file of the 0.1.2.x to 0.2 move (devel
// next-version/export-import.md): the cluster's fixed state, one JSON file per
// kind plus a manifest with a digest of every item. It holds no signature and
// no plaintext secret: a secret value or a certificate key is a sealed box
// (internal/exportseal), one per voter of the new cluster, each addressed to that
// voter's own seal key and bound to the open import window. The writer
// and the reader refuse a bundle that does not map one to one: every item is in
// the manifest once, every manifest entry has its item, and the only kinds that
// may be empty are the ones declared dropped.
package exportbundle

import (
	"bytes"
	"crypto/hmac"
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
var Kinds = []string{"nodes", "tenants", "quotas", "storage", "networks", "network-dns", "domains", "dns-records", "certs", "users", "user-credentials", "volumes", "group", "secrets", "registries", "egress", "dns-upstreams", "cluster-firewall", "backup-stores", "diagnostics-read", "image-merge", "node-shell", "checker-policies", "image-build-policies", "image-build-contexts", "apps", "access-settings", "virtual-apps", "vpn-addresses"}

// Dropped are the old state's kinds the export declares it does not carry:
// they are not fixed state of the cluster (the request ledger, feature flags
// of the old versions, deletion tombstones, workaround rows).
var Dropped = []string{"request-ledger", "v1-flags", "tombstones", "workaround-rows"}

// Box is one voter's box of an item's secret value: the value sealed to that
// voter's own seal key. Voter is the voter's identity key (its name in the
// recipients document); the box opens only with the seal key that document
// lists for it, and no key of the new cluster opens every box.
type Box struct {
	Voter  [32]byte
	Sealed []byte
}

type boxJSON struct {
	Voter  string `json:"voter"`
	Sealed []byte `json:"sealed"`
}

func (b Box) MarshalJSON() ([]byte, error) {
	return json.Marshal(boxJSON{Voter: hex.EncodeToString(b.Voter[:]), Sealed: b.Sealed})
}

func (b *Box) UnmarshalJSON(raw []byte) error {
	var j boxJSON
	if err := json.Unmarshal(raw, &j); err != nil {
		return err
	}
	v, err := hex.DecodeString(j.Voter)
	if err != nil || len(v) != 32 {
		return fmt.Errorf("%w: a box names no voter key", ErrBundle)
	}
	copy(b.Voter[:], v)
	b.Sealed = j.Sealed
	return nil
}

// Item is one exported fact. Data is the fact without any secret value; Boxes
// are the boxes of the value that goes with it, one per voter of the importing
// cluster, for the kinds that have one.
type Item struct {
	Kind        string          `json:"kind"`
	OldID       string          `json:"oldId"`
	OldRevision uint64          `json:"oldRevision"`
	Data        json.RawMessage `json:"data"`
	Boxes       []Box           `json:"boxes,omitempty"`
	// Tag is the content tag of a sealed item: HMAC-SHA256, under a key the old
	// cluster derives from its master key for the export, over the value
	// (ContentTag). Two exports of the same value carry the same Tag although
	// every box is new, so the item's digest covers the Tag instead of the
	// boxes; a box opens only under it (AAD). A holder of the bundle has no key
	// to test a guess against. Empty on an item without a sealed value and on an
	// export of a build that made no tags.
	Tag string `json:"tag,omitempty"`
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
	// ImportCluster and ImportEpoch name the import window the boxes were
	// sealed for (the recipients document's cluster and epoch); both are empty
	// when no item has a box.
	ImportCluster string `json:"importCluster,omitempty"`
	ImportEpoch   uint64 `json:"importEpoch,omitempty"`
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
	// ImportCluster and ImportEpoch: see Manifest.
	ImportCluster [32]byte
	ImportEpoch   uint64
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
	// MaxBoxes is the most voters one item is sealed to.
	MaxBoxes = 256
	// MaxAdoptFrame is what one adopt request of its own, carrying the item's
	// data and every box, may weigh: the control frame is 256 KiB and the
	// request keeps 8 KiB of it for its own fields.
	MaxAdoptFrame = 248 << 10
	// MaxCommandValue is what one Raft command may carry as its value
	// (state.MaxValue; a test in the control package keeps the two equal): the
	// signed operation. CommandEnvelope is what the signed change around the
	// adoption takes of it: the session, the operation fields, the signature and
	// the volume checks. The adoption of an item that goes into one command may
	// weigh MaxCommandItem.
	MaxCommandValue = 64 << 10
	CommandEnvelope = 16 << 10
	MaxCommandItem  = MaxCommandValue - CommandEnvelope
	// MaxAdoptBox is the most one box may weigh on the request side of an
	// adoption; MaxAdoptData the most the data of a request-kind item may.
	MaxAdoptBox = 32 << 10
)

// Way is how an item of a kind reaches the new cluster, which decides how big
// the item may be.
type Way uint8

const (
	// WayRequest: one request of its own with the item's data and boxes
	// (limit MaxAdoptFrame); the cluster then commits a small record.
	WayRequest Way = iota + 1
	// WayParts: the document goes up in parts (begin-app-upload, put-app-part),
	// so only the bundle's own MaxData limits it.
	WayParts
	// WayCommand: the adoption, boxes included, is the payload of one signed
	// change, so it must fit one Raft command (limit MaxCommandItem).
	WayCommand
)

// Ways says for every kind how its items travel. A test fails for a kind that
// is not here, so a new kind decides its way when it is added.
var Ways = map[string]Way{
	"nodes": WayCommand, "tenants": WayCommand, "quotas": WayCommand, "storage": WayCommand, "networks": WayCommand, "network-dns": WayCommand, "dns-records": WayCommand, "dns-upstreams": WayCommand, "egress": WayCommand, "cluster-firewall": WayCommand, "domains": WayCommand,
	"certs": WayRequest, "users": WayCommand, "user-credentials": WayRequest, "volumes": WayCommand,
	"group": WayCommand, "secrets": WayRequest, "registries": WayCommand, "apps": WayParts,
	"backup-stores": WayCommand, "diagnostics-read": WayCommand, "image-merge": WayCommand, "node-shell": WayCommand,
	"checker-policies": WayCommand, "image-build-policies": WayCommand, "image-build-contexts": WayCommand, "access-settings": WayCommand, "virtual-apps": WayCommand, "vpn-addresses": WayCommand,
}

// MaxAdoptData is the most the data of an item of a kind may weigh where the
// request that receives it has a bound of its own: a secret's definition, a
// credential's record, a certificate's public chain and names. Check refuses an
// item over it, so one cannot pass the export and fail at the import.
var MaxAdoptData = map[string]int{"secrets": 16 << 10, "user-credentials": 4 << 10, "certs": 256 << 10}

// adoptLimit is the most the adoption of an item of kind may weigh, 0 for a
// kind that goes up in parts.
func adoptLimit(kind string) int {
	switch Ways[kind] {
	case WayRequest:
		return MaxAdoptFrame
	case WayCommand:
		return MaxCommandItem
	}
	return 0
}

// AdoptFrameSize is the size of the adopt request for the item as it travels:
// the JSON of the adoption, with the data and every box in base64.
func AdoptFrameSize(it Item) int {
	raw, _ := json.Marshal(Adoption{Kind: it.Kind, OldID: it.OldID, OldRevision: it.OldRevision, Data: it.Data, Boxes: it.Boxes, Tag: it.Tag})
	return len(raw)
}

// compact is Data as it is digested and bound: the files are indented, the
// meaning is not.
func compact(data []byte) []byte {
	var c bytes.Buffer
	if json.Compact(&c, data) != nil {
		return data
	}
	return c.Bytes()
}

// BoundID is the bundle ID with the import window the boxes are sealed for
// (the importing cluster and the window's epoch): the value AAD takes as the
// bundle ID, so a box opens only in its own bundle and its own window. The
// old cluster's seal call only checks that an AAD has six fields and names the
// recipient, so the window travels inside the bundle ID field.
func BoundID(bundleID string, cluster [32]byte, epoch uint64) string {
	return fmt.Sprintf("%s\x00%s\x00%d", bundleID, hex.EncodeToString(cluster[:]), epoch)
}

// AAD is the associated data of a sealed value: kind, old ID, the SHA-256 of
// the item's compact Data, the bundle ID (BoundID for a box) and the seal public
// key of the voter it is sealed to, as length-prefixed fields. A box therefore
// opens only for its own item with its own Data, in its own bundle and window,
// for its own voter: changing Data (and recomputing the unsigned digests) or
// moving the box fails to open.
func AAD(it Item, bundleID string, recipient [32]byte) []byte {
	sum := sha256.Sum256(compact(it.Data))
	var b []byte
	for _, f := range [][]byte{[]byte("exportseal-item"), []byte(it.Kind), []byte(it.OldID), sum[:], []byte(bundleID), recipient[:]} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(f)))
		b = append(b, f...)
	}
	return WithTag(b, it.Tag)
}

// WithTag adds the content tag to the associated data as a seventh
// length-prefixed field, so a box opens only under the Tag it was sealed with.
// The old cluster knows the tag only after it has the value, so the exporter
// asks for a box with the six-field AAD and the old cluster adds the tag; the
// importer opens with AAD(item), which has it. No tag: the AAD is unchanged.
func WithTag(aad []byte, tag string) []byte {
	if tag == "" {
		return aad
	}
	out := binary.BigEndian.AppendUint32(append([]byte{}, aad...), uint32(len(tag)))
	return append(out, tag...)
}

// TagSize is the length of a content tag in hex digits.
const TagSize = 64

// ContentTag is the tag of one sealed value. key is the export key the old
// cluster derives from its master key; cluster is the old cluster's ID; name
// says which value of the item (secrets "value", certificates "key",
// credentials "verifier"). Every field is length-prefixed, so the same
// password under two items or names gives two tags. The old cluster computes
// it; this side only compares tags, it never has the key.
func ContentTag(key []byte, cluster [32]byte, kind, oldID, name string, value []byte) string {
	mac := hmac.New(sha256.New, key)
	for _, f := range [][]byte{[]byte("seafield-export-content-tag-v1"), cluster[:], []byte(kind), []byte(oldID), []byte(name), value} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(f)))
		mac.Write(n[:])
		mac.Write(f)
	}
	return hex.EncodeToString(mac.Sum(nil))
}

// boxesBytes is the boxes as the digest covers them: count, then each voter
// key and box, length-prefixed, in voter order (Check refuses any other order).
func boxesBytes(boxes []Box) []byte {
	var b []byte
	b = binary.BigEndian.AppendUint32(b, uint32(len(boxes)))
	for _, x := range boxes {
		b = append(b, x.Voter[:]...)
		b = binary.BigEndian.AppendUint32(b, uint32(len(x.Sealed)))
		b = append(b, x.Sealed...)
	}
	return b
}

func itemDigest(it Item) string {
	// Data is digested compacted: the files are indented, the meaning is not.
	data := compact(it.Data)
	h := sha256.New()
	last := boxesBytes(it.Boxes)
	if it.Tag != "" {
		// The boxes are new in every export; the tag is what the value is.
		last = []byte("content-tag:" + it.Tag)
	}
	for _, f := range [][]byte{[]byte(it.Kind), []byte(it.OldID), data, last} {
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
	window := b.ImportCluster != ([32]byte{}) && b.ImportEpoch != 0
	for _, it := range b.Items {
		if len(it.Data) > MaxData || len(it.Boxes) > MaxBoxes {
			return fmt.Errorf("%w: item %s/%s is over the size limit", ErrBundle, it.Kind, it.OldID)
		}
		if it.Tag != "" && (len(it.Tag) != TagSize || len(it.Boxes) == 0 || func() bool { _, err := hex.DecodeString(it.Tag); return err != nil }()) {
			return fmt.Errorf("%w: item %s/%s has a malformed content tag or a tag without a sealed value", ErrBundle, it.Kind, it.OldID)
		}
		if len(it.Boxes) != 0 && !window {
			return fmt.Errorf("%w: item %s/%s has boxes but the bundle names no import window", ErrBundle, it.Kind, it.OldID)
		}
		if limit := adoptLimit(it.Kind); limit > 0 {
			if n := AdoptFrameSize(it); n > limit {
				return fmt.Errorf("%w: item %s/%s needs %d bytes to be adopted with its %d box(es), over the %d-byte limit of the way its kind travels; it cannot be adopted", ErrBundle, it.Kind, it.OldID, n, len(it.Boxes), limit)
			}
		}
		if limit, ok := MaxAdoptData[it.Kind]; ok && len(it.Data) > limit {
			return fmt.Errorf("%w: item %s/%s has %d bytes of data, over the %d-byte limit of its adopt request; it cannot be adopted", ErrBundle, it.Kind, it.OldID, len(it.Data), limit)
		}
		for i, x := range it.Boxes {
			if len(x.Sealed) > MaxAdoptBox {
				return fmt.Errorf("%w: item %s/%s has a box of %d bytes, over the %d-byte limit of its adopt request; it cannot be adopted", ErrBundle, it.Kind, it.OldID, len(x.Sealed), MaxAdoptBox)
			}
			if len(x.Sealed) == 0 || len(x.Sealed) > MaxSealed || x.Voter == ([32]byte{}) || i > 0 && bytes.Compare(it.Boxes[i-1].Voter[:], x.Voter[:]) >= 0 {
				return fmt.Errorf("%w: item %s/%s has an empty, oversized, unnamed or unordered box", ErrBundle, it.Kind, it.OldID)
			}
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
	m := Manifest{Schema: 2, ID: b.ID, SnapshotIndex: b.SnapshotIndex, SnapshotAt: b.SnapshotAt, Dropped: slices.Clone(Dropped)}
	items := slices.Clone(b.Items)
	sort.SliceStable(items, func(i, j int) bool {
		a, c := slices.Index(Kinds, items[i].Kind), slices.Index(Kinds, items[j].Kind)
		return a < c || a == c && items[i].OldID < items[j].OldID
	})
	if b.ImportCluster != ([32]byte{}) || b.ImportEpoch != 0 {
		m.ImportCluster, m.ImportEpoch = hex.EncodeToString(b.ImportCluster[:]), b.ImportEpoch
	}
	h := sha256.New()
	fmt.Fprintf(h, "%d\x00%s\x00%d\x00%d\x00%s\x00%s\x00%d\n", m.Schema, m.ID, m.SnapshotIndex, m.SnapshotAt, strings.Join(m.Dropped, ","), m.ImportCluster, m.ImportEpoch)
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
	if err != nil || json.Unmarshal(raw, &m) != nil || m.Schema != 2 || m.ID == "" || len(m.Entries) > MaxItems {
		return Bundle{}, m, fmt.Errorf("%w: manifest unreadable", ErrBundle)
	}
	if !slices.Equal(m.Dropped, Dropped) {
		return Bundle{}, m, fmt.Errorf("%w: the declared dropped kinds differ", ErrBundle)
	}
	b := Bundle{ID: m.ID, SnapshotIndex: m.SnapshotIndex, SnapshotAt: m.SnapshotAt, ImportEpoch: m.ImportEpoch}
	if m.ImportCluster != "" {
		c, err := hex.DecodeString(m.ImportCluster)
		if err != nil || len(c) != 32 {
			return Bundle{}, m, fmt.Errorf("%w: manifest unreadable", ErrBundle)
		}
		copy(b.ImportCluster[:], c)
	}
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
