// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/secrets"
)

// secretResolver looks up an app's secret selectors app → tenant → cluster
// (devel/design/app-secrets.md 4절). Each step checks only that the name
// exists there: the first one found is pinned, and its ACL and Group
// approvals are checked by the approval plan on it, never by falling through
// to the next step.
func secretResolver(trees map[string]secrets.Tree, tenant string) deployment.SecretResolver {
	return func(app string, s deployment.Selector) (deployment.Selector, string, string) {
		name, group := s.Secret, s.Group != ""
		if group {
			name = s.Group
		}
		pinned := func(scope, id string) deployment.Selector {
			p := deployment.Selector{Scope: scope, Secret: id}
			if group {
				p = deployment.Selector{Scope: scope, Group: id}
			}
			return p
		}
		kindOK := func(o secrets.Object) bool { return (o.Kind == secrets.Group) == group }
		look := func(scope string) (deployment.Selector, string, bool) {
			switch scope {
			case deployment.SecretScopeApp:
				t, ok := trees[tenant]
				if !ok {
					return deployment.Selector{}, "", false
				}
				live, ok, _ := t.AppScope(app)
				if !ok {
					return deployment.Selector{}, "", false
				}
				id, ok := secrets.AppScopeObjectID(live.Gen, app, name)
				if !ok {
					return deployment.Selector{}, "", false
				}
				if o, ok := t.Live(id); ok {
					if !kindOK(o) {
						return deployment.Selector{}, "SECRET_NOT_FOUND", true
					}
					return pinned(scope, id), "", true
				}
			case deployment.SecretScopeTenant, deployment.SecretScopeCluster:
				realm := tenant
				if scope == deployment.SecretScopeCluster {
					realm = ""
				}
				t, ok := trees[realm]
				if !ok {
					return deployment.Selector{}, "", false
				}
				if _, shaped := secrets.ParseAppScopeID(name); shaped || name == secrets.AppsGroup {
					// Another app's object is never named directly.
					return deployment.Selector{}, "SECRET_APP_SCOPE", true
				}
				if o, ok := t.Live(name); ok && !t.InAppScopes(name) {
					if !kindOK(o) {
						return deployment.Selector{}, "SECRET_NOT_FOUND", true
					}
					return pinned(scope, name), "", true
				}
			}
			return deployment.Selector{}, "", false
		}
		order := []string{deployment.SecretScopeApp, deployment.SecretScopeTenant, deployment.SecretScopeCluster}
		if s.Scope != deployment.SecretScopeAny {
			order = []string{s.Scope}
		}
		for _, scope := range order {
			if p, code, found := look(scope); found {
				if code != "" {
					return deployment.Selector{}, code, scope + " has " + name + " of another kind"
				}
				return p, "", ""
			}
		}
		where := "looked in app " + app + ", tenant " + tenant + ", cluster"
		if s.Scope != deployment.SecretScopeAny {
			where = "looked in " + s.Scope
		}
		return deployment.Selector{}, "SECRET_NOT_FOUND", where
	}
}
