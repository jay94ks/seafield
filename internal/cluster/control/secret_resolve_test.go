// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/secrets"
)

func TestSecretResolverOrderAndStops(t *testing.T) {
	key := func(n byte) [32]byte {
		b := make([]byte, 32)
		b[0] = n
		return [32]byte(ed25519.NewKeyFromSeed(b).Public().(ed25519.PublicKey))
	}
	admin := access.User{ID: "admin", Username: "admin", Enabled: true, SystemAdmin: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: key(2), Enabled: true}}}
	c, err := access.New(key(1))
	if err == nil {
		c, err = c.Enroll(key(1), admin)
	}
	if err == nil {
		c, err = c.CreateTenant("admin", "shop-t", 0)
	}
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := secrets.NewTree([32]byte{9}, "shop-t", "root")
	if err != nil {
		t.Fatal(err)
	}
	cluster, err := secrets.NewTree([32]byte{9}, "", "root")
	if err != nil {
		t.Fatal(err)
	}
	secret := func(id, parent string) secrets.Object {
		return secrets.Object{ID: id, Parent: parent, Kind: secrets.Secret, Reference: secrets.Reference{Profile: "vault", Object: "x/" + id, Revision: 1, Keys: []string{"V"}}}
	}
	for _, o := range []secrets.Object{secret("a1--shop--token", "a1--shop"), secret("token", "root"), secret("db", "root"), {ID: "keys", Parent: "root", Kind: secrets.Group}} {
		if tenant, err = tenant.Create(c, "admin", tenant.Revision(), o); err != nil {
			t.Fatal(o.ID, err)
		}
	}
	for _, o := range []secrets.Object{secret("db", "root"), secret("ca", "root")} {
		if cluster, err = cluster.Create(c, "admin", cluster.Revision(), o); err != nil {
			t.Fatal(o.ID, err)
		}
	}
	resolve := secretResolver(map[string]secrets.Tree{"shop-t": tenant, "": cluster}, "shop-t")
	for _, x := range []struct {
		app  string
		in   deployment.Selector
		want deployment.Selector
		code string
	}{
		{"shop", deployment.Selector{Secret: "token"}, deployment.Selector{Scope: "app", Secret: "a1--shop--token"}, ""},
		{"web", deployment.Selector{Secret: "token"}, deployment.Selector{Scope: "tenant", Secret: "token"}, ""},
		{"shop", deployment.Selector{Secret: "db"}, deployment.Selector{Scope: "tenant", Secret: "db"}, ""},
		{"shop", deployment.Selector{Secret: "ca"}, deployment.Selector{Scope: "cluster", Secret: "ca"}, ""},
		{"shop", deployment.Selector{Scope: "tenant", Secret: "token"}, deployment.Selector{Scope: "tenant", Secret: "token"}, ""},
		{"shop", deployment.Selector{Scope: "cluster", Secret: "db"}, deployment.Selector{Scope: "cluster", Secret: "db"}, ""},
		{"shop", deployment.Selector{Group: "keys"}, deployment.Selector{Scope: "tenant", Group: "keys"}, ""},
		{"shop", deployment.Selector{Secret: "keys"}, deployment.Selector{}, "SECRET_NOT_FOUND"},
		{"web", deployment.Selector{Scope: "app", Secret: "token"}, deployment.Selector{}, "SECRET_NOT_FOUND"},
		{"shop", deployment.Selector{Secret: "missing"}, deployment.Selector{}, "SECRET_NOT_FOUND"},
		{"web", deployment.Selector{Secret: "a1--shop--token"}, deployment.Selector{}, "SECRET_APP_SCOPE"},
		{"web", deployment.Selector{Group: "apps"}, deployment.Selector{}, "SECRET_APP_SCOPE"},
	} {
		got, code, detail := resolve(x.app, x.in)
		if got != x.want || code != x.code {
			t.Fatal(x.app, x.in, got, code, detail)
		}
	}
}
