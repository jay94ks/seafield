// SPDX-License-Identifier: Apache-2.0

package nodeseal

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"sort"
)

// A holder receipt is one node's signed statement, for one kind of item, that
// it holds what it should hold for a removal that is about to happen. Raft keeps
// no list of holders, so the reducer that decides a removal counts receipts
// against what the committed state says each holder should have
// (devel/next-version/per-node-sealing-removal.md).

// MaxMissing bounds the missing-item list of one receipt; a holder that lacks
// more says so by sending no receipt.
const MaxMissing = 256

// ReceiptWindow is how far (in seconds) a receipt may be from the operation.
const ReceiptWindow = 600

// Entry is one item of a kind as the committed state names it: its id and the
// digest of its payload.
type Entry struct {
	ID     string
	Digest [32]byte
}

// HoldingSet is the digest of a set of entries, independent of their order.
func HoldingSet(entries []Entry) [32]byte {
	sorted := slices.Clone(entries)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	h := sha256.New()
	h.Write([]byte("sfc/holding-set/v1\x00"))
	for _, e := range sorted {
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(e.ID)))
		h.Write(n[:])
		h.Write([]byte(e.ID))
		h.Write(e.Digest[:])
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// HolderReceipt is signed by the holder's node identity key.
type HolderReceipt struct {
	Schema  uint8
	Cluster [32]byte
	Holder  [32]byte
	// Target is the node about to be removed or demoted.
	Target string
	Kind   string
	// Set is the HoldingSet of the entries this holder should hold for Kind,
	// without the ones named in Missing.
	Set     [32]byte
	Missing []string `json:",omitempty"`
	At      int64
	Sig     []byte
}

func (r HolderReceipt) signed() []byte {
	var b bytes.Buffer
	b.WriteString("sfc/holder-receipt/v1\x00")
	b.Write(r.Cluster[:])
	b.Write(r.Holder[:])
	b.WriteString(r.Target + "\x00" + r.Kind + "\x00")
	b.Write(r.Set[:])
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(r.At))
	b.Write(n[:])
	for _, m := range r.Missing {
		b.WriteString(m + "\x00")
	}
	return b.Bytes()
}

// SignReceipt makes the receipt of holder (the node's identity key).
func SignReceipt(r HolderReceipt, key ed25519.PrivateKey) HolderReceipt {
	r.Schema = 1
	copy(r.Holder[:], key.Public().(ed25519.PublicKey))
	r.Missing = sortedMissing(r.Missing)
	r.Sig = ed25519.Sign(key, r.signed())
	return r
}

func sortedMissing(m []string) []string {
	out := slices.Clone(m)
	sort.Strings(out)
	return slices.Compact(out)
}

// Verify checks the shape and the signature.
func (r HolderReceipt) Verify() bool {
	if r.Schema != 1 || r.Kind == "" || len(r.Kind) > 32 || r.Target == "" || len(r.Target) > 256 || r.Holder == ([32]byte{}) || len(r.Missing) > MaxMissing || !slices.IsSorted(r.Missing) || len(r.Sig) != ed25519.SignatureSize {
		return false
	}
	for _, m := range r.Missing {
		if m == "" || len(m) > 256 {
			return false
		}
	}
	return ed25519.Verify(r.Holder[:], r.signed(), r.Sig)
}

// Needed is one item the committed state names, with the nodes that should hold
// it once the target is gone (those that published a seal key).
type Needed struct {
	Kind       string
	Entry      Entry
	Candidates [][32]byte
}

// Expected is the set holder should hold for kind without missing.
func Expected(items []Needed, holder [32]byte, kind string, missing []string) [32]byte {
	var entries []Entry
	for _, it := range items {
		if it.Kind == kind && slices.Contains(it.Candidates, holder) && !slices.Contains(missing, it.Entry.ID) {
			entries = append(entries, it.Entry)
		}
	}
	return HoldingSet(entries)
}

// Report is what a removal leaves, kind by kind.
type Report struct {
	// Under counts the items with fewer holders than Floor of their candidates.
	Under map[string]int
	// Lost counts the items no valid holder holds at all (while some node
	// should).
	Lost map[string]int
	// LostItems names the lost items (counted in Lost), in kind and id order.
	LostItems []LostItem
}

// LostItem is one item no valid holder holds: what a force removal that accepts
// the loss marks as lost.
type LostItem struct {
	Kind, ID string
	Digest   [32]byte
}

// Planned is true when nothing is under the floor: a planned removal or
// demotion may go on.
func (r Report) Planned() bool { return len(r.Under) == 0 }

// Forced is true when nothing is lost: a force removal may go on with items
// under the floor.
func (r Report) Forced() bool { return len(r.Lost) == 0 }

// Evaluate counts the valid receipts for every item. A receipt counts when it
// verifies, is for this cluster and target, is within ReceiptWindow of at, and
// its Set equals what the committed state says its holder should hold for the
// kind (without its Missing). Receipts of a node that is not a candidate of an
// item do not count for that item.
func Evaluate(cluster [32]byte, target string, at int64, items []Needed, receipts []HolderReceipt) Report {
	valid := map[[32]byte]map[string]HolderReceipt{}
	for _, r := range receipts {
		if r.Cluster != cluster || r.Target != target || r.At > at+ReceiptWindow || r.At < at-ReceiptWindow || !r.Verify() {
			continue
		}
		if r.Set != Expected(items, r.Holder, r.Kind, r.Missing) {
			continue
		}
		if valid[r.Holder] == nil {
			valid[r.Holder] = map[string]HolderReceipt{}
		}
		valid[r.Holder][r.Kind] = r
	}
	rep := Report{Under: map[string]int{}, Lost: map[string]int{}}
	for _, it := range items {
		have := 0
		for _, c := range it.Candidates {
			r, ok := valid[c][it.Kind]
			if ok && !slices.Contains(r.Missing, it.Entry.ID) {
				have++
			}
		}
		if have == 0 && len(it.Candidates) > 0 {
			rep.Lost[it.Kind]++
			rep.LostItems = append(rep.LostItems, LostItem{Kind: it.Kind, ID: it.Entry.ID, Digest: it.Entry.Digest})
		}
		if have < Floor(len(it.Candidates)) {
			rep.Under[it.Kind]++
		}
	}
	sort.Slice(rep.LostItems, func(i, j int) bool {
		a, b := rep.LostItems[i], rep.LostItems[j]
		return a.Kind < b.Kind || a.Kind == b.Kind && a.ID < b.ID
	})
	for k, n := range rep.Under {
		if n == 0 {
			delete(rep.Under, k)
		}
	}
	for k, n := range rep.Lost {
		if n == 0 {
			delete(rep.Lost, k)
		}
	}
	return rep
}
