// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// The health and server screens show the same with ingress-health-list and
// node-drains as with one call a server, in fewer calls.
func TestScreensWithHealthLists(t *testing.T) {
	for _, user := range []string{"admin", "alice"} {
		t.Run(user, func(t *testing.T) {
			f, fake := newFakeFixture(t)
			fakeLogin(t, f, user)
			calls := 0
			f.srv.readDone = func(_ string, n int) { calls = n }
			uris := []string{"/api/v1/ingress/health"}
			if user == "admin" {
				uris = append(uris, "/api/v1/nodes")
			}
			read := func(uri string) (any, int) {
				code, body := f.do("GET", uri, nil)
				if code != 200 {
					t.Fatal(uri, code, body)
				}
				raw, _ := json.Marshal(body)
				var out map[string]any
				_ = json.Unmarshal(raw, &out)
				delete(out, "asOf")
				return out, calls
			}
			before := map[string]any{}
			counts := map[string]int{}
			for _, uri := range uris {
				before[uri], counts[uri] = read(uri)
			}
			v := sfc.FixtureServerVersion
			v.ClusterFeatures = []string{buildinfo.MemberHealthListV1.String()}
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
					t.Errorf("%s: %d calls with the lists, %d without", uri, n, counts[uri])
				}
			}
		})
	}
}

// A node whose down backends do not fit one answer is marked, so its count
// is not read as the whole.
func TestIngressHealthTruncatedNode(t *testing.T) {
	f, fake := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	v := sfc.FixtureServerVersion
	v.ClusterFeatures = []string{buildinfo.MemberHealthListV1.String()}
	fake.SetServerVersion(v)
	read := func() map[string]bool {
		code, body := f.do("GET", "/api/v1/ingress/health", nil)
		if code != 200 {
			t.Fatal(code, body)
		}
		raw, _ := json.Marshal(body)
		var out ingressHealthView
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		cut := map[string]bool{}
		for _, n := range out.Nodes {
			cut[n.Node] = n.Truncated
		}
		return cut
	}
	before := read()
	var node string
	for name := range before {
		node = name
		break
	}
	fake.SetHealthTruncated(node)
	after := read()
	for name, cut := range after {
		if cut != (name == node) || before[name] {
			t.Fatal(name, cut, before)
		}
	}
	if !after[node] {
		t.Fatal(node, "is not marked", after)
	}
}
