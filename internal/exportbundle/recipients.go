// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
)

// ErrRecipients is every refusal of a recipients document or of a box that
// cannot be opened for this voter. It has one fixed text: no refusal tells
// which voter or which part failed.
var ErrRecipients = errors.New("exportbundle: invalid import recipients")

// ErrNoBox is the one answer when an item has no box for the voter that tries
// to open it: the export was made for other voters (a node joined after it, or
// the window changed), and the operator exports again against the current
// recipients.
var ErrNoBox = errors.New("exportbundle: no box for this voter")

// Voter is one recipient of an export: the identity key that names it and the
// seal public key its box is sealed to.
type Voter struct{ Key, Seal [32]byte }

// Recipients is what an export is sealed to: the importing cluster, the window
// epoch and its voters, in identity-key order with no duplicates.
type Recipients struct {
	Cluster [32]byte
	Epoch   uint64
	Voters  []Voter
}

// Check refuses a Recipients that cannot be sealed to.
func (r Recipients) Check() error {
	if r.Cluster == ([32]byte{}) || r.Epoch == 0 || len(r.Voters) == 0 || len(r.Voters) > MaxBoxes {
		return ErrRecipients
	}
	for i, v := range r.Voters {
		if v.Key == ([32]byte{}) || v.Seal == ([32]byte{}) || i > 0 && bytes.Compare(r.Voters[i-1].Key[:], v.Key[:]) >= 0 {
			return ErrRecipients
		}
		for _, w := range r.Voters[:i] {
			if w.Seal == v.Seal {
				return ErrRecipients
			}
		}
	}
	return nil
}

// The recipients file is the one `sfcli cluster import-recipients show` writes
// (control.ImportRecipients as JSON). The exporter runs where the new
// cluster's code is not, so it reads that file with its own copy of the types
// and the two checks the file carries: the fingerprint and the voters' signed
// reports. A test in the new cluster's tree compares both copies.
type recipientsFile struct {
	Schema  uint8
	Cluster [32]byte
	Epoch   uint64
	Voters  []recipientEntry
}

type recipientEntry struct {
	Key, Seal [32]byte
	Report    sealReport
}

type sealReport struct {
	Schema              uint8
	Cluster, Reporter   [32]byte
	RootRevision, Epoch uint64
	At                  uint64
	Seal                [32]byte
	Signature           []byte
}

// sealReportBytes is what a voter signs (control.NodeSealBytes).
func sealReportBytes(r sealReport) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-node-seal-report-1\x00"), raw...)
}

func (f recipientsFile) fingerprint() string {
	h := sha256.New()
	h.Write([]byte("sfc-import-recipients-1\x00"))
	h.Write(f.Cluster[:])
	var epoch [8]byte
	binary.BigEndian.PutUint64(epoch[:], f.Epoch)
	h.Write(epoch[:])
	voters := slices.Clone(f.Voters)
	slices.SortFunc(voters, func(a, b recipientEntry) int { return bytes.Compare(a.Key[:], b.Key[:]) })
	for _, v := range voters {
		h.Write(v.Key[:])
		h.Write(v.Seal[:])
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// ParseRecipients reads and checks a recipients file: a non-empty document of
// one cluster with distinct voters, each seal key authorized by that voter's
// signed report for this cluster, and a fingerprint equal to the one the
// operator read off the new cluster. It returns the voters in identity-key
// order and the fingerprint it computed. No refusal says which part failed.
func ParseRecipients(raw []byte, wantFingerprint string) (Recipients, string, error) {
	var f recipientsFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&f) != nil || dec.More() || f.Schema != 1 || f.Cluster == ([32]byte{}) || f.Epoch == 0 || len(f.Voters) == 0 || len(f.Voters) > MaxBoxes {
		return Recipients{}, "", ErrRecipients
	}
	seen, seals := map[[32]byte]bool{}, map[[32]byte]bool{}
	for _, v := range f.Voters {
		r := v.Report
		if v.Key == ([32]byte{}) || v.Seal == ([32]byte{}) || seen[v.Key] || seals[v.Seal] || r.Schema != 1 || r.Cluster != f.Cluster || r.Reporter != v.Key || r.Seal != v.Seal || !ed25519.Verify(v.Key[:], sealReportBytes(r), r.Signature) {
			return Recipients{}, "", ErrRecipients
		}
		seen[v.Key], seals[v.Seal] = true, true
	}
	fp := f.fingerprint()
	if wantFingerprint == "" || fp != wantFingerprint {
		return Recipients{}, fp, ErrRecipients
	}
	out := Recipients{Cluster: f.Cluster, Epoch: f.Epoch}
	for _, v := range f.Voters {
		out.Voters = append(out.Voters, Voter{Key: v.Key, Seal: v.Seal})
	}
	slices.SortFunc(out.Voters, func(a, b Voter) int { return bytes.Compare(a.Key[:], b.Key[:]) })
	return out, fp, out.Check()
}
