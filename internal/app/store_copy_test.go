// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/bootstrap"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/storage"
)

// A kind added to the node store must be decided: copied by an identity
// rotation or listed as staying with the old owner. The test reads this
// package's own source: every string constant named ...Kind is in the table,
// and no item is built with a string literal kind.
func TestEveryStoredKindIsCopiedOrStays(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	consts := map[string]string{}
	for _, pkg := range pkgs {
		for _, file := range pkg.Files {
			ast.Inspect(file, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.ValueSpec:
					for i, name := range x.Names {
						if !strings.HasSuffix(name.Name, "Kind") || i >= len(x.Values) {
							continue
						}
						if lit, ok := x.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							v, _ := strconv.Unquote(lit.Value)
							consts[name.Name] = v
						}
					}
				case *ast.CompositeLit:
					sel, ok := x.Type.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "Item" {
						return true
					}
					if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "nodeseal" {
						return true
					}
					for _, e := range x.Elts {
						kv, ok := e.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Kind" {
							if _, lit := kv.Value.(*ast.BasicLit); lit {
								t.Errorf("%s: an item is built with a string literal kind; name it as a ...Kind constant", fset.Position(kv.Pos()))
							}
						}
					}
				}
				return true
			})
		}
	}
	if len(consts) == 0 {
		t.Fatal("no ...Kind constants found: the scan is broken")
	}
	for name, kind := range consts {
		if nodeSealKinds[kind] == 0 {
			t.Errorf("%s (%q) is neither copied by an identity rotation nor listed as staying with the old owner: add it to nodeSealKinds", name, kind)
		}
	}
	for kind := range nodeSealKinds {
		found := false
		for _, c := range consts {
			found = found || c == kind
		}
		if !found {
			t.Errorf("nodeSealKinds lists %q, which no constant names", kind)
		}
	}
	if nodeSealKinds[archiveKeyKind] != staysWithOldOwner {
		t.Error("archive keys stay with the old owner")
	}
}

type rotationFixture struct {
	cfg    config.Node
	keys   []lifecycle.IdentityTransition
	ids    []*identity.Identity
	cancel []context.CancelFunc
}

// rotationChain makes n identities of one node, the first the original one,
// with the directories bootstrap derives for them.
func rotationChain(t *testing.T, n int) *rotationFixture {
	t.Helper()
	f := &rotationFixture{}
	f.cfg.Node.IdentityDir = filepath.Join(t.TempDir(), "id")
	f.cfg.Node.StateDir = filepath.Join(t.TempDir(), "state")
	first, err := identity.Create(f.cfg.Node.IdentityDir)
	if err != nil {
		t.Fatal(err)
	}
	f.ids = append(f.ids, first)
	for i := 1; i < n; i++ {
		op := "op" + strconv.Itoa(i)
		next, err := identity.Create(filepath.Join(f.cfg.Node.IdentityDir, "rotations", op))
		if err != nil {
			t.Fatal(err)
		}
		f.keys = append(f.keys, lifecycle.IdentityTransition{Proof: lifecycle.IdentityProof{Operation: op, Old: f.ids[i-1].Public, New: next.Public}})
		f.ids = append(f.ids, next)
	}
	return f
}

func (f *rotationFixture) runtime(i int) *Runtime {
	rec := bootstrap.Record{}
	rec.Root.Keys = f.keys[:i]
	rec.Root.Self.Key = f.ids[i].Public
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	f.cancel = append(f.cancel, cancel)
	return &Runtime{ctx: ctx, Identity: f.ids[i], installation: &managedInstallation{config: f.cfg, record: rec}}
}

func (f *rotationFixture) storePath(i int) string {
	rec := bootstrap.Record{}
	rec.Root.Keys = f.keys[:i]
	rec.Root.Self.Key = f.ids[i].Public
	return filepath.Join(bootstrap.NativeOwnerPath(f.cfg, rec, f.ids[i].Public), "control", "observations.db")
}

// open returns a store and the function that closes it: a copy opens the
// predecessor's file itself, so a test must not hold it.
func (f *rotationFixture) open(t *testing.T, i int) (nodeseal.BoltStore, func()) {
	t.Helper()
	db, err := storage.Open(f.storePath(i))
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	closeDB := func() { once.Do(func() { db.Close() }) }
	t.Cleanup(closeDB)
	return nodeseal.BoltStore{DB: db}, closeDB
}

func sealKey(t *testing.T, id *identity.Identity) *nodeseal.Key {
	t.Helper()
	k, err := nodeseal.NewKey(id.Private.Seed())
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func opensWith(s nodeseal.BoltStore, k *nodeseal.Key, it nodeseal.Item, want string) bool {
	got, err := (&nodeseal.Node{Key: k, Store: s}).Open(it)
	return err == nil && string(got) == want
}

// fill stores one item of every kind, as the node would, in the first store.
func fillEveryKind(t *testing.T, s nodeseal.BoltStore, k *nodeseal.Key) map[string]nodeseal.Item {
	t.Helper()
	items := map[string]nodeseal.Item{}
	id := hex.EncodeToString(bytes.Repeat([]byte{7}, 32))
	for kind, mode := range nodeSealKinds {
		it := nodeseal.Item{Kind: kind, ID: id, Revision: 3}
		items[kind] = it
		switch mode {
		case copySealed, staysWithOldOwner:
			if err := (&nodeseal.Node{Key: k, Store: s}).Put(it, []byte("v-"+kind)); err != nil {
				t.Fatal(err)
			}
		case copyPlain:
			if err := s.Put(it, []byte("p-"+kind)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return items
}

// Two rotations in a row, a copy each: after the second, the last identity
// holds every copied kind under its own key and none under an earlier one, the
// archive key is still only in the first store, and a rerun (a restart) neither
// copies again nor brings back an item pruned in between.
func TestRotationCopiesEveryKindOnceAndChains(t *testing.T) {
	f := rotationChain(t, 3)
	s0, close0 := f.open(t, 0)
	items := fillEveryKind(t, s0, sealKey(t, f.ids[0]))
	close0()
	for i := 1; i <= 2; i++ {
		db, err := storage.Open(f.storePath(i))
		if err != nil {
			t.Fatal(err)
		}
		if err = f.runtime(i).copyFromPredecessor(db); err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
	s0, _ = f.open(t, 0)
	last, closeLast := f.open(t, 2)
	k2 := sealKey(t, f.ids[2])
	for kind, it := range items {
		switch nodeSealKinds[kind] {
		case copySealed:
			if !opensWith(last, k2, it, "v-"+kind) || opensWith(last, sealKey(t, f.ids[1]), it, "v-"+kind) || opensWith(last, sealKey(t, f.ids[0]), it, "v-"+kind) {
				t.Fatalf("%s: not held under the last identity's key only", kind)
			}
		case copyPlain:
			if got, ok := last.Get(it); !ok || string(got) != "p-"+kind {
				t.Fatalf("%s: plain item not copied", kind)
			}
		case staysWithOldOwner:
			if _, ok := last.Get(it); ok {
				t.Fatalf("%s: copied although it stays with the old owner", kind)
			}
			if _, ok := s0.Get(it); !ok {
				t.Fatalf("%s: gone from the old owner's store", kind)
			}
		}
	}
	if _, ok := last.Get(storeCopiedItem(f.ids[1].Public)); !ok {
		t.Fatal("no marker after the copy")
	}
	// The old stores are untouched.
	if !opensWith(s0, sealKey(t, f.ids[0]), items[certKeyKind], "v-"+certKeyKind) {
		t.Fatal("the first store changed")
	}
	// A prune, then a restart: the marker keeps the item gone.
	if err := last.Delete(items[credentialPayloadKind]); err != nil {
		t.Fatal(err)
	}
	if err := f.runtime(2).copyFromPredecessor(last.DB); err != nil {
		t.Fatal(err)
	}
	_ = closeLast
	if _, ok := last.Get(items[credentialPayloadKind]); ok {
		t.Fatal("a restart brought back a pruned item")
	}
}

// A seed that is missing is not "lost for good": plain kinds copy, the sealed
// ones wait with no marker, and once the directory is back the next start copies
// them and writes the marker. An unreadable seed is an error (the start retries).
func TestRotationWaitsForTheOldSeed(t *testing.T) {
	f := rotationChain(t, 2)
	s0, close0 := f.open(t, 0)
	items := fillEveryKind(t, s0, sealKey(t, f.ids[0]))
	close0()
	keyFile := filepath.Join(f.cfg.Node.IdentityDir, "key.pem")
	pemBytes, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(f.storePath(1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	last := nodeseal.BoltStore{DB: db}
	r := f.runtime(1)

	// Unreadable (group-readable key): an error, nothing written.
	if err = os.Chmod(keyFile, 0644); err != nil {
		t.Fatal(err)
	}
	if err = r.copyStoreOnce(db, f.ids[0].Public); err == nil {
		t.Fatal("an unreadable seed must be an error, not a lost seed")
	}
	if _, ok := last.Get(storeCopiedItem(f.ids[0].Public)); ok {
		t.Fatal("marker written after an unreadable seed")
	}

	// Missing: the plain kinds copy, the boxes wait, no marker.
	if err = os.Remove(keyFile); err != nil {
		t.Fatal(err)
	}
	if err = r.copyStoreOnce(db, f.ids[0].Public); err != nil {
		t.Fatal(err)
	}
	if _, ok := last.Get(items[credentialPayloadKind]); !ok {
		t.Fatal("plain items were not copied without the seed")
	}
	if _, ok := last.Get(items[certKeyKind]); ok {
		t.Fatal("a box was copied without the seed")
	}
	if _, ok := last.Get(storeCopiedItem(f.ids[0].Public)); ok {
		t.Fatal("the marker was written while the sealed items still wait for the seed")
	}

	// The directory comes back: the next start copies them and writes the marker.
	if err = os.WriteFile(keyFile, pemBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if err = r.copyFromPredecessor(db); err != nil {
		t.Fatal(err)
	}
	if !opensWith(last, sealKey(t, f.ids[1]), items[certKeyKind], "v-"+certKeyKind) {
		t.Fatal("the sealed items were not copied once the seed was back")
	}
	if _, ok := last.Get(storeCopiedItem(f.ids[0].Public)); !ok {
		t.Fatal("no marker after the copy finished")
	}
}

// A lost old store does not stop the start: it is said and the marker is
// written (there is nothing to wait for).
func TestRotationSurvivesALostStore(t *testing.T) {
	g := rotationChain(t, 2)
	db2, err := storage.Open(g.storePath(1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db2.Close() })
	if err = g.runtime(1).copyFromPredecessor(db2); err != nil {
		t.Fatal("a lost store stopped the start:", err)
	}
	if _, ok := (nodeseal.BoltStore{DB: db2}).Get(storeCopiedItem(g.ids[0].Public)); !ok {
		t.Fatal("no marker when the old store is gone")
	}
}

// The original identity has no predecessor: nothing happens.
func TestOriginalIdentityCopiesNothing(t *testing.T) {
	f := rotationChain(t, 1)
	db, err := storage.Open(f.storePath(0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = f.runtime(0).copyFromPredecessor(db); err != nil {
		t.Fatal(err)
	}
	if got := (nodeseal.BoltStore{DB: db}).List(storeCopiedKind); len(got) != 0 {
		t.Fatal("an original identity wrote a marker")
	}
}
