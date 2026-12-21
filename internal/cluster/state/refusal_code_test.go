// SPDX-License-Identifier: Apache-2.0

package state

import (
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/refusal"
)

// Before any applied entry used state-refusal-codes (a cluster with a voter
// that lacks it never stamps one) a NotMet receipt has no code: its stored
// bytes are the ones every older build writes. Afterwards only a site coded
// by a version an applied entry used writes its code, and never from a text.
func TestRefusalCodeOnlyAfterActivation(t *testing.T) {
	s := initial()
	text := refusal.ConsumerLimit.Text
	plain := func(State, Command) (map[string][]byte, Code) { return Refuse(text) }
	shared := func(State, Command) (map[string][]byte, Code) {
		return RefuseCode(refusal.ConsumerNodeLimit, "invalid committed control catalog")
	}
	refuse := func(s State, id string, reduce Reducer) Result {
		c := Command{Kind: Module, Actor: "admin", Epoch: 1, RequestID: id, Key: "control/apps", Value: "typed"}
		_, r, err := ApplyTransactional(s, s.index+1, c, nil, reduce, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, reduce := range []Reducer{plain, shared} {
		r := refuse(s, "before", reduce)
		want := Result{Reason: r.Reason, Code: r.Code, Index: r.Index, Revision: r.Revision, Generation: r.Generation}
		if r.Code != NotMet || r.ReasonCode != "" || !r.ValidReason() || string(mustJSON(r)) != string(mustJSON(want)) {
			t.Fatal("receipt before activation", string(mustJSON(r)))
		}
	}
	on := command("1", "a", "x", 0)
	on.Features = buildinfo.MustFeatures(buildinfo.StateRefusalCodesV1)
	if r := mustApply(t, &s, on); r.Code != Applied {
		t.Fatal(r)
	}
	// A text with a table entry but no coded site gets no code from the FSM.
	if r := refuse(s, "after", plain); r.ReasonCode != "" || r.Reason != text || !r.ValidReason() {
		t.Fatal("a text must not give the FSM a code", r)
	}
	if r := refuse(s, "shared", shared); r.ReasonCode != refusal.ConsumerNodeLimit || r.Reason != "invalid committed control catalog" || !r.ValidReason() {
		t.Fatal("explicit code", r)
	}
	// Two builds, one entry: the older does not code the site, the newer
	// codes it as version 2. Their receipts are the same bytes until an
	// applied entry used version 2.
	older := func(State, Command) (map[string][]byte, Code) { return Refuse("a newly coded text") }
	newer := func(State, Command) (map[string][]byte, Code) {
		return RefuseCodeV(2, "NEWLY_CODED", "a newly coded text")
	}
	a, b := refuse(s, "mixed", older), refuse(s, "mixed", newer)
	if string(mustJSON(a)) != string(mustJSON(b)) || b.ReasonCode != "" {
		t.Fatal("two builds committed different receipts", a, b)
	}
	v2 := buildinfo.Feature{Group: buildinfo.GroupState, Set: buildinfo.SetStateRefusalCodes, Version: 2}
	features, ok := buildinfo.NewFeatures(buildinfo.StateRefusalCodesV1, v2)
	if !ok {
		t.Skip("version 2 of the feature is not expressible yet")
	}
	next := command("2", "b", "y", 0)
	next.Features = features
	if r := mustApply(t, &s, next); r.Code != Applied {
		t.Fatal(r)
	}
	if a, b = refuse(s, "mixed2", older), refuse(s, "mixed2", newer); a.ReasonCode != "" || b.ReasonCode != "NEWLY_CODED" {
		t.Fatal("version 2 active", a, b)
	}
	// A state whose entries used only version 2 still codes a version 1 site.
	only2 := initial()
	only := command("3", "c", "z", 0)
	only.Features = buildinfo.MustFeatures(v2)
	if r := mustApply(t, &only2, only); r.Code != Applied {
		t.Fatal(r)
	}
	if r := refuse(only2, "v1site", shared); r.ReasonCode != refusal.ConsumerNodeLimit {
		t.Fatal("a v1 site under a state that used only v2", r)
	}
	bad := func(State, Command) (map[string][]byte, Code) { return RefuseCode("not a code", "x") }
	if r := refuse(s, "bad", bad); r.ReasonCode != "" || !r.ValidReason() {
		t.Fatal("malformed code", r)
	}
	if (Result{Code: NotMet, Reason: "x", ReasonCode: "bad code"}).ValidReason() || (Result{Code: Invalid, Reason: RejectionReason(Invalid), ReasonCode: "X"}).ValidReason() {
		t.Fatal("ValidReason accepts a bad code")
	}
}

func mustJSON(v any) []byte { raw, _ := json.Marshal(v); return raw }
