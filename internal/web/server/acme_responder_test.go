// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

func TestACMEResponderIsFilledOnceByTheAutomationAccount(t *testing.T) {
	f, _, _, fake := acmeFixture(t)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000d1", true, true)
	f.srv.opt.ACMEHTTP01, f.srv.opt.ACMEAdvertise = true, "[::ffff:10.0.0.5]:8402"

	code, out := f.do("GET", "/api/v1/acme/responder", nil)
	if code != 200 || out["listening"] != true || out["advertised"] != "10.0.0.5:8402" || out["address"] != nil {
		t.Fatalf("before: %d %v", code, out)
	}
	ws, err := f.srv.watchSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f.srv.acmeResponderSync(t.Context(), ws)
	code, out = f.do("GET", "/api/v1/acme/responder", nil)
	if code != 200 || out["address"] != "10.0.0.5:8402" || out["setBy"] != "u-sfc-web" || out["setAt"] == nil {
		t.Fatalf("after: %d %v", code, out)
	}
	f.srv.acmeResponder.tried = f.srv.acmeResponder.tried.AddDate(0, 0, -1)
	f.srv.acmeResponderSync(t.Context(), ws)
	if n := journalCount(fake, sfc.ActionSetACMEResponder); n != 1 {
		t.Fatalf("set %d times", n)
	}
}

func TestACMEResponderWithoutAnAdvertisedAddressSendsNothing(t *testing.T) {
	f, _, _, fake := acmeFixture(t)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000d2", true, true)
	f.srv.opt.ACMEAdvertise = "0.0.0.0:80"
	ws, err := f.srv.watchSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f.srv.acmeResponderSync(t.Context(), ws)
	if n := journalCount(fake, sfc.ActionSetACMEResponder); n != 0 {
		t.Fatalf("set %d times", n)
	}
	if code, out := f.do("GET", "/api/v1/acme/responder", nil); code != 200 || out["listening"] != false || out["advertised"] != nil {
		t.Fatalf("%d %v", code, out)
	}
}

// setACMEResponder fills the cluster's HTTP-01 responder address the way
// the web does on its watcher round (an automation account must exist).
func setACMEResponder(t *testing.T, f *fixture) {
	t.Helper()
	f.srv.opt.ACMEHTTP01, f.srv.opt.ACMEAdvertise = true, "10.0.0.5:8402"
	ws, err := f.srv.watchSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f.srv.acmeResponder.tried = f.srv.acmeResponder.tried.AddDate(0, 0, -1)
	f.srv.acmeResponderSync(t.Context(), ws)
	if code, out := f.do("GET", "/api/v1/acme/responder", nil); code != 200 || out["address"] != "10.0.0.5:8402" {
		t.Fatalf("responder: %d %v", code, out)
	}
}

// Incident response is off by default, and no webhook or automatic
// issuing runs: the watch round still runs while the advertised address
// is not set, and stops being needed once it is.
func TestACMEResponderIsFilledWithIncidentResponseOff(t *testing.T) {
	f, _, _, fake := acmeFixture(t)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000d3", true, true)
	f.srv.opt.ACMEHTTP01, f.srv.opt.ACMEAdvertise = true, "10.0.0.5:8402"
	if code, out := f.do("GET", "/api/v1/acme/responder", nil); code != 200 || out["filling"] == nil {
		t.Fatalf("before: %d %v", code, out)
	}
	if !f.srv.acmeResponderPending() {
		t.Fatal("not pending")
	}
	f.srv.watchOnce(t.Context())
	if n := journalCount(fake, sfc.ActionSetACMEResponder); n != 1 {
		t.Fatalf("set %d times", n)
	}
	code, out := f.do("GET", "/api/v1/acme/responder", nil)
	if code != 200 || out["address"] != "10.0.0.5:8402" || out["filling"] != nil || f.srv.acmeResponderPending() {
		t.Fatalf("after: %d %v", code, out)
	}
}
