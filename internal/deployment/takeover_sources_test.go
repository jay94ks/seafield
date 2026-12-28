// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"maps"
	"strconv"
	"testing"
)

// leftPromoted runs check on a rollout that took over one whose new generation
// of web served and was kept, and sent nothing of it yet. api is a second
// service, so that a deploy can change something and leave web alone.
func leftPromoted(t *testing.T, check func(x *inventoryFixture, kept string, take func(change func(*Compose), sources bool) error, api func(string) func(*Compose))) {
	t.Helper()
	servingTakeover(t, true, func(c *Compose) {
		api := c.Services["web"]
		api.Sfc.Nodes = []string{srvA}
		api.Networks = maps.Clone(api.Networks)
		c.Services["api"] = api
	}, func(x *inventoryFixture, kept string) {
		x.e, _ = x.a.Execution()
		count := 0
		take := func(change func(*Compose), sources bool) error {
			t.Helper()
			closeAbandoned(t, x)
			x.ctx.Features[FeatureTakeoverSources] = sources
			x.ctx.Promoted = x.a.WithTakeoverInputs(true).TakeoverPromotes()
			holdCurrentAddresses(x)
			count++
			next, b, err := nextDeploy(t, x, "next"+strconv.Itoa(count), true, change)
			if err != nil {
				return err
			}
			if why := next.ValidateRefusal(); why != "" {
				return inputError(why, "")
			}
			x.keep(next, nil)
			x.b = b
			x.e, _ = x.a.Execution()
			return nil
		}
		api := func(name string) func(*Compose) {
			return func(c *Compose) {
				s := c.Services["api"]
				command := Arguments{"/" + name}
				s.Command = &command
				c.Services["api"] = s
			}
		}
		check(x, kept, take, api)
	})
}

// A takeover that leaves a kept container alone keeps the record of the
// rollout that made it, so a later one can replace it; several takeovers in a
// row keep no more than that record.
func TestTakeoverKeepsTheSourceOfAContainerItLeaves(t *testing.T) {
	leftPromoted(t, func(x *inventoryFixture, kept string, take func(func(*Compose), bool) error, api func(string) func(*Compose)) {
		if err := take(api("one"), true); err != nil {
			t.Fatal(err)
		}
		if st, _ := x.e.Stage(kept); st.Previous != nil || len(x.e.d.Replacement.Promoted) != 1 {
			t.Fatal("the takeover does not leave the kept Task alone with its record", st.Previous != nil, len(x.e.d.Replacement.Promoted))
		}
		for i, tag := range []string{"c", "d", "e", "f", "c"} {
			if err := take(image("b", tag), true); err != nil {
				t.Fatal(i, err)
			}
			if st, _ := x.e.Stage(kept); st.Previous == nil || len(x.e.d.Replacement.Promoted) != 1 {
				t.Fatal("takeover", i, "records", len(x.e.d.Replacement.Promoted))
			}
		}
	})
}

// A rollout that already lost the record refuses a takeover that replaces the
// container, saying so. Both ways out that the refusal names work: a file that
// keeps the service as it runs, and taking the app down.
func TestTakeoverWithoutTheSourceRecordSaysSo(t *testing.T) {
	leftPromoted(t, func(x *inventoryFixture, kept string, take func(func(*Compose), bool) error, api func(string) func(*Compose)) {
		if err := take(api("one"), false); err != nil {
			t.Fatal(err)
		}
		if len(x.e.d.Replacement.Promoted) != 0 {
			t.Fatal("fixture: the record is still there")
		}
		refused(t, take(image("b", "c"), true), "TAKEOVER_SOURCE_LOST")
		if err := take(api("two"), true); err != nil {
			t.Fatal("a file that keeps the service as it runs", err)
		}
		down, err := x.a.Retire(x.a.Revision(), x.f.c, "alice", "down", "submitter", 1, nil, true)
		if err != nil || down.ValidateRefusal() != "" {
			t.Fatal("app down", err, down.ValidateRefusal())
		}
	})
}
