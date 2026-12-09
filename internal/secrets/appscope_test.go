// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
)

func TestAppScopeIDShape(t *testing.T) {
	for id, want := range map[string]AppScopeID{"a1--shop": {1, "shop", ""}, "a12--shop--db-password": {12, "shop", "db-password"}} {
		if got, ok := ParseAppScopeID(id); !ok || got != want || got.ID() != id {
			t.Fatal(id, got, ok)
		}
	}
	for _, id := range []string{"a0--shop", "a01--shop", "a1--", "a1--shop--", "a1--shop---x", "a1--shop--a--b", "a1--shop--apps", "a--shop", "ax--shop", "shop"} {
		if _, ok := ParseAppScopeID(id); ok {
			t.Fatal("parsed", id)
		}
	}
	if !appShaped("a1--") || appShaped("a--x") || appShaped("alpha") {
		t.Fatal("shape")
	}
	if _, ok := AppScopeObjectID(1, "shop", ""); ok {
		t.Fatal("scope group is not an object id")
	}
	if id, ok := AppScopeObjectID(2, "shop", "token"); !ok || id != "a2--shop--token" {
		t.Fatal(id)
	}
}

func appSecret(id, parent string) Object {
	return Object{ID: id, Parent: parent, Kind: Secret, Reference: Reference{Profile: "vault", Object: "tenant/" + id, Revision: 1, Keys: []string{"V"}}}
}

func TestAppScopeCreateMoveRevokeAndUse(t *testing.T) {
	f := makeFixture(t)
	create := func(o Object) error {
		n, err := f.t.Create(f.c, "alice", f.t.Revision(), o)
		if err == nil {
			f.t = n
		}
		return err
	}
	for _, id := range []string{"app", "tenant", "cluster", "group", "apps", "a1--x", "a01--x--y"} {
		if err := create(Object{ID: id, Parent: "root", Kind: Group}); !errors.Is(err, ErrReservedName) {
			t.Fatal(id, err)
		}
	}
	// The first app secret opens apps and the app's scope in one revision.
	if err := create(appSecret("a2--php-mysql--token", "a2--php-mysql")); !errors.Is(err, ErrAppScope) {
		t.Fatal("first scope gen must be 1", err)
	}
	if err := create(appSecret("a1--php-mysql--token", "root")); !errors.Is(err, ErrAppScope) {
		t.Fatal("scope parent", err)
	}
	before := f.t.Revision()
	if err := create(appSecret("a1--php-mysql--token", "a1--php-mysql")); err != nil {
		t.Fatal(err)
	}
	apps, _ := f.t.Object(AppsGroup)
	scope, _ := f.t.Object("a1--php-mysql")
	if f.t.Revision() != before+1 || apps.Parent != "root" || apps.Status != Active || scope.Parent != AppsGroup || len(scope.Entries) != 1 {
		t.Fatal("scope not opened", apps, scope)
	}
	if live, ok, next := f.t.AppScope("php-mysql"); !ok || live.Gen != 1 || next != 1 {
		t.Fatal(live, ok, next)
	}
	if err := create(Object{ID: "a1--php-mysql--db", Parent: "a1--php-mysql", Kind: Group}); err != nil {
		t.Fatal(err)
	}
	if err := create(appSecret("a1--php-mysql--pw", "a1--php-mysql--db")); err != nil {
		t.Fatal(err)
	}
	for _, o := range []Object{appSecret("a1--other--pw", "a1--php-mysql"), appSecret("plain", "a1--php-mysql"), appSecret("a1--other--pw", AppsGroup), appSecret("a1--php-mysql--x", "stack")} {
		if err := create(o); !errors.Is(err, ErrAppScope) {
			t.Fatal(o.ID, o.Parent, err)
		}
	}
	// The scope survives a round trip.
	b, err := f.t.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if f.t, err = DecodeTree(b); err != nil {
		t.Fatal(err)
	}
	move := func(id, parent string) error {
		o, _ := f.t.Object(id)
		n, err := f.t.Move(f.c, "alice", id, parent, o.Revision)
		if err == nil {
			f.t = n
		}
		return err
	}
	for _, m := range [][2]string{{"a1--php-mysql--pw", "stack"}, {"overrides", "a1--php-mysql"}, {"a1--php-mysql", "root"}, {AppsGroup, "stack"}, {"a1--php-mysql--db", AppsGroup}} {
		if err := move(m[0], m[1]); !errors.Is(err, ErrAppScope) {
			t.Fatal(m, err)
		}
	}
	if err := move("a1--php-mysql--pw", "a1--php-mysql"); err != nil {
		t.Fatal("move within the scope", err)
	}
	if n, err := f.t.Revoke(f.c, "alice", AppsGroup, apps.Revision); !errors.Is(err, ErrAppScope) {
		t.Fatal(n.Revision(), err)
	}
	// Only the owning app selects it, by any purpose path through apps.
	u := web(f)
	u.Sources = []string{"a1--php-mysql--token"}
	if _, err := f.t.Plan(f.c, []Use{u}); err != nil {
		t.Fatal("own app", err)
	}
	u.App = "other"
	if _, err := f.t.Plan(f.c, []Use{u}); err != access.ErrDenied {
		t.Fatal("other app used the scope", err)
	}
	u.Sources = []string{AppsGroup}
	u.App = "php-mysql"
	if _, err := f.t.Plan(f.c, []Use{u}); err != access.ErrDenied {
		t.Fatal("apps itself selected", err)
	}
}

func TestAppScopeNextGenAfterRetire(t *testing.T) {
	f := makeFixture(t)
	n, err := f.t.Create(f.c, "alice", f.t.Revision(), appSecret("a1--shop--k", "a1--shop"))
	f.t = mustTree(t, n, err)
	for _, id := range []string{"a1--shop--k", "a1--shop"} {
		o, _ := f.t.Object(id)
		n, err = f.t.Revoke(f.c, "alice", id, o.Revision)
		f.t = mustTree(t, n, err)
		o, _ = f.t.Object(id)
		n, err = f.t.Retire(f.c, "alice", id, o.Revision, f.a)
		f.t = mustTree(t, n, err)
	}
	if _, ok, next := f.t.AppScope("shop"); ok || next != 2 {
		t.Fatal(ok, next)
	}
	if _, err = f.t.Create(f.c, "alice", f.t.Revision(), appSecret("a1--shop--k2", "a1--shop")); !errors.Is(err, ErrAppScope) {
		t.Fatal("retired gen reused", err)
	}
	n, err = f.t.Create(f.c, "alice", f.t.Revision(), appSecret("a2--shop--k", "a2--shop"))
	f.t = mustTree(t, n, err)
	if live, ok, _ := f.t.AppScope("shop"); !ok || live.Gen != 2 {
		t.Fatal(live, ok)
	}
	global, err := NewTree(f.t.cluster, "", "root")
	global = mustTree(t, global, err)
	if _, err = global.Create(f.c, "admin", global.Revision(), appSecret("a1--shop--k", "a1--shop")); !errors.Is(err, ErrAppScope) {
		t.Fatal("cluster tree has no app scope", err)
	}
}
