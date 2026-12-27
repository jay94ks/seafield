// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// The ingress screens show the same with ingress-list as with one mapping a
// call, in fewer calls.
func TestIngressScreensWithIngressList(t *testing.T) {
	f, fake := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	calls := 0
	f.srv.readDone = func(_ string, n int) { calls = n }
	uris := []string{"/api/v1/ingress", "/api/v1/t/shop/apps/php-shop/ingress", "/api/v1/ingress/health", "/api/v1/home"}
	read := func(uri string) (any, int) {
		code, body := f.do("GET", uri, nil)
		if code != 200 {
			t.Fatal(uri, code, body)
		}
		raw, _ := json.Marshal(body)
		var out any
		_ = json.Unmarshal(raw, &out)
		return withoutTimes(out), calls
	}
	before := map[string]any{}
	counts := map[string]int{}
	for _, uri := range uris {
		before[uri], counts[uri] = read(uri)
	}
	v := sfc.FixtureServerVersion
	v.ClusterFeatures = []string{buildinfo.MemberIngressListV1.String()}
	fake.SetServerVersion(v)
	for _, uri := range uris {
		after, n := read(uri)
		if !reflect.DeepEqual(before[uri], after) {
			a, _ := json.Marshal(before[uri])
			b, _ := json.Marshal(after)
			t.Errorf("%s differs\n%s\n%s", uri, a, b)
		}
		t.Log(uri, "calls", counts[uri], "->", n)
		if n > counts[uri] {
			t.Errorf("%s: %d calls with ingress-list, %d without", uri, n, counts[uri])
		}
	}
}

// withoutTimes drops the values that follow the wall clock, which differ
// between two reads a second apart.
func withoutTimes(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range []string{"observedAt", "asOf", "at", "daysLeft", "appliedAt"} {
			delete(x, k)
		}
		for _, c := range x {
			withoutTimes(c)
		}
	case []any:
		for _, c := range x {
			withoutTimes(c)
		}
	}
	return v
}
