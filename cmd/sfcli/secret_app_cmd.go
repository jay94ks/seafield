// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/secrets"
)

// App-scope secrets (devel/design/app-secrets.md S4). --app APP names objects
// of the app's own scope by their short name: sfcli maps NAME to the stored
// ID a<gen>--APP--NAME of the app's live scope, and a create without --parent
// goes straight under the scope Group (opening it when the app has none).
// The server keeps every app-scope rule; this is only the naming.

// registerApp is register plus --app, for the commands that take it.
func (v *vaultScope) registerApp(fs *flag.FlagSet) {
	v.register(fs)
	fs.StringVar(&v.app, "app", "", "use the secrets of `app`'s own scope (short names)")
}

func (v vaultScope) checkApp() error {
	if v.app == "" {
		return nil
	}
	if v.all {
		return cli.Usagef("--app and --all cannot be used together: app secrets live in the tenant's tree")
	}
	return validSecretID("app", v.app)
}

func (v vaultScope) summary(realm string) string {
	if v.app == "" {
		return scopeSummary(realm)
	}
	return " --app " + v.app + scopeSummary(realm)
}

// appScope is the app's live scope Group, or (live false) the scope a first
// create would open: the same rule as secrets.Tree.AppScope.
func (t vaultTree) appScope(app string) (scope secrets.AppScopeID, live bool) {
	next := uint64(1)
	for _, r := range t.rows {
		o := r.Object
		if o == nil || o.Parent != secrets.AppsGroup || o.Kind != secrets.Group {
			continue
		}
		a, ok := secrets.ParseAppScopeID(o.ID)
		if !ok || a.App != app || a.Name != "" {
			continue
		}
		if o.Status != secrets.Retired {
			return a, true
		}
		next = max(next, a.Gen+1)
	}
	return secrets.AppScopeID{Gen: next, App: app}, false
}

// objectID maps NAME to its stored ID; without --app it is NAME itself.
func (v vaultScope) objectID(t vaultTree, name string) (string, error) {
	if v.app == "" {
		return name, nil
	}
	scope, _ := t.appScope(v.app)
	id, ok := secrets.AppScopeObjectID(scope.Gen, v.app, name)
	if !ok {
		return "", cli.Usagef("%q cannot name a secret of app %s (reserved, contains \"--\", or the ID would pass 63 characters)", name, v.app)
	}
	return id, nil
}

// vaultEntry is vaultObject with --app naming.
func (g *globals) vaultEntry(c *cli.Context, s *session, realm string, v vaultScope, name string) (vaultTree, secrets.Object, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	t, err := readVaultTree(ctx, s, realm)
	if err != nil {
		return t, secrets.Object{}, err
	}
	id, err := v.objectID(t, name)
	if err != nil {
		return t, secrets.Object{}, err
	}
	o, ok := t.object(id)
	if !ok {
		if v.app != "" {
			return t, o, fmt.Errorf("app %s has no group or secret %s in %s", v.app, name, realmName(realm))
		}
		return t, o, fmt.Errorf("%s has no group or secret %s", realmName(realm), id)
	}
	return t, o, nil
}

// createParent is the parent a create under --app goes to.
func (v vaultScope) createParent(t vaultTree, parent string) (string, error) {
	if v.app == "" {
		return parent, nil
	}
	if parent == "" {
		scope, _ := t.appScope(v.app)
		return scope.Group(), nil
	}
	return v.objectID(t, parent)
}

// scopeObjects lists the app scope's objects that are not retired, the scope
// Group first, each Group before its entries.
func (t vaultTree) scopeObjects(scope secrets.AppScopeID) []secrets.Object {
	var out []secrets.Object
	var walk func(id string, depth int)
	walk = func(id string, depth int) {
		o, ok := t.object(id)
		if !ok || o.Status == secrets.Retired || depth > 64 {
			return
		}
		out = append(out, o)
		for _, e := range o.Entries {
			walk(e, depth+1)
		}
	}
	walk(scope.Group(), 0)
	return out
}

func secretResolveCommand(g *globals) *cli.Command {
	var app string
	return &cli.Command{
		Name:  "resolve",
		Args:  "NAME",
		Short: "Show which scope an app's unscoped secret NAME comes from",
		Long: `An app that names a secret without app/, tenant/ or cluster/ gets it from
the first scope that has the name: its own app scope, then the tenant, then
the cluster. This shows that choice and the scopes it hides, as planning
makes it. It shows names only, never values.`,
		Flags: func(fs *flag.FlagSet) { fs.StringVar(&app, "app", "", "the `app` that uses the name") },
		Run: func(c *cli.Context, args []string) error {
			if err := secretArgs(args, 1, "resolve needs one secret name"); err != nil {
				return err
			}
			if err := validSecretID("app", app); err != nil {
				return cli.Usagef("resolve needs --app APP")
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			tenant, err := g.Tenant(s, true)
			if err != nil {
				return err
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			found, err := resolveSecretName(ctx, s, tenant, app, args[0])
			if err != nil {
				return err
			}
			return cli.Print(c.Out, g.output.Format(), found, func() cli.Rows {
				rows := cli.Rows{Header: []string{"scope", "id", "kind", "status", "used"}}
				for _, f := range found {
					rows.Add(f.Scope, f.ID, f.Kind, f.Status, f.Used)
				}
				return rows
			})
		},
	}
}

type resolvedName struct {
	Scope, ID, Kind, Status, Note string `json:",omitempty"`
	Used                          bool
}

// resolveSecretName mirrors control.secretResolver on the trees the caller can
// read: the first live match is used, later ones are hidden by it.
func resolveSecretName(ctx context.Context, s *session, tenant, app, name string) ([]resolvedName, error) {
	t, err := readVaultTree(ctx, s, tenant)
	if err != nil {
		return nil, err
	}
	found := []resolvedName{}
	add := func(scope, id string, o secrets.Object) {
		found = append(found, resolvedName{Scope: scope, ID: id, Kind: string(o.Kind), Status: string(o.Status), Used: len(found) == 0})
	}
	if scope, live := t.appScope(app); live {
		if id, ok := secrets.AppScopeObjectID(scope.Gen, app, name); ok {
			if o, ok := t.object(id); ok && o.Status != secrets.Retired {
				add("app", id, o)
			}
		}
	}
	if o, ok := t.object(name); ok && o.Status != secrets.Retired && name != secrets.AppsGroup {
		add("tenant", name, o)
	}
	ct, err := readVaultTree(ctx, s, "")
	switch {
	case err != nil:
		found = append(found, resolvedName{Scope: "cluster", Note: "not readable: " + err.Error()})
	default:
		if o, ok := ct.object(name); ok && o.Status != secrets.Retired {
			add("cluster", name, o)
		}
	}
	if len(found) == 0 || found[0].ID == "" {
		return found, fmt.Errorf("no scope has secret %s for app %s", name, app)
	}
	return found, nil
}

func secretPurgeCommand(g *globals) *cli.Command {
	var app string
	var dryRun bool
	return &cli.Command{
		Name:  "purge",
		Short: "Remove every secret of an app's own scope (when the app is deleted)",
		Long: `Revokes and then retires every group and secret of the app's own scope,
the entries before their group, one change at a time. Retiring refuses a
secret a running app still uses, so purge the scope after the app is
deleted. Builtin values go from the voters once nothing uses them; external
Vault objects are not deleted. A new scope for the same app later gets new
IDs, so old approvals never come back.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&app, "app", "", "the `app` whose scope is removed")
			fs.BoolVar(&dryRun, "dry-run", false, "show what would be removed and stop")
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("purge takes no arguments; name the app with --app")
			}
			if err := validSecretID("app", app); err != nil {
				return cli.Usagef("purge needs --app APP")
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			tenant, err := g.Tenant(s, true)
			if err != nil {
				return err
			}
			read := func() (vaultTree, error) {
				ctx, cancel := g.Deadline(c)
				defer cancel()
				return readVaultTree(ctx, s, tenant)
			}
			t, err := read()
			if err != nil {
				return err
			}
			scope, live := t.appScope(app)
			if !live {
				fmt.Fprintf(c.Err, "App %s has no secrets of its own in %s.\n", app, realmName(tenant))
				return nil
			}
			// Revoking first would stop the next deploy of a running app; refuse
			// before any change while the app still uses its scope.
			ctx, cancel := g.Deadline(c)
			rows, err := readPublicRows(ctx, s, "vault-usages", tenant, control.PublicReadQuery{Name: scope.Group()})
			cancel()
			if err != nil {
				return err
			}
			for _, r := range rows {
				if u := r.SecretUsage; u != nil && u.Live {
					return cli.ExitError{Code: 3, Err: fmt.Errorf("app %s still uses its secrets (%s/%s on %s); delete the app first", app, u.App, u.Service, u.Node)}
				}
			}
			objects := t.scopeObjects(scope)
			names := make([]string, 0, len(objects))
			for _, o := range objects {
				names = append(names, o.ID)
			}
			impact := fmt.Sprintf("Remove the %d groups and secrets of app %s in %s (%v). External Vault objects are not deleted.", len(objects), app, realmName(tenant), names)
			f := changeFlags{dryRun: dryRun}
			if ok, err := g.confirm(c, &f, impact); !ok || err != nil {
				return err
			}
			// Each step re-reads the tree: one change moves the revisions the
			// next one is checked against.
			for range 2*len(objects) + 2 {
				o, action, done := purgeStep(t.scopeObjects(scope))
				if done {
					fmt.Fprintf(c.Err, "Removed the secrets of app %s.\n", app)
					return nil
				}
				id := cli.NewID()
				summary := "secret " + map[string]string{"vault-revoke": "revoke", "vault-retire": "retire"}[action] + " " + o.ID + scopeSummary(tenant)
				if err := sendResult(g.send(c, s, change{Summary: summary, ID: id, Action: action, Expected: o.Revision, Payload: control.VaultSelection{Realm: tenant, ID: o.ID}})); err != nil {
					return fmt.Errorf("%s of %s: %w", action, o.ID, err)
				}
				fmt.Fprintf(c.Err, "%s %s: operation %s.\n", action, o.ID, id)
				if t, err = read(); err != nil {
					return err
				}
			}
			return errors.New("the app scope kept changing while it was purged; run purge again")
		},
	}
}

// purgeStep picks the next change: revoke the first object not yet revoking,
// then retire the last revoking one without entries (leaves first).
func purgeStep(objects []secrets.Object) (secrets.Object, string, bool) {
	if len(objects) == 0 {
		return secrets.Object{}, "", true
	}
	for _, o := range objects {
		if o.Status != secrets.Revoking {
			return o, "vault-revoke", false
		}
	}
	for _, o := range slices.Backward(objects) {
		if len(o.Entries) == 0 {
			return o, "vault-retire", false
		}
	}
	return objects[len(objects)-1], "vault-retire", false
}
