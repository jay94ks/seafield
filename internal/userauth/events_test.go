// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/eventlog"
)

func TestEventQueryIsOnlyItsParams(t *testing.T) {
	q, _ := json.Marshal(eventlog.Query{Tenant: "team", App: "shop", Kind: "task-exited", Limit: 1})
	base := Request{Schema: 1, Method: "events", Params: q}
	if _, typed, ok := base.typedMethod(); !typed || !ok {
		t.Fatal("typed event query rejected")
	}
	for _, edit := range []func(*Request){
		func(r *Request) { r.Params = json.RawMessage(`{"Limit":101}`) },
		func(r *Request) { r.Params = json.RawMessage(`{"App":"shop"}`) },
	} {
		bad := base
		edit(&bad)
		if _, _, ok := bad.typedMethod(); ok {
			t.Fatal("mixed event query accepted")
		}
	}
}

func TestEventCursorExpiryIsDistinctFromDeniedAndUnavailable(t *testing.T) {
	for _, pair := range []struct {
		err  error
		code string
	}{{eventlog.ErrCursorExpired, "CURSOR_EXPIRED"}, {eventlog.ErrInvalid, "denied"}, {access.ErrDenied, "denied"}, {eventlog.ErrUnavailable, "unavailable"}} {
		s := Service{EventReader: func(context.Context, cluster.View, access.Session, eventlog.Query) (eventlog.Page, error) {
			return eventlog.Page{}, pair.err
		}}
		p, code := s.eventQuery(context.Background(), cluster.View{}, access.Session{}, eventlog.Query{})
		if code != pair.code || p.Items != nil {
			t.Fatal("event failure mislabeled as an empty healthy page", code)
		}
	}
}

// A page with an event of a newer sfcd reads on: a kind this build does not
// know is kept, and an event it cannot read is left out and said so.
func TestEventsPageReadsOnPastANewerEvent(t *testing.T) {
	item := func(id, kind string) eventlog.Item {
		return eventlog.Item{ID: id, Cursor: id, SourceNode: "node-a", Event: eventlog.Event{Kind: kind, Scope: "cluster", At: 1}}
	}
	page := func(items ...eventlog.Item) eventlog.Page {
		return eventlog.Page{Schema: 1, Cursor: "end", Items: items}
	}
	got, err := readableEvents(page(item("1", "user-deleted"), item("2", "a-newer-kind"), item("3", "user-deleted")), eventlog.Query{})
	if err != nil || len(got.Items) != 3 || got.Items[1].Kind != "a-newer-kind" || got.Cursor != "end" || got.Incomplete || got.Gap {
		t.Fatalf("a newer kind: %+v %v", got, err)
	}
	if got.Items[1].Event.Valid() {
		t.Fatal("a kind this build does not know may be stored")
	}
	for name, bad := range map[string]eventlog.Item{
		"kind":   item("2", "not a kind\n"),
		"scope":  {ID: "2", Cursor: "2", Event: eventlog.Event{Kind: "a-newer-kind", Scope: "planet", At: 1}},
		"detail": {ID: "2", Cursor: "2", Event: eventlog.Event{Kind: "user-deleted", Scope: "cluster", At: 1, Detail: eventlog.Detail{Code: "a\nb"}}},
	} {
		got, err = readableEvents(page(item("1", "user-deleted"), bad, item("3", "user-deleted")), eventlog.Query{})
		if err != nil || len(got.Items) != 2 || got.Items[1].ID != "3" || got.Cursor != "end" || !got.Incomplete || !got.Gap {
			t.Fatalf("an unreadable event (%s): %+v %v", name, got, err)
		}
	}
	// Another tenant's event is refused, not left out.
	if _, err = readableEvents(page(item("1", "user-deleted")), eventlog.Query{Tenant: "team"}); err == nil {
		t.Fatal("an event outside the query was accepted")
	}
}
