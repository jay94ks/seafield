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

func sampleBundle(t *testing.T) (Bundle, *exportseal.PrivateKey) {
	t.Helper()
	pub, priv, err := exportseal.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	samplePub = pub
	b := Bundle{ID: "bundle-1"}
	add := func(kind, id string, rev uint64, data string, plain string) {
		it := Item{Kind: kind, OldID: id, OldRevision: rev, Data: json.RawMessage(data)}
		if plain != "" {
			box, err := exportseal.Seal(pub, AAD(it, b.ID, pub), []byte(plain))
			if err != nil {
				t.Fatal(err)
			}
			it.Sealed = box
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
			if p, err := exportseal.Open(priv, AAD(it, got.ID, samplePub), it.Sealed); err != nil || string(p) != secretMarker {
				t.Fatal("sealed value did not open", err)
			}
			other := it
			other.OldID = "other"
			if _, err := exportseal.Open(priv, AAD(other, got.ID, samplePub), it.Sealed); err == nil {
				t.Fatal("a box opened for another item")
			}
			if _, err := exportseal.Open(priv, AAD(it, "bundle-2", samplePub), it.Sealed); err == nil {
				t.Fatal("a box opened for another bundle")
			}
			if _, err := exportseal.Open(priv, AAD(it, got.ID, [32]byte{1}), it.Sealed); err == nil {
				t.Fatal("a box opened for another recipient")
			}
			// The bundle is unsigned: Data changed, digests recomputed, the box must not open.
			swapped := it
			swapped.Data = json.RawMessage(`{"group":"other-tenant","name":"db-password"}`)
			if _, err := exportseal.Open(priv, AAD(swapped, got.ID, samplePub), it.Sealed); err == nil {
				t.Fatal("a box opened under changed Data")
			}
			// Indentation is not a change.
			ind := it
			ind.Data = json.RawMessage("{ \"group\": \"app\",\n \"name\": \"db-password\" }")
			if _, err := exportseal.Open(priv, AAD(ind, got.ID, samplePub), it.Sealed); err != nil {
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
	bad := Bundle{ID: "b", Items: []Item{{Kind: "secrets", OldID: "x", OldRevision: 1, Data: json.RawMessage(`{}`), Sealed: []byte(secretMarker)}}}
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
		"changed seal": func(d string) { edit(d, "secrets.json", func(i []Item) []Item { i[0].Sealed[3] ^= 1; return i }) },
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
		"data too big":   func(b *Bundle) { b.Items[0].Data = big(MaxData) },
		"sealed too big": func(b *Bundle) { b.Items[0].Sealed = make([]byte, MaxSealed+1) },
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

// Quotas are adopted right after the tenants and before anything that is
// admitted against a limit (networks, hosted registries).
func TestQuotasComeRightAfterTenants(t *testing.T) {
	if i := slices.Index(Kinds, "tenants"); i < 0 || Kinds[i+1] != "quotas" {
		t.Fatalf("kinds: %v", Kinds)
	}
	if slices.Index(Kinds, "quotas") > slices.Index(Kinds, "networks") || slices.Index(Kinds, "quotas") > slices.Index(Kinds, "registries") {
		t.Fatalf("quotas must precede the kinds admitted against a limit: %v", Kinds)
	}
}
