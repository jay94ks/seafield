// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"testing"
)

func TestSecretSourceScopesParseAndPrint(t *testing.T) {
	for text, want := range map[string]Selector{
		"db":                   {Secret: "db"},
		"group/common":         {Group: "common"},
		"app/token":            {Scope: SecretScopeApp, Secret: "token"},
		"app/group/keys":       {Scope: SecretScopeApp, Group: "keys"},
		"tenant/db":            {Scope: SecretScopeTenant, Secret: "db"},
		"cluster/group/shared": {Scope: SecretScopeCluster, Group: "shared"},
	} {
		got, ok := parseSecretSource(text)
		if !ok || got != want || got.String() != text {
			t.Fatal(text, got, ok)
		}
	}
	for _, text := range []string{"apps/x", "app/", "tenant/group/", "x/y"} {
		if _, ok := parseSecretSource(text); ok {
			t.Fatal("parsed", text)
		}
	}
}

func TestPinSecretScopes(t *testing.T) {
	c := Compose{Name: "shop", Services: map[string]ComposeService{"web": {Sfc: ServiceExtension{Sources: []Selector{{Secret: "token"}, {Scope: SecretScopeCluster, Secret: "ca"}, {Scope: SecretScopeApp, Group: "keys"}}}}}}
	seen := 0
	resolve := func(app string, s Selector) (Selector, string, string) {
		seen++
		if app != "shop" {
			t.Fatal(app)
		}
		if s.Secret == "token" {
			return Selector{Scope: SecretScopeTenant, Secret: "token"}, "", ""
		}
		return Selector{Scope: SecretScopeApp, Group: "a1--shop--keys"}, "", ""
	}
	if err := pinSecretScopes(&c, resolve, false); err != nil {
		t.Fatal(err)
	}
	got := c.Services["web"].Sfc.Sources
	if seen != 2 || got[0].Scope != SecretScopeTenant || got[1].Scope != SecretScopeCluster || got[2].Group != "a1--shop--keys" {
		t.Fatal(seen, got)
	}
	declared := []Selector{{Secret: "token"}, {Scope: SecretScopeCluster, Secret: "ca"}, {Scope: SecretScopeApp, Group: "keys"}}
	if _, ok := pinnedSelectors(declared, got, "shop"); !ok {
		t.Fatal("own pin refused")
	}
	if _, ok := pinnedSelectors(declared, got, "other"); ok {
		t.Fatal("pin of another app accepted")
	}
	moved := append([]Selector(nil), got...)
	moved[1].Scope = SecretScopeTenant
	if _, ok := pinnedSelectors(declared, moved, "shop"); ok {
		t.Fatal("explicit scope moved")
	}
	c = Compose{Name: "shop", Services: map[string]ComposeService{"web": {Sfc: ServiceExtension{Socket: []Selector{{Secret: "missing"}}}}}}
	var in *InputError
	err := pinSecretScopes(&c, func(string, Selector) (Selector, string, string) {
		return Selector{}, "SECRET_NOT_FOUND", "looked in app shop, tenant t, cluster"
	}, false)
	if !errors.As(err, &in) || in.Code != "SECRET_NOT_FOUND" {
		t.Fatal(err)
	}
	c = Compose{Name: "shop", Services: map[string]ComposeService{"web": {Sfc: ServiceExtension{Sources: []Selector{{Secret: "db"}, {Scope: SecretScopeApp, Secret: "k"}}}}}}
	if err := pinSecretScopes(&c, nil, false); !errors.As(err, &in) || in.Code != "SECRET_NOT_FOUND" {
		t.Fatal("offline app scope", err)
	}
}

func TestPinnedAppSelectorIsFoundByItsName(t *testing.T) {
	for _, c := range []struct {
		in, want Selector
	}{
		{Selector{Scope: SecretScopeApp, Secret: "a1--shop--db"}, Selector{Scope: SecretScopeApp, Secret: "db"}},
		{Selector{Scope: SecretScopeApp, Group: "a2--shop--cfg"}, Selector{Scope: SecretScopeApp, Group: "cfg"}},
		// Another app's, a plain name and the app's own group stay as written.
		{Selector{Scope: SecretScopeApp, Secret: "a1--other--db"}, Selector{Scope: SecretScopeApp, Secret: "a1--other--db"}},
		{Selector{Scope: SecretScopeApp, Secret: "db"}, Selector{Scope: SecretScopeApp, Secret: "db"}},
		{Selector{Scope: SecretScopeApp, Group: "a1--shop"}, Selector{Scope: SecretScopeApp, Group: "a1--shop"}},
	} {
		if got := unpinned("shop", c.in); got != c.want {
			t.Error(c.in, got)
		}
	}
}
