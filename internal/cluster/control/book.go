// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
)

// Book is everything control knows about one Raft book: its root key, the
// actions that write it, how it reduces, who may write it and which node
// reports it admits. A book declares itself once (one value in its own file)
// and is listed once in books (books.go); dispatch reads only that list.
// See devel/refactor/18-sfcd-structure.md.
//
// A book owns Key and every state key under Key+"/" (R17 checkpoint rule).
type Book struct {
	Key string

	// Actions are the user/operator action names that CommandKey maps to Key.
	Actions []string

	// Reduce applies every command whose Key is this book, whatever its kind.
	// A book that only accepts some kinds refuses the rest itself.
	Reduce func(p Policy, s state.State, cmd state.Command) (map[string][]byte, state.Code)

	// Authorize decides a signed user operation for one of Actions. When
	// OwnScope is false it runs after the account's action scope
	// (Catalog.OperationAllowed); when true it replaces that check and must
	// apply it itself where needed. Nil keeps the shared fallback.
	Authorize func(p Policy, s state.State, c access.Catalog, op UserOperation) error
	OwnScope  bool

	// AdmitReport checks a node ("node/" actor) command for this book before
	// it is proposed. With ReportOnly it applies only to ModuleReport commands;
	// other node commands fall through to the shared admission.
	AdmitReport func(p Policy, s state.State, cmd state.Command) error
	ReportOnly  bool

	// Events projects the event log rows a committed command on this book
	// produced. It runs for every applied user operation or node report on
	// the book; a hook that only diffs the book checks e.rootChanged (or is
	// wrapped in rootEvents).
	Events func(p Policy, e EventInput, emit eventEmitter) error

	// TenantGone drops this book's records of tenants the new catalog c no
	// longer holds, inside the same catalog command (checkpoint): a book
	// with per-tenant records (DNS upstreams, egress lists, contract in
	// devel/proposals/netpolicy-common.md section 4) declares it instead of
	// the catalog knowing its keys. It returns only the writes it needs
	// (a nil value deletes a key); nil for a book with nothing to drop.
	TenantGone func(p Policy, s state.State, c access.Catalog) (map[string][]byte, state.Code)
}

// tenantGoneWrites runs every book's TenantGone for catalog c.
// A book may write only its own keys.
func tenantGoneWrites(p Policy, s state.State, c access.Catalog, list []*Book) (map[string][]byte, state.Code) {
	var out map[string][]byte
	for _, b := range list {
		if b.TenantGone == nil {
			continue
		}
		writes, code := b.TenantGone(p, s, c)
		if code != state.Applied {
			return nil, code
		}
		for k, v := range writes {
			if k != b.Key && !strings.HasPrefix(k, b.Key+"/") {
				return nil, state.Invalid
			}
			if out == nil {
				out = map[string][]byte{}
			}
			out[k] = v
		}
	}
	return out, state.Applied
}

// EventInput is what ProjectEvents knows about one applied command.
type EventInput struct {
	Before, After state.State
	Command       state.Command
	// Origin is the signed user operation (nil for a node report).
	Origin *UserOperation
	// At (seconds), Action, Tenant and App are the command's header: the
	// user operation's time and action, or the node report's own fields.
	At                  uint64
	Action, Tenant, App string
	// Base carries the operation id and the user's reason into each event.
	Base eventlog.Detail
}

// rootChanged reports whether the command changed its book's root object.
func (e EventInput) rootChanged() bool {
	return e.Before.Object(e.Command.Key) != e.After.Object(e.Command.Key)
}

// rootEvents adapts a hook that only diffs the book before and after, so it
// runs only when the book's root object changed.
func rootEvents(f func(p Policy, before, after state.State, emit eventEmitter) error) func(Policy, EventInput, eventEmitter) error {
	return func(p Policy, e EventInput, emit eventEmitter) error {
		if !e.rootChanged() {
			return nil
		}
		return f(p, e.Before, e.After, emit)
	}
}

// eventEmitter appends one projected event (see ProjectEvents).
type eventEmitter func(kind, scope string, target eventlog.Target, detail eventlog.Detail)

var (
	bookByKey    map[string]*Book
	bookByAction map[string]*Book
	bookRoots    []string
	// tenantGoneBooks are the books with a TenantGone hook, in books order.
	tenantGoneBooks []*Book
)

func init() {
	if err := indexBooks(books); err != nil {
		panic(err)
	}
}

// indexBooks builds the lookup tables and refuses a list a new book would
// break: an empty or duplicate key, one key under another, or an action name
// two books claim.
func indexBooks(list []Book) error {
	byKey := map[string]*Book{}
	byAction := map[string]*Book{}
	roots := make([]string, 0, len(list))
	var gone []*Book
	for i := range list {
		b := &list[i]
		if b.TenantGone != nil {
			gone = append(gone, b)
		}
		if !strings.HasPrefix(b.Key, "control/") || b.Reduce == nil {
			return fmt.Errorf("control book %q: key or reducer missing", b.Key)
		}
		for _, other := range roots {
			if other == b.Key || strings.HasPrefix(b.Key, other+"/") || strings.HasPrefix(other, b.Key+"/") {
				return fmt.Errorf("control book %q overlaps %q", b.Key, other)
			}
		}
		if b.OwnScope && b.Authorize == nil {
			return fmt.Errorf("control book %q: OwnScope without Authorize", b.Key)
		}
		if b.ReportOnly && b.AdmitReport == nil {
			return fmt.Errorf("control book %q: ReportOnly without AdmitReport", b.Key)
		}
		for _, action := range b.Actions {
			if action == "" {
				return fmt.Errorf("control book %q: empty action", b.Key)
			}
			if prior, dup := byAction[action]; dup {
				return fmt.Errorf("control action %q in both %q and %q", action, prior.Key, b.Key)
			}
			byAction[action] = b
		}
		byKey[b.Key] = b
		roots = append(roots, b.Key)
	}
	bookByKey, bookByAction, bookRoots, tenantGoneBooks = byKey, byAction, roots, gone
	return nil
}

// bookFor returns the book whose root is key.
func bookFor(key string) (*Book, bool) {
	b, ok := bookByKey[key]
	return b, ok
}

// actionBook returns the book that owns action.
func actionBook(action string) (*Book, bool) {
	b, ok := bookByAction[action]
	return b, ok
}

// authorizeCluster is the Authorize of an action any cluster manager may run.
func authorizeCluster(p Policy, _ state.State, c access.Catalog, op UserOperation) error {
	return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, "", access.ManageCluster, "")
}

// catalogScope adapts an Authorize that reads only the catalog.
func catalogScope(f func(Policy, access.Catalog, UserOperation) error) func(Policy, state.State, access.Catalog, UserOperation) error {
	return func(p Policy, _ state.State, c access.Catalog, op UserOperation) error { return f(p, c, op) }
}

// BookActions lists every action a control book owns, sorted: the names
// CommandKey routes to a book root rather than defaulting to the catalog.
func BookActions() []string {
	out := make([]string, 0, len(bookByAction))
	for action := range bookByAction {
		out = append(out, action)
	}
	slices.Sort(out)
	return out
}

// BookAction reports whether a control book owns action (Book.Actions):
// the one source of action names that request routing checks against.
func BookAction(action string) bool {
	_, ok := actionBook(action)
	return ok
}

// tenantGoneKey reports whether key is one the books' TenantGone writes hold.
func tenantGoneKey(writes map[string][]byte, key string) bool {
	return slices.ContainsFunc(tenantGoneBooks, func(b *Book) bool { return checkpointPatchKey(writes, b.Key, key) })
}

// finishClearedWrites are the books' own writes of a finish-tenant-retirement
// entry that names AppTenantFinishBooksV1: what its patch may hold beside the
// catalog's keys. None without the feature.
func (p Policy) finishClearedWrites(s state.State, cmd state.Command, c access.Catalog, op UserOperation) (map[string][]byte, state.Code) {
	var q TenantRetirementSelection
	if op.Change.Action != "finish-tenant-retirement" || !cmd.Uses(buildinfo.From(buildinfo.AppTenantFinishBooksV1)) || canonical(op.Change.Payload, &q) != nil {
		return nil, state.Applied
	}
	finished, err := c.FinishTenantRetirement(op.Change.Principal, q.Tenant, q.Operation, op.Change.Expected, nil)
	if err != nil {
		return nil, state.Invalid
	}
	return tenantGoneWrites(p, s, finished, tenantGoneBooks)
}
