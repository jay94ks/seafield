// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/events"
)

func eventsRec(seq uint64, action string) EventsRecord {
	return EventsRecord{Seq: seq, Boot: "b1", Event: events.Message{Type: events.ContainerEventType, Action: events.Action(action)}}
}

// testConsumer makes the consumer quick and quiet for tests.
func testConsumer(t *testing.T, handlers []EventsHandler, save func(EventsCursor) error) *EventsConsumer {
	t.Helper()
	c, err := NewEventsConsumer(handlers, EventsCursor{}, save)
	if err != nil {
		t.Fatal(err)
	}
	c.logf = func(string, ...any) {}
	c.warnf = func(string, ...any) {}
	c.retryWait = time.Millisecond
	return c
}

// settle waits until every lane has caught up and saved.
func settle(t *testing.T, c *EventsConsumer) {
	t.Helper()
	idle := func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, l := range c.lanes {
			if l.running {
				return false
			}
		}
		return true
	}
	for i := 0; i < 2000; i++ {
		if c.Current() && idle() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("lanes did not catch up")
}

func TestEventsConsumerDispatchesRescansAndKeepsCursor(t *testing.T) {
	var mu sync.Mutex
	var dies, all []uint64
	rescans := 0
	var rescanErr error
	var saved EventsCursor
	state := func() ([]uint64, []uint64, int, EventsCursor) {
		mu.Lock()
		defer mu.Unlock()
		return append([]uint64(nil), dies...), append([]uint64(nil), all...), rescans, saved
	}
	c := testConsumer(t, []EventsHandler{
		{Name: "restart", Wants: func(m events.Message) bool { return m.Action == "die" }, Handle: func(_ context.Context, r EventsRecord) error {
			mu.Lock()
			dies = append(dies, r.Seq)
			mu.Unlock()
			return errors.New("handler failure does not stop the feed")
		}, Rescan: func(context.Context) error { mu.Lock(); defer mu.Unlock(); rescans++; return rescanErr }},
		{Name: "all", Handle: func(_ context.Context, r EventsRecord) error {
			mu.Lock()
			all = append(all, r.Seq)
			mu.Unlock()
			return nil
		}},
	}, func(c EventsCursor) error { mu.Lock(); saved = c; mu.Unlock(); return nil })
	ctx := context.Background()
	if err := c.Subscribed(ctx, EventsSubscribed{Reply: Reply{Result: OpsApplied}, Boot: "b1", Last: 0}); err != nil {
		t.Fatal(err)
	}
	settle(t, c)
	if _, _, n, cur := state(); n != 1 || cur.Boot != "b1" {
		t.Fatalf("first boot: rescans %d cursor %+v", n, cur)
	}
	if err := c.Apply(ctx, EventsBatch{Boot: "b1", Records: []EventsRecord{eventsRec(1, "start"), eventsRec(2, "die"), eventsRec(2, "die")}}); err != nil {
		t.Fatal(err)
	}
	settle(t, c)
	// A failing Handle is tried 1+eventsRetries times, for that handler only.
	if d, a, n, cur := state(); len(d) != 1+eventsRetries || len(a) != 2 || cur.Last != 2 || n != 1 {
		t.Fatalf("dispatch: dies %v all %v cursor %+v rescans %d", d, a, cur, n)
	}
	// A gap marks views stale; a failing rescan is tried again until it works.
	mu.Lock()
	rescanErr = errors.New("engine busy")
	mu.Unlock()
	if err := c.Apply(ctx, EventsBatch{Boot: "b1", Gap: &EventsRange{From: 3, To: 5}, Records: []EventsRecord{eventsRec(6, "start")}}); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		if _, _, n, _ := state(); n >= 3 {
			break
		}
		if i > 2000 {
			t.Fatal("failing rescan was not retried")
		}
		time.Sleep(time.Millisecond)
	}
	if c.Current() || c.Cursor().Last >= 6 {
		t.Fatalf("stale lane reported current: %+v", c.Cursor())
	}
	mu.Lock()
	rescanErr = nil
	mu.Unlock()
	settle(t, c)
	if err := c.Apply(ctx, EventsBatch{Boot: "b1", Records: []EventsRecord{eventsRec(7, "start")}}); err != nil {
		t.Fatal(err)
	}
	settle(t, c)
	_, _, before, cur := state()
	if cur.Last != 7 {
		t.Fatalf("gap: cursor %+v", cur)
	}
	if err := c.Apply(ctx, EventsBatch{Boot: "b1", Records: []EventsRecord{eventsRec(8, "start")}}); err != nil {
		t.Fatal(err)
	}
	settle(t, c)
	if _, _, n, _ := state(); n != before {
		t.Fatalf("rescan repeated after success: %d", n)
	}
	// A feed behind the cursor resets it and asks to subscribe again.
	if err := c.Subscribed(ctx, EventsSubscribed{Reply: Reply{Result: OpsApplied}, Boot: "b2", Last: 1}); !errors.Is(err, ErrEventsResubscribe) || c.After() != 0 {
		t.Fatalf("reset feed: %v after %d", err, c.After())
	}
	if _, _, _, cur := state(); cur.Boot != "b2" {
		t.Fatalf("reset cursor not saved: %+v", cur)
	}
}

// A handler that hangs holds up only its own lane: the others keep taking
// events, the saved cursor stays before the held event so a crash replays
// it, and the hang is logged.
func TestEventsSlowHandlerHoldsOnlyItsLane(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	var other []uint64
	var saved EventsCursor
	var logged []string
	c := testConsumer(t, []EventsHandler{
		{Name: "logs", Wants: func(m events.Message) bool { return m.Action == "seafield.logs" }, Handle: func(ctx context.Context, r EventsRecord) error {
			<-release
			return nil
		}},
		{Name: "diagnostic", Handle: func(_ context.Context, r EventsRecord) error {
			mu.Lock()
			other = append(other, r.Seq)
			mu.Unlock()
			return nil
		}},
	}, func(cur EventsCursor) error { mu.Lock(); saved = cur; mu.Unlock(); return nil })
	c.slow = 5 * time.Millisecond
	c.warnf = func(format string, args ...any) {
		mu.Lock()
		logged = append(logged, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	ctx := context.Background()
	if err := c.Subscribed(ctx, EventsSubscribed{Reply: Reply{Result: OpsApplied}, Boot: "b1"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Apply(ctx, EventsBatch{Boot: "b1", Records: []EventsRecord{eventsRec(1, "start"), eventsRec(2, "seafield.logs"), eventsRec(3, "die"), eventsRec(4, "start")}}); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		mu.Lock()
		n, warned := len(other), len(logged)
		mu.Unlock()
		if n == 4 && warned > 0 {
			break
		}
		if i > 2000 {
			t.Fatalf("other lane held up or no slow log: %d events, %d logs", n, warned)
		}
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	if saved.Last != 1 || !strings.Contains(logged[0], "logs handle still running") {
		t.Fatalf("held lane: cursor %+v log %q", saved, logged)
	}
	mu.Unlock()
	if c.Current() || c.After() != 1 {
		t.Fatalf("held lane reported current, after %d", c.After())
	}
	close(release)
	settle(t, c)
	mu.Lock()
	defer mu.Unlock()
	if saved.Last != 4 || c.After() != 4 {
		t.Fatalf("caught up: cursor %+v", saved)
	}
}

// Handlers of one lane see each event in their listed order.
func TestEventsLaneKeepsHandlerOrder(t *testing.T) {
	var mu sync.Mutex
	var order []string
	note := func(name string) func(context.Context, EventsRecord) error {
		return func(_ context.Context, r EventsRecord) error {
			mu.Lock()
			order = append(order, fmt.Sprint(name, r.Seq))
			mu.Unlock()
			return nil
		}
	}
	c := testConsumer(t, []EventsHandler{
		{Name: "mark", Lane: "wake", Handle: note("mark")},
		{Name: "wake", Lane: "wake", Handle: note("wake")},
	}, func(EventsCursor) error { return nil })
	ctx := context.Background()
	if err := c.Subscribed(ctx, EventsSubscribed{Reply: Reply{Result: OpsApplied}, Boot: "b1"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Apply(ctx, EventsBatch{Boot: "b1", Records: []EventsRecord{eventsRec(1, "die"), eventsRec(2, "start")}}); err != nil {
		t.Fatal(err)
	}
	settle(t, c)
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(order, ",") != "mark1,wake1,mark2,wake2" {
		t.Fatalf("order %v", order)
	}
}

// A lane too far behind drops its queue and rebuilds through Rescan instead
// of holding the feed.
func TestEventsLaneOverflowRescans(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	rescans, handled := 0, 0
	c := testConsumer(t, []EventsHandler{
		{Name: "slow", Handle: func(context.Context, EventsRecord) error {
			<-release
			mu.Lock()
			handled++
			mu.Unlock()
			return nil
		}, Rescan: func(context.Context) error { mu.Lock(); rescans++; mu.Unlock(); return nil }},
	}, func(EventsCursor) error { return nil })
	ctx := context.Background()
	if err := c.Subscribed(ctx, EventsSubscribed{Reply: Reply{Result: OpsApplied}, Boot: "b1"}); err != nil {
		t.Fatal(err)
	}
	settle(t, c)
	recs := make([]EventsRecord, 0, eventsLaneQueue+10)
	for i := 1; i <= eventsLaneQueue+10; i++ {
		recs = append(recs, eventsRec(uint64(i), "start"))
	}
	if err := c.Apply(ctx, EventsBatch{Boot: "b1", Records: recs}); err != nil {
		t.Fatal(err)
	}
	close(release)
	settle(t, c)
	mu.Lock()
	defer mu.Unlock()
	if rescans != 2 || handled > 20 || c.After() != uint64(eventsLaneQueue+10) {
		t.Fatalf("overflow: rescans %d handled %d after %d", rescans, handled, c.After())
	}
}

func TestEventsRecordDecodesTheEngineEncoding(t *testing.T) {
	raw := []byte(`{"Boot":"d0","Gap":null,"Records":[{"seq":10,"boot":"d0","event":{"Type":"container","Action":"die","Actor":{"ID":"c1","Attributes":{"exitCode":"3"}},"time":1795766808,"timeNano":1795766808000000000}}]}`)
	var b EventsBatch
	if err := json.Unmarshal(raw, &b); err != nil || len(b.Records) != 1 || b.Records[0].Seq != 10 || b.Records[0].Event.Actor.Attributes["exitCode"] != "3" {
		t.Fatalf("%v %+v", err, b)
	}
}

func TestEventsNewRefusesBadHandlers(t *testing.T) {
	h := func(context.Context, EventsRecord) error { return nil }
	for name, list := range map[string][]EventsHandler{
		"no name":   {{Handle: h}},
		"no handle": {{Name: "a"}},
		"duplicate": {{Name: "a", Handle: h}, {Name: "a", Handle: h}},
	} {
		if _, err := NewEventsConsumer(list, EventsCursor{}, func(EventsCursor) error { return nil }); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
