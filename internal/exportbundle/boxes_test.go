// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/exportseal"
)

// The main line writes the per-voter box format; the items of its frozen bundle
// that this line has a kind for digest to the same values here, box for box.
// (The two lines carry different kind lists, so the bundle as a whole is read
// by the importer on the main line only.)
func TestTheMainLinesSchema2ItemsDigestTheSame(t *testing.T) {
	dir := filepath.Join("testdata", "main-schema2")
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil || m.Schema != 2 || m.ImportEpoch == 0 {
		t.Fatalf("manifest: %v %+v", err, m)
	}
	digest := map[[2]string]string{}
	for _, e := range m.Entries {
		digest[[2]string{e.Kind, e.OldID}] = e.Digest
	}
	boxes := 0
	for _, kind := range []string{"certs", "secrets", "nodes", "domains"} {
		raw, err := os.ReadFile(filepath.Join(dir, kind+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var items []Item
		if err := json.Unmarshal(raw, &items); err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			boxes += len(it.Boxes)
			if got := itemDigest(it, true); got != digest[[2]string{it.Kind, it.OldID}] {
				t.Fatalf("%s/%s digests differently on this line", it.Kind, it.OldID)
			}
		}
	}
	if boxes == 0 {
		t.Fatal("the fixture carries no box")
	}
}

// voters makes two voters with real seal keys, in the order their identity
// keys sort.
func voters(t *testing.T) (Recipients, []*exportseal.PrivateKey) {
	var rec Recipients
	var privs []*exportseal.PrivateKey
	for i := 0; i < 2; i++ {
		pub, priv, err := exportseal.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		var key [32]byte
		key[0] = byte(i + 1)
		rec.Voters = append(rec.Voters, Voter{Key: key, Seal: pub})
		privs = append(privs, priv)
	}
	rec.Cluster[0], rec.Epoch = 9, 3
	return rec, privs
}

func TestExportBoxesSealsOncePerVoterToItsOwnKeyAndRoundTrips(t *testing.T) {
	src, sl := newFake()
	rec, privs := voters(t)
	b, facts, err := ExportBoxes(context.Background(), src, sl, "bundle-2", rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Covers(facts); err != nil {
		t.Fatal(err)
	}
	if !b.Window() {
		t.Fatal("no window")
	}
	n := 0
	for _, it := range b.Items {
		if len(it.Boxes) == 0 {
			continue
		}
		n++
		if len(it.Boxes) != 2 || it.Boxes[0].Voter != rec.Voters[0].Key || it.Boxes[1].Voter != rec.Voters[1].Key || len(it.Sealed) != 0 {
			t.Fatalf("%s/%s boxes: %+v", it.Kind, it.OldID, it.Boxes)
		}
		// Each box opens with its own voter's seal key and the window-bound AAD, and with no other.
		for i, x := range it.Boxes {
			aad := AAD(it, BoundID("bundle-2", rec.Cluster, rec.Epoch), rec.Voters[i].Seal)
			if _, err := exportseal.Open(privs[i], aad, x.Sealed); err != nil {
				t.Fatalf("%s/%s voter %d: %v", it.Kind, it.OldID, i, err)
			}
			if _, err := exportseal.Open(privs[1-i], aad, x.Sealed); err == nil {
				t.Fatal("another voter's key opened the box")
			}
			if _, err := exportseal.Open(privs[i], AAD(it, "bundle-2", rec.Voters[i].Seal), x.Sealed); err == nil {
				t.Fatal("the box opened without its import window")
			}
		}
	}
	if n == 0 {
		t.Fatal("no sealed item")
	}
	dir := filepath.Join(t.TempDir(), "out")
	if err := Write(dir, b); err != nil {
		t.Fatal(err)
	}
	back, m, err := Read(dir)
	if err != nil || m.Schema != 2 || back.ImportEpoch != 3 {
		t.Fatalf("%v %+v", err, m)
	}
	// A bundle read back covers the same facts, box for box.
	if err := back.Covers(facts); err != nil {
		t.Fatal(err)
	}
	// A box moved to the other voter is caught by the digest.
	raw, _ := os.ReadFile(filepath.Join(dir, "secrets.json"))
	hexA, hexB := hex.EncodeToString(rec.Voters[0].Key[:]), hex.EncodeToString(rec.Voters[1].Key[:])
	if !bytes.Contains(raw, []byte(hexA)) {
		t.Fatal("the secrets file does not name the first voter")
	}
	os.WriteFile(filepath.Join(dir, "secrets.json"), bytes.ReplaceAll(raw, []byte(hexA), []byte(hexB)), 0o600)
	if _, _, err := Read(dir); err == nil {
		t.Fatal("a changed box was read")
	}
}

func TestSchemaOneAndTwoDoNotMix(t *testing.T) {
	b, _ := sampleBundle(t)
	// Schema 1 with a box of schema 2.
	b1 := b
	b1.Items = append([]Item(nil), b.Items...)
	b1.Items[3].Boxes = []Box{{Voter: [32]byte{1}, Sealed: []byte("x")}}
	if err := b1.Check(); err == nil || !strings.Contains(err.Error(), "other schema") {
		t.Fatalf("%v", err)
	}
	// A window with a schema-1 box.
	b2 := b
	b2.ImportCluster, b2.ImportEpoch = [32]byte{1}, 1
	if err := b2.Check(); err == nil {
		t.Fatal("a schema-1 box in a window was accepted")
	}
	// A window named by half.
	b3, _ := sampleBundle(t)
	b3.ImportEpoch = 4
	if err := b3.Check(); err == nil {
		t.Fatal("half a window was accepted")
	}
}
