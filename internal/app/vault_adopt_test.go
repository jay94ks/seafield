// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
	"github.com/jay94ks/seafield/internal/identity"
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
	for !voter.certificateNative().HasMaster() {
		if ctx.Err() != nil {
			t.Fatal("voter never received the master key")
		}
		time.Sleep(50 * time.Millisecond)
	}
	data, err := json.Marshal(map[string]any{"Realm": "tenant-a", "ID": "db", "Keys": []string{"password", "user"}})
	if err != nil {
		t.Fatal(err)
	}
	request := func(public [32]byte, bundle string, values map[string][]byte, mutate func(*userauth.SecretAdopt)) userauth.SecretRequest {
		plain, err := json.Marshal(values)
		if err != nil {
			t.Fatal(err)
		}
		item := exportbundle.Item{Kind: "secrets", OldID: "tenant-a/db", Data: data}
		box, err := exportseal.Seal(public, exportbundle.AAD(item, bundle, public), plain)
		if err != nil {
			t.Fatal(err)
		}
		a := &userauth.SecretAdopt{Kind: "secrets", OldID: "tenant-a/db", BundleID: bundle, Data: data, Sealed: box}
		if mutate != nil {
			mutate(a)
		}
		return userauth.SecretRequest{Schema: 1, Realm: "tenant-a", ID: "db", Mode: "execute", Adopt: a}
	}
	values := map[string][]byte{"password": []byte("p"), "user": []byte("u")}

	// Closed: nothing opens, even a well-formed box to a derived key.
	key, err := voter.deriveImportKey(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	closed := request(key.Public(), "b1", values, nil)
	key.Destroy()
	if got, ok := voter.openAdoptedSecret(ctx, closed); ok || got != nil {
		t.Fatal("a closed cluster opened an adopted value")
	}

	m.Change(0, "open-1", control.OpenImportKeyAction, 0, control.ImportKeyChange{})
	r, err := m.client.ImportKey(ctx, m.Peer(0), m.session)
	if err != nil || !r.Open {
		t.Fatal("import key did not open", err)
	}
	ok := request(r.Public, "b1", values, nil)
	var got map[string][]byte
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var opened bool
		if got, opened = voter.openAdoptedSecret(ctx, ok); opened || time.Now().After(deadline) {
			break
		}
		ok = request(r.Public, "b1", values, nil)
	}
	if string(got["password"]) != "p" || string(got["user"]) != "u" || len(got) != 2 {
		t.Fatalf("the voter did not open its own item: %d values", len(got))
	}

	refused := map[string]userauth.SecretRequest{
		"another bundle": func() userauth.SecretRequest {
			q := request(r.Public, "b1", values, nil)
			q.Adopt.BundleID = "b2"
			return q
		}(),
		"another secret": func() userauth.SecretRequest {
			q := request(r.Public, "b1", values, nil)
			q.ID = "other"
			return q
		}(),
		"another old id": request(r.Public, "b1", values, func(a *userauth.SecretAdopt) { a.OldID = "tenant-a/other" }),
		"extra key":      request(r.Public, "b1", map[string][]byte{"password": []byte("p"), "user": []byte("u"), "x": []byte("x")}, nil),
		"missing key":    request(r.Public, "b1", map[string][]byte{"password": []byte("p")}, nil),
		"not a box":      request(r.Public, "b1", values, func(a *userauth.SecretAdopt) { a.Sealed = []byte("plain") }),
	}
	for name, q := range refused {
		if got, ok := voter.openAdoptedSecret(ctx, q); ok || got != nil {
			t.Fatalf("%s: the voter opened it", name)
		}
	}
}
