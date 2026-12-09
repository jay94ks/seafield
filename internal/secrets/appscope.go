// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"errors"
	"strconv"
	"strings"
)

// App scope (devel/design/app-secrets.md 2절). App-scope objects live in the
// tenant tree under the reserved Group AppsGroup. Object IDs are flat per tree,
// so each app scope gets its own ID prefix:
//
//	apps                    reserved Group under the tenant root
//	a<gen>--<app>           the app's scope Group (gen starts at 1)
//	a<gen>--<app>--<name>   a Secret or Group of that app scope
//
// gen grows when an app scope is purged and the app is made again, so the new
// scope never shares IDs (or approvals) with the retired one. Neither <app> nor
// <name> contains "--", and the whole ID stays an identifier (63 chars at most),
// so the stored format is unchanged.
const AppsGroup = "apps"

var (
	// ErrReservedName refuses a human create of a reserved name (app, tenant,
	// cluster, group, apps) or of an ID shaped like an app-scope ID outside the
	// app-scope rules.
	ErrReservedName = errors.New("secret name is reserved")
	// ErrAppScope refuses a create, move or use that crosses an app scope.
	ErrAppScope = errors.New("secret app scope violation")
)

var reservedNames = map[string]bool{"app": true, "tenant": true, "cluster": true, "group": true, AppsGroup: true}

// ReservedName reports whether name may not name a human Secret or Group.
func ReservedName(name string) bool { return reservedNames[name] }

// AppScopeID is the parsed form of an app-scope ID. Name is empty for the
// scope Group itself.
type AppScopeID struct {
	Gen       uint64
	App, Name string
}

func (a AppScopeID) Group() string { return "a" + strconv.FormatUint(a.Gen, 10) + "--" + a.App }
func (a AppScopeID) ID() string {
	if a.Name == "" {
		return a.Group()
	}
	return a.Group() + "--" + a.Name
}

// appPart is one "--"-free part of an app-scope ID.
func appPart(s string) bool {
	return identifier(s) && !strings.Contains(s, "--") && !strings.HasSuffix(s, "-")
}

// ParseAppScopeID parses a<gen>--<app>[--<name>]. ok is false for every other
// ID, including malformed ones that merely look like app-scope IDs; use
// appShaped for the reservation check.
func ParseAppScopeID(id string) (AppScopeID, bool) {
	if !identifier(id) || !appShaped(id) {
		return AppScopeID{}, false
	}
	head, rest, _ := strings.Cut(id[1:], "--")
	gen, err := strconv.ParseUint(head, 10, 64)
	if err != nil || gen == 0 || head[0] == '0' {
		return AppScopeID{}, false
	}
	app, name, _ := strings.Cut(rest, "--")
	if !appPart(app) || strings.Contains(rest, "--") && !appPart(name) || ReservedName(name) {
		return AppScopeID{}, false
	}
	return AppScopeID{gen, app, name}, true
}

// appShaped reports IDs starting with a<digits>--: those are kept for app
// scopes even when malformed, so a human ID never collides with one.
func appShaped(id string) bool {
	if len(id) < 4 || id[0] != 'a' {
		return false
	}
	i := 1
	for i < len(id) && id[i] >= '0' && id[i] <= '9' {
		i++
	}
	return i > 1 && strings.HasPrefix(id[i:], "--")
}

// AppScopeObjectID names the app-scope object name of app in scope gen.
func AppScopeObjectID(gen uint64, app, name string) (string, bool) {
	a := AppScopeID{gen, app, name}
	id := a.ID()
	if p, ok := ParseAppScopeID(id); !ok || p != a || name == "" {
		return "", false
	}
	return id, true
}

// AppScope returns the app's live scope Group, or ok false when the app has
// none. Next is the gen a new scope for app takes: the live gen, or one past
// every retired scope of the app.
func (t Tree) AppScope(app string) (group AppScopeID, live bool, next uint64) {
	next = 1
	if t.tenant == "" {
		return AppScopeID{}, false, next
	}
	apps, ok := t.objects[AppsGroup]
	if !ok || apps.Parent != t.root {
		return AppScopeID{}, false, next
	}
	for id, o := range t.objects {
		a, ok := ParseAppScopeID(id)
		if !ok || a.App != app || a.Name != "" || o.Parent != AppsGroup || o.Kind != Group {
			continue
		}
		if o.Status != Retired {
			return a, true, a.Gen
		}
		if a.Gen >= next {
			next = a.Gen + 1
		}
	}
	return AppScopeID{}, false, next
}

// appScopeOf is the app scope that id sits in: ok false for objects outside the
// apps subtree. apps itself has inApps true and no scope.
func (t Tree) appScopeOf(id string) (scope AppScopeID, inApps bool) {
	path, err := t.path(id)
	if err != nil {
		return AppScopeID{}, false
	}
	for i, o := range path {
		if o.ID != AppsGroup || o.Parent != t.root {
			continue
		}
		if i+1 >= len(path) {
			return AppScopeID{}, true
		}
		a, _ := ParseAppScopeID(path[i+1].ID)
		a.Name = ""
		return a, true
	}
	return AppScopeID{}, false
}

// appUseAllowed is the central app-scope check for a selection path: a path
// through apps is only usable by the app owning that scope.
func appUseAllowed(path []Object, root, app string) bool {
	for i, o := range path {
		if o.ID != AppsGroup || o.Parent != root {
			continue
		}
		if i+1 >= len(path) {
			return false
		}
		a, ok := ParseAppScopeID(path[i+1].ID)
		return ok && a.Name == "" && a.App == app
	}
	return true
}

// createScope checks the app-scope rules of a human Create. fresh is true when
// the create opens the app's scope: Create then adds apps (when missing) and
// the scope Group in the same revision.
func (t Tree) createScope(o Object) (scope AppScopeID, fresh bool, err error) {
	if ReservedName(o.ID) {
		return AppScopeID{}, false, ErrReservedName
	}
	if !appShaped(o.ID) {
		if _, in := t.appScopeOf(o.Parent); in {
			return AppScopeID{}, false, ErrAppScope
		}
		return AppScopeID{}, false, nil
	}
	a, ok := ParseAppScopeID(o.ID)
	if !ok || a.Name == "" {
		return AppScopeID{}, false, ErrReservedName
	}
	if t.tenant == "" {
		return AppScopeID{}, false, ErrAppScope
	}
	if apps, ok := t.objects[AppsGroup]; ok && (apps.Parent != t.root || apps.Kind != Group || apps.Status != Active) {
		return AppScopeID{}, false, ErrReservedName
	}
	live, ok, next := t.AppScope(a.App)
	if ok {
		if a.Gen != live.Gen {
			return AppScopeID{}, false, ErrAppScope
		}
		if s, in := t.appScopeOf(o.Parent); o.Parent != live.Group() && (!in || s != live) {
			return AppScopeID{}, false, ErrAppScope
		}
		return live, false, nil
	}
	a.Name = ""
	if a.Gen != next || o.Parent != a.Group() {
		return AppScopeID{}, false, ErrAppScope
	}
	if _, taken := t.objects[a.Group()]; taken {
		return AppScopeID{}, false, ErrPolicy
	}
	return a, true, nil
}

// openAppScope adds apps (when missing) and the scope Group of a to n, a tree
// already cloned for the create's revision.
func (n Tree) openAppScope(a AppScopeID) {
	group := func(id, parent string) {
		acl, _ := canonicalACL(ACL{})
		n.objects[id] = Object{ID: id, Parent: parent, Kind: Group, Generation: n.revision, Revision: n.revision, PolicyRevision: n.revision, Status: Active, ACL: acl}
		p := ownObject(n.objects[parent])
		p.Entries = append(p.Entries, id)
		p.Revision = n.revision
		n.objects[parent] = p
	}
	if _, ok := n.objects[AppsGroup]; !ok {
		group(AppsGroup, n.root)
	}
	group(a.Group(), AppsGroup)
}

// moveScope keeps moves inside one app scope: an object in an app scope only
// moves within it, an object outside never moves in, and apps and scope Groups
// never move.
func (t Tree) moveScope(id, parent string) error {
	if id == AppsGroup {
		return ErrAppScope
	}
	if a, ok := ParseAppScopeID(id); ok && a.Name == "" {
		return ErrAppScope
	}
	from, fin := t.appScopeOf(id)
	to, tin := t.appScopeOf(parent)
	if fin != tin || from != to || tin && to == (AppScopeID{}) {
		return ErrAppScope
	}
	return nil
}

// Live is the object id when it exists and is not retired.
func (t Tree) Live(id string) (Object, bool) {
	o, ok := t.objects[id]
	if !ok || o.Status == Retired {
		return Object{}, false
	}
	return ownObject(o), true
}

// InAppScopes reports whether id is apps or under it.
func (t Tree) InAppScopes(id string) bool {
	_, in := t.appScopeOf(id)
	return in
}
