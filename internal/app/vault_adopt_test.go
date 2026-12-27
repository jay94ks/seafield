// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/userauth"
)

// A voter opens an adopted secret's sealed value only while the import key is
// open, only for its own item and bundle, and only when the sealed keys are
// the item's keys. Refusals give nothing back.
func TestOpenAdoptedSecret(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	admin, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	m := newManagedMembers(t, ctx, t.TempDir(), admin, 3, 2)
	voter := m.Nodes[0]
	data, err := json.Marshal(control.VaultAdoption{Realm: "", ID: "db", Parent: "root", Kind: "secret", Keys: []string{"password", "user"}})
	if err != nil {
		t.Fatal(err)
	}
	var epoch uint64
	request := func(public [32]byte, bundle string, values map[string][]byte, mutate func(*userauth.SecretAdopt)) userauth.SecretRequest {
		plain, err := json.Marshal(values)
		if err != nil {
			t.Fatal(err)
		}
		item := exportbundle.Item{Kind: "secrets", OldID: "/db", OldRevision: 4, Data: data}
		cluster, boxes := boxFor(t, voter, epoch, bundle, item, public, plain)
		a := &userauth.SecretAdopt{Kind: "secrets", OldID: "/db", BundleID: bundle, ImportCluster: cluster, ImportEpoch: epoch, Data: data, Boxes: boxes}
		if mutate != nil {
			mutate(a)
		}
		return userauth.SecretRequest{Schema: 1, Realm: "", ID: "adopt-1", Mode: "execute", Adopt: a}
	}
	values := map[string][]byte{"password": []byte("p"), "user": []byte("u")}

	// Closed: nothing opens, even a well-formed box to a derived key.
	epoch = 1
	closed := request(sealKeyOf(t, voter), "b1", values, nil)
	if got, ok := voter.openAdoptedSecret(ctx, closed, "db", ""); ok || got != nil {
		t.Fatal("a closed cluster opened an adopted value")
	}

	epoch = openImportWindow(t, ctx, m, "open-1")
	ok := request(sealKeyOf(t, voter), "b1", values, nil)
	// The adoption command carries no boxes; the digest it records covers the
	// data and the boxes this request holds.
	rootData, _ := json.Marshal(control.VaultAdoption{Realm: "", ID: "root", Kind: "group"})
	root := exportbundle.Adoption{Kind: "group", OldID: "/root", OldRevision: 1, BundleID: "b1", Data: rootData}
	root.Digest = exportbundle.AdoptionDigest(root)
	m.Change(0, "adopt-root", control.AdoptGroupAction, 0, root)
	secret := exportbundle.Adoption{Kind: "secrets", OldID: "/db", OldRevision: 4, BundleID: "b1", Data: data}
	secret.Digest = exportbundle.AdoptionDigest(exportbundle.Adoption{Kind: "secrets", OldID: "/db", OldRevision: 4, Data: data, Boxes: ok.Adopt.Boxes})
	m.Change(0, "adopt-db", control.AdoptSecretAction, 0, secret)
	var got map[string][]byte
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var opened bool
		if got, opened = voter.openAdoptedSecret(ctx, ok, "db", ""); opened || time.Now().After(deadline) {
			break
		}
	}
	if string(got["password"]) != "p" || string(got["user"]) != "u" || len(got) != 2 {
		t.Fatalf("the voter did not open its own item: %d values", len(got))
	}

	refused := map[string]userauth.SecretRequest{
		"another bundle": func() userauth.SecretRequest {
			q := request(sealKeyOf(t, voter), "b1", values, nil)
			q.Adopt.BundleID = "b2"
			return q
		}(),
		"another secret": func() userauth.SecretRequest {
			q := request(sealKeyOf(t, voter), "b1", values, nil)
			return q
		}(),
		"another old id": request(sealKeyOf(t, voter), "b1", values, func(a *userauth.SecretAdopt) { a.OldID = "/other" }),
		// Fresh boxes are another seal of the same values: their digest is not
		// the one the adoption recorded.
		"other boxes": request(sealKeyOf(t, voter), "b1", values, nil),
		"extra key":   request(sealKeyOf(t, voter), "b1", map[string][]byte{"password": []byte("p"), "user": []byte("u"), "x": []byte("x")}, nil),
		"missing key": request(sealKeyOf(t, voter), "b1", map[string][]byte{"password": []byte("p")}, nil),
		"not a box": request(sealKeyOf(t, voter), "b1", values, func(a *userauth.SecretAdopt) {
			a.Boxes = []exportbundle.Box{{Voter: voter.Identity.Public, Sealed: []byte("plain")}}
		}),
	}
	object := func(name string) string {
		if name == "another secret" {
			return "other"
		}
		return "db"
	}
	for name, q := range refused {
		if got, ok := voter.openAdoptedSecret(ctx, q, object(name), ""); ok || got != nil {
			t.Fatalf("%s: the voter opened it", name)
		}
	}

	// The value of a replacing export (the second import) is written while the
	// record still holds the first digest: it opens only under the write the new
	// digest names, and only for an export not older than the adoption.
	again := request(sealKeyOf(t, voter), "b2", map[string][]byte{"password": []byte("q"), "user": []byte("v")}, func(a *userauth.SecretAdopt) { a.OldRevision = 6 })
	digest := exportbundle.AdoptionDigest(exportbundle.Adoption{Kind: "secrets", OldID: "/db", OldRevision: 6, Data: data, Boxes: again.Adopt.Boxes})
	opened := false
	var next map[string][]byte
	for deadline := time.Now().Add(20 * time.Second); !opened && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		next, opened = voter.openAdoptedSecret(ctx, again, "db", secrets.AdoptWriteID(digest))
	}
	if !opened || string(next["password"]) != "q" {
		t.Fatal("the voter did not open the value of a replacing export under its own write")
	}
	if got, ok := voter.openAdoptedSecret(ctx, again, "db", ""); ok || got != nil {
		t.Fatal("a replacing value opened with no write id")
	}
	if got, ok := voter.openAdoptedSecret(ctx, again, "db", secrets.AdoptWriteID(adoptedDigestOther)); ok || got != nil {
		t.Fatal("a replacing value opened under another export's write")
	}
	older := request(sealKeyOf(t, voter), "b2", map[string][]byte{"password": []byte("q"), "user": []byte("v")}, func(a *userauth.SecretAdopt) { a.OldRevision = 3 })
	olderDigest := exportbundle.AdoptionDigest(exportbundle.Adoption{Kind: "secrets", OldID: "/db", OldRevision: 3, Data: data, Boxes: older.Adopt.Boxes})
	if got, ok := voter.openAdoptedSecret(ctx, older, "db", secrets.AdoptWriteID(olderDigest)); ok || got != nil {
		t.Fatal("an export older than the adoption was opened")
	}
}

const adoptedDigestOther = "1111111111111111111111111111111111111111111111111111111111111111"
