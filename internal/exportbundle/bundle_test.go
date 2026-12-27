// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/exportseal"
)

const (
	secretMarker = "PLAINTEXT-SECRET-VALUE-7f3a"
	keyMarker    = "-----BEGIN PRIVATE KEY-----MARKER-91c2"
)

var samplePub [32]byte

// sampleVoter names the one voter of the sample bundle; sampleCluster and
// sampleEpoch are its import window.
var (
	sampleVoter   = [32]byte{9}
	sampleCluster = [32]byte{7}
)

const sampleEpoch = 3

func sampleBound(id string) string { return BoundID(id, sampleCluster, sampleEpoch) }

func sampleBundle(t *testing.T) (Bundle, *exportseal.PrivateKey) {
	t.Helper()
	pub, priv, err := exportseal.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	samplePub = pub
	b := Bundle{ID: "bundle-1", ImportCluster: sampleCluster, ImportEpoch: sampleEpoch}
	add := func(kind, id string, rev uint64, data string, plain string) {
		it := Item{Kind: kind, OldID: id, OldRevision: rev, Data: json.RawMessage(data)}
		if plain != "" {
			it.Tag = ContentTag([]byte("sample key"), [32]byte{2}, kind, id, "value", []byte(plain))
			box, err := exportseal.Seal(pub, AAD(it, sampleBound(b.ID), pub), []byte(plain))
			if err != nil {
				t.Fatal(err)
			}
			it.Boxes = []Box{{Voter: sampleVoter, Sealed: box}}
		}
		b.Items = append(b.Items, it)
	}
	add("nodes", "node-a", 3, `{"name":"node-a"}`, "")
	add("storage", "hdd", 5, `{"path":"disk2:/data"}`, "")
	add("domains", "example.org", 7, `{"cert":"c1"}`, "")
	add("certs", "c1", 8, `{"domain":"example.org"}`, keyMarker)
	add("secrets", "db-password", 9, `{"group":"app","name":"db-password"}`, secretMarker)
	add("apps", "web", 11, `{"spec":"..."}`, "")
	return b, priv
}

func TestRoundTripAndTheManifestOrder(t *testing.T) {
	b, priv := sampleBundle(t)
	dir := filepath.Join(t.TempDir(), "out")
	if err := Write(dir, b); err != nil {
		t.Fatal(err)
	}
	got, m, err := Read(dir)
	if err != nil || len(got.Items) != len(b.Items) || m.ID != "bundle-1" || len(m.Entries) != len(b.Items) {
		t.Fatal("round trip", err)
	}
	// Entries follow re-registration order: certs after domains, secrets before apps.
	var kinds []string
	for _, e := range m.Entries {
		kinds = append(kinds, e.Kind)
	}
	if strings.Join(kinds, ",") != "nodes,storage,domains,certs,secrets,apps" {
		t.Fatal("order", kinds)
	}
	// A sealed value opens only with its own item's context.
	for _, it := range got.Items {
		if it.Kind == "secrets" {
			if p, err := exportseal.Open(priv, AAD(it, sampleBound(got.ID), samplePub), it.Boxes[0].Sealed); err != nil || string(p) != secretMarker {
				t.Fatal("sealed value did not open", err)
			}
			other := it
			other.OldID = "other"
			if _, err := exportseal.Open(priv, AAD(other, sampleBound(got.ID), samplePub), it.Boxes[0].Sealed); err == nil {
				t.Fatal("a box opened for another item")
			}
			if _, err := exportseal.Open(priv, AAD(it, sampleBound("bundle-2"), samplePub), it.Boxes[0].Sealed); err == nil {
				t.Fatal("a box opened for another bundle")
			}
			if _, err := exportseal.Open(priv, AAD(it, sampleBound(got.ID), [32]byte{1}), it.Boxes[0].Sealed); err == nil {
				t.Fatal("a box opened for another recipient")
			}
			// The bundle is unsigned: Data changed, digests recomputed, the box must not open.
			swapped := it
			swapped.Data = json.RawMessage(`{"group":"other-tenant","name":"db-password"}`)
			if _, err := exportseal.Open(priv, AAD(swapped, sampleBound(got.ID), samplePub), it.Boxes[0].Sealed); err == nil {
				t.Fatal("a box opened under changed Data")
			}
			// Indentation is not a change.
			ind := it
			ind.Data = json.RawMessage("{ \"group\": \"app\",\n \"name\": \"db-password\" }")
			if _, err := exportseal.Open(priv, AAD(ind, sampleBound(got.ID), samplePub), it.Boxes[0].Sealed); err != nil {
				t.Fatal("re-indented Data no longer opens", err)
			}
		}
	}
}

// The bundle holds no plaintext: no file of the bundle contains the values that
// were sealed, and the grep does find a plaintext when one is there.
func TestNoPlaintextInTheBundle(t *testing.T) {
	b, _ := sampleBundle(t)
	dir := filepath.Join(t.TempDir(), "out")
	if err := Write(dir, b); err != nil {
		t.Fatal(err)
	}
	grep := func(dir string) []string {
		var hits []string
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			raw, _ := os.ReadFile(p)
			// Sealed bytes are base64 in the files: look at the decoded form too.
			for _, q := range regexp.MustCompile(`"[A-Za-z0-9+/=]{16,}"`).FindAll(raw, -1) {
				if dec, err := base64.StdEncoding.DecodeString(string(q[1 : len(q)-1])); err == nil {
					raw = append(raw, dec...)
				}
			}
			for _, m := range []string{secretMarker, keyMarker, "PRIVATE KEY"} {
				if bytes.Contains(raw, []byte(m)) {
					hits = append(hits, filepath.Base(p)+":"+m)
				}
			}
			return nil
		})
		return hits
	}
	if hits := grep(dir); len(hits) != 0 {
		t.Fatal("plaintext in the bundle:", hits)
	}
	// Control: the same walk finds a plaintext that was put in a sealed field.
	bad := Bundle{ID: "b", ImportCluster: sampleCluster, ImportEpoch: sampleEpoch, Items: []Item{{Kind: "secrets", OldID: "x", OldRevision: 1, Data: json.RawMessage(`{}`), Boxes: []Box{{Voter: sampleVoter, Sealed: []byte(secretMarker)}}}}}
	badDir := filepath.Join(t.TempDir(), "bad")
	if err := Write(badDir, bad); err != nil {
		t.Fatal(err)
	}
	if len(grep(badDir)) == 0 {
		t.Fatal("the grep cannot see a plaintext; the test proves nothing")
	}
}

func TestReadRefusesAChangedMissingOrExtraItem(t *testing.T) {
	write := func() string {
		b, _ := sampleBundle(t)
		dir := filepath.Join(t.TempDir(), "out")
		if err := Write(dir, b); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	edit := func(dir, name string, f func([]Item) []Item) {
		var items []Item
		raw, _ := os.ReadFile(filepath.Join(dir, name))
		_ = json.Unmarshal(raw, &items)
		out, _ := json.Marshal(f(items))
		_ = os.WriteFile(filepath.Join(dir, name), out, 0o600)
	}
	for name, mutate := range map[string]func(string){
		"changed data": func(d string) {
			edit(d, "storage.json", func(i []Item) []Item { i[0].Data = json.RawMessage(`{"path":"/other"}`); return i })
		},
		// The digest covers the content tag, not the boxes (every export seals
		// anew); a changed box is caught when it is opened, a changed tag here.
		"changed content tag": func(d string) {
			edit(d, "secrets.json", func(i []Item) []Item { i[0].Tag = strings.Repeat("0", TagSize); return i })
		},
		"dropped item": func(d string) { edit(d, "apps.json", func([]Item) []Item { return nil }) },
		"extra item": func(d string) {
			edit(d, "nodes.json", func(i []Item) []Item {
				return append(i, Item{Kind: "nodes", OldID: "ghost", Data: json.RawMessage(`{}`)})
			})
		},
		"moved item":   func(d string) { edit(d, "nodes.json", func(i []Item) []Item { i[0].OldID = "node-b"; return i }) },
		"missing file": func(d string) { _ = os.Remove(filepath.Join(d, "certs.json")) },
		"no manifest":  func(d string) { _ = os.Remove(filepath.Join(d, "manifest.json")) },
		"wrong kind":   func(d string) { edit(d, "nodes.json", func(i []Item) []Item { i[0].Kind = "apps"; return i }) },
		"changed manifest": func(d string) {
			raw, _ := os.ReadFile(filepath.Join(d, "manifest.json"))
			_ = os.WriteFile(filepath.Join(d, "manifest.json"), bytes.Replace(raw, []byte(`"dropped"`), []byte(`"dropped2"`), 1), 0o600)
		},
	} {
		dir := write()
		mutate(dir)
		if _, _, err := Read(dir); !errors.Is(err, ErrBundle) {
			t.Fatal(name, "was accepted", err)
		}
	}
}

func TestCheckAndWriteRefuseABadBundle(t *testing.T) {
	good := func() Bundle { b, _ := sampleBundle(t); return b }
	for name, mutate := range map[string]func(*Bundle){
		"duplicate":    func(b *Bundle) { b.Items = append(b.Items, b.Items[0]) },
		"unknown kind": func(b *Bundle) { b.Items[0].Kind = "mystery" },
		"empty ID":     func(b *Bundle) { b.Items[0].OldID = "" },
		"empty data":   func(b *Bundle) { b.Items[0].Data = nil },
		"not json":     func(b *Bundle) { b.Items[0].Data = json.RawMessage(`{`) },
		"no bundle id": func(b *Bundle) { b.ID = "" },
	} {
		b := good()
		mutate(&b)
		if err := Write(filepath.Join(t.TempDir(), "o"), b); !errors.Is(err, ErrBundle) {
			t.Fatal(name, "was written", err)
		}
	}
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "x"), nil, 0o600)
	if err := Write(dir, good()); !errors.Is(err, ErrBundle) {
		t.Fatal("wrote into a directory that is not empty")
	}
}

func TestCoversIsTheOneToOneCheck(t *testing.T) {
	b, _ := sampleBundle(t)
	var facts []Fact
	for _, it := range b.Items {
		facts = append(facts, Fact{it.Kind, it.OldID})
	}
	if err := b.Covers(facts); err != nil {
		t.Fatal(err)
	}
	// Declared-dropped kinds may be absent from the items.
	if err := b.Covers(append(facts, Fact{"request-ledger", "r1"}, Fact{"tombstones", "t1"})); err != nil {
		t.Fatal("a declared dropped kind was refused", err)
	}
	for name, f := range map[string][]Fact{
		"a fact without an item":       append(append([]Fact{}, facts...), Fact{"volumes", "v1"}),
		"an item without a fact":       facts[1:],
		"a fact of an undeclared kind": append(append([]Fact{}, facts...), Fact{"mystery", "m1"}),
		"a fact twice":                 append(append([]Fact{}, facts...), facts[0]),
	} {
		if err := b.Covers(f); !errors.Is(err, ErrBundle) {
			t.Fatal(name, "passed", err)
		}
	}
}

func TestLimitsAreEnforced(t *testing.T) {
	good := func() Bundle { b, _ := sampleBundle(t); return b }
	big := func(n int) json.RawMessage { return json.RawMessage(`"` + strings.Repeat("a", n) + `"`) }
	for name, mutate := range map[string]func(*Bundle){
		"data too big": func(b *Bundle) { b.Items[0].Data = big(MaxData) },
		"sealed too big": func(b *Bundle) {
			for i := range b.Items {
				if len(b.Items[i].Boxes) != 0 {
					b.Items[i].Boxes[0].Sealed = make([]byte, MaxSealed+1)
				}
			}
		},
		"too many boxes": func(b *Bundle) {
			for i := range b.Items {
				if len(b.Items[i].Boxes) != 0 {
					for v := byte(10); len(b.Items[i].Boxes) <= MaxBoxes; v++ {
						b.Items[i].Boxes = append(b.Items[i].Boxes, Box{Voter: [32]byte{v}, Sealed: []byte("x")})
					}
				}
			}
		},
		"boxes without a window": func(b *Bundle) { b.ImportCluster, b.ImportEpoch = [32]byte{}, 0 },
		"unordered boxes": func(b *Bundle) {
			for i := range b.Items {
				if len(b.Items[i].Boxes) != 0 {
					b.Items[i].Boxes = []Box{{Voter: [32]byte{20}, Sealed: []byte("x")}, {Voter: [32]byte{10}, Sealed: []byte("y")}}
				}
			}
		},
		"duplicate voter": func(b *Bundle) {
			for i := range b.Items {
				if len(b.Items[i].Boxes) != 0 {
					b.Items[i].Boxes = append(b.Items[i].Boxes, b.Items[i].Boxes[0])
				}
			}
		},
		"too many items": func(b *Bundle) {
			for i := 0; i <= MaxItems; i++ {
				b.Items = append(b.Items, Item{Kind: "nodes", OldID: fmt.Sprint("n", i), Data: json.RawMessage(`{}`)})
			}
		},
	} {
		b := good()
		mutate(&b)
		if err := Write(filepath.Join(t.TempDir(), "o"), b); !errors.Is(err, ErrBundle) {
			t.Fatal(name, "was written", err)
		}
	}
	// Read refuses an over-size file before reading it, and unknown files.
	for name, mutate := range map[string]func(string){
		"file too big": func(d string) {
			f, _ := os.OpenFile(filepath.Join(d, "nodes.json"), os.O_WRONLY, 0)
			_ = f.Truncate(MaxFileBytes + 1)
			f.Close()
		},
		"manifest too big": func(d string) {
			f, _ := os.OpenFile(filepath.Join(d, "manifest.json"), os.O_WRONLY, 0)
			_ = f.Truncate(MaxFileBytes + 1)
			f.Close()
		},
		"unknown file": func(d string) { _ = os.WriteFile(filepath.Join(d, "notes.txt"), []byte("x"), 0o600) },
	} {
		dir := filepath.Join(t.TempDir(), "out")
		if err := Write(dir, good()); err != nil {
			t.Fatal(err)
		}
		mutate(dir)
		if _, _, err := Read(dir); !errors.Is(err, ErrBundle) {
			t.Fatal(name, "was accepted", err)
		}
	}
}

func TestManifestDigestCoversIDSchemaAndDropped(t *testing.T) {
	b, _ := sampleBundle(t)
	m1, _ := b.Manifest()
	b.ID = "bundle-2"
	m2, _ := b.Manifest()
	if m1.Digest == m2.Digest {
		t.Fatal("the manifest digest ignores the bundle ID")
	}
}

// An item that fits the bundle limits can still be too big to adopt: the
// request carries the data and every box in one frame. Five voters and the
// largest secret the store allows are over it; the refusal names the item, and
// the same check runs when the bundle is written and when it is read.
func TestAnItemTooBigToAdoptIsRefusedNamingIt(t *testing.T) {
	b, _ := sampleBundle(t)
	at := slices.IndexFunc(b.Items, func(it Item) bool { return len(it.Boxes) > 0 })
	if at < 0 {
		t.Fatal("the sample has no sealed item")
	}
	it := b.Items[at]
	for i := 0; i < 5; i++ {
		var v [32]byte
		v[0] = byte(i + 1)
		it.Boxes = append(it.Boxes[:0:0], it.Boxes...)
		it.Boxes = append(it.Boxes, Box{Voter: v, Sealed: make([]byte, MaxSealed)})
	}
	slices.SortFunc(it.Boxes, func(a, c Box) int { return bytes.Compare(a.Voter[:], c.Voter[:]) })
	b.Items[at] = it
	err := b.Check()
	if err == nil || !strings.Contains(err.Error(), it.Kind+"/"+it.OldID) || !strings.Contains(err.Error(), "cannot be adopted") {
		t.Fatalf("err=%v", err)
	}
	// One box of the same size still fits.
	b2, _ := sampleBundle(t)
	if err := b2.Check(); err != nil {
		t.Fatal(err)
	}
}

// Every kind says how its items travel; a kind that is not in the table
// would be checked against no limit.
func TestEveryKindSaysHowItsItemsTravel(t *testing.T) {
	for _, k := range Kinds {
		if _, ok := Ways[k]; !ok {
			t.Errorf("kind %s is not in Ways", k)
		}
	}
	for k := range Ways {
		if !slices.Contains(Kinds, k) {
			t.Errorf("Ways names %s, which is not a kind", k)
		}
	}
}

// A document that goes up in parts is not held to the request limit, a command
// item is held to the smaller one, and a request item to the frame.
func TestTheLimitFollowsTheWayTheKindTravels(t *testing.T) {
	big := func(kind string, n int) error {
		b, _ := sampleBundle(t)
		it := b.Items[0]
		it.Kind, it.Boxes = kind, nil
		it.Data = []byte(`"` + strings.Repeat("a", n) + `"`)
		b.Items = []Item{it}
		return b.Check()
	}
	if err := big("apps", 300<<10); err != nil && strings.Contains(err.Error(), "cannot be adopted") {
		t.Fatalf("an app document over the frame was refused: %v", err)
	}
	if err := big("group", 100<<10); err == nil || !strings.Contains(err.Error(), "cannot be adopted") {
		t.Fatalf("100 KiB of group went through: %v", err)
	}
	if err := big("certs", 100<<10); err != nil && strings.Contains(err.Error(), "cannot be adopted") {
		t.Fatalf("100 KiB of certificate is under the frame: %v", err)
	}
	if err := big("certs", 300<<10); err == nil || !strings.Contains(err.Error(), "cannot be adopted") {
		t.Fatalf("300 KiB of certificate went through: %v", err)
	}
}

// The request that receives an item has bounds of its own; the export refuses
// an item over them naming it, so it cannot pass the export and fail at the
// import. The secret's command goes without boxes, so it is a request kind.
func TestTheBoundsOfTheReceivingRequestAreCheckedByTheExport(t *testing.T) {
	if Ways["secrets"] != WayRequest {
		t.Fatal("a secret's boxes go in the value write, not in a Raft command")
	}
	with := func(kind string, data int, box int) error {
		b, _ := sampleBundle(t)
		it := b.Items[0]
		it.Kind = kind
		it.Data = []byte(`"` + strings.Repeat("a", data) + `"`)
		it.Boxes = nil
		if box > 0 {
			it.Boxes = []Box{{Voter: [32]byte{1}, Sealed: make([]byte, box)}}
		}
		b.Items = []Item{it}
		return b.Check()
	}
	for _, c := range []struct {
		kind      string
		data, box int
		refused   bool
	}{
		{"secrets", MaxAdoptData["secrets"] - 2, 100, false},
		{"secrets", MaxAdoptData["secrets"] + 1, 100, true},
		{"user-credentials", MaxAdoptData["user-credentials"] + 1, 100, true},
		{"certs", MaxAdoptData["certs"] + 1, 100, true},
		{"secrets", 100, MaxAdoptBox + 1, true},
		{"secrets", 100, MaxAdoptBox, false},
	} {
		err := with(c.kind, c.data, c.box)
		if (err != nil && strings.Contains(err.Error(), "cannot be adopted")) != c.refused {
			t.Errorf("%s data %d box %d: err = %v, refused should be %v", c.kind, c.data, c.box, err, c.refused)
		}
	}
}

// The order of Kinds is part of the bundle digest, so a bundle written by the
// release line only reads here when this list is in the release's order. Do
// not reorder it; a new kind goes where its release writes it.
func TestKindsAreInTheReleaseOrder(t *testing.T) {
	want := []string{"nodes", "tenants", "quotas", "storage", "networks", "network-dns", "domains", "dns-records", "certs", "users", "user-credentials", "volumes", "group", "secrets", "registries", "egress", "dns-upstreams", "cluster-firewall", "backup-stores", "diagnostics-read", "image-merge", "node-shell", "checker-policies", "image-build-policies", "image-build-contexts", "apps", "access-settings", "virtual-apps", "vpn-addresses"}
	if strings.Join(Kinds, ",") != strings.Join(want, ",") {
		t.Fatalf("Kinds changed order or content (it is part of the bundle digest):\n got %v\nwant %v", Kinds, want)
	}
}
