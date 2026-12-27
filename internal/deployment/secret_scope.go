// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"

	"github.com/jay94ks/seafield/internal/secrets"
)

// Secret reference scopes (devel/design/app-secrets.md 3–4절). A selector
// written without a scope (NAME, group/NAME) is looked up app → tenant →
// cluster at planning; the scope it was found in is pinned into the stored
// input, so a later same-name secret higher up changes the app only on its
// next deploy, and `app diff` shows the move.
const (
	SecretScopeAny     = ""
	SecretScopeApp     = "app"
	SecretScopeTenant  = "tenant"
	SecretScopeCluster = "cluster"
)

// FeatureSecretScopePins is the PlanningContext feature of a cluster that uses
// buildinfo.AppSecretScopePinsV1: a stored plan's app selector, already pinned
// to an ID of its own app, is found again by its name.
const FeatureSecretScopePins = "app-secret-scope-pins"

// SecretResolver pins one selector of app: the returned selector has scope
// app, tenant or cluster and names the found object's ID. code is "" on
// success, else SECRET_NOT_FOUND or SECRET_APP_SCOPE with a detail.
type SecretResolver func(app string, s Selector) (pinned Selector, code, detail string)

// pinSecretScopes resolves every unpinned socket and source selector of c.
// Without a resolver (offline planning) an unscoped selector stays the tenant
// one, as before app scopes, and an app one cannot be planned. With pinned, an
// app selector may be the pin of an earlier compile; it is looked up by its
// name, so one created again since is pinned to its new ID.
func pinSecretScopes(c *Compose, resolve SecretResolver, pinned bool) error {
	pin := func(service string, field string, in []Selector) error {
		for i, s := range in {
			if s.Scope != SecretScopeAny && s.Scope != SecretScopeApp {
				continue
			}
			if s.Scope == SecretScopeAny && c.vaultAlias(s) {
				// An app-local x-sfc.vault declaration names a tenant object.
				in[i].Scope = SecretScopeTenant
				continue
			}
			if resolve == nil {
				if s.Scope == SecretScopeApp {
					return inputError("SECRET_NOT_FOUND", "services."+service+"."+field+": "+s.String())
				}
				in[i].Scope = SecretScopeTenant
				continue
			}
			asked := s
			if pinned && s.Scope == SecretScopeApp {
				asked = unpinned(c.Name, s)
			}
			p, code, detail := resolve(c.Name, asked)
			if code != "" {
				return inputError(code, "services."+service+"."+field+": "+s.String()+" ("+detail+")")
			}
			if !validSelector(p) || p.Scope == SecretScopeAny || (p.Secret == "") != (s.Secret == "") {
				return inputError("SECRET_PIN_INVALID", service)
			}
			in[i] = p
		}
		return nil
	}
	for _, name := range mapKeys(c.Services) {
		s := c.Services[name]
		if err := pin(name, "secrets.from", s.Sfc.Sources); err != nil {
			return err
		}
		if err := pin(name, "secrets.socket", s.Sfc.Socket); err != nil {
			return err
		}
		c.Services[name] = s
	}
	return nil
}

// unpinned is s with the name its app-scope ID of app was made from.
func unpinned(app string, s Selector) Selector {
	id := s.Secret
	if s.Group != "" {
		id = s.Group
	}
	a, ok := secrets.ParseAppScopeID(id)
	if !ok || a.App != app || a.Name == "" {
		return s
	}
	if s.Group != "" {
		s.Group = a.Name
	} else {
		s.Secret = a.Name
	}
	return s
}

func (c Compose) vaultAlias(s Selector) bool {
	v := c.Sfc.Vault
	if v == nil {
		return false
	}
	if s.Secret != "" {
		_, ok := v.Tree.Secrets[s.Secret]
		return ok
	}
	_, ok := v.Tree.Groups[s.Group]
	return ok
}

// pinnedSelectors accepts bound as compile's pin of the declared selectors:
// each declared one keeps its explicit scope, and an unscoped or app one may
// only be pinned to the same name (an app-scope ID ending in --NAME).
func pinnedSelectors(declared, bound []Selector, app string) ([]Selector, bool) {
	if len(declared) != len(bound) {
		return declared, false
	}
	if len(declared) == 0 {
		return declared, true
	}
	out := make([]Selector, len(declared))
	for i, d := range declared {
		p := bound[i]
		name, id := d.Secret, p.Secret
		if d.Group != "" {
			name, id = d.Group, p.Group
		}
		if (d.Group == "") != (p.Group == "") || id == "" {
			return declared, false
		}
		switch {
		case d.Scope == SecretScopeTenant || d.Scope == SecretScopeCluster:
			if p != d {
				return declared, false
			}
		case p.Scope == SecretScopeApp:
			if !strings.HasSuffix(id, "--"+app+"--"+name) {
				return declared, false
			}
		case d.Scope == SecretScopeAny && (p.Scope == SecretScopeTenant || p.Scope == SecretScopeCluster):
			if id != name {
				return declared, false
			}
		default:
			return declared, false
		}
		out[i] = p
	}
	return out, true
}
