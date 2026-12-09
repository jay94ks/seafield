// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/dns"
)

func TestFakeClusterRecords(t *testing.T) {
	f, _ := newFakeFixture(t)
	op := opSeq("d5e0c0de")
	fakeLogin(t, f, "admin")
	// shop owns shop.example; node-a has an external address.
	code, out := f.do("POST", "/api/v1/cluster/ingress/tree/changes", map[string]any{"opId": op(), "ops": []map[string]any{{"op": "domain-add", "address": "shop.example", "value": map[string]any{"owner": map[string]any{"kind": "tenant", "tenant": "shop"}}}}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("domain: %d %v", code, out)
	}
	ext := map[string]any{"enabled": true, "address": "203.0.113.21", "ports": []int{443}, "listeners": []map[string]any{{"id": "pub", "address": "203.0.113.21:443", "tls": true}}}
	if code, out := f.do("PUT", "/api/v1/nodes/node-a/gateways", map[string]any{"opId": op(), "external": ext}); opState(t, code, out) != "applied" {
		t.Fatalf("gateways: %d %v", code, out)
	}
	path := "/api/v1/dns/domains/shop.example/cluster-records"
	code, doc := f.do("GET", path, nil)
	if code != 200 || doc["revision"] != float64(0) || len(doc["records"].([]any)) != 0 {
		t.Fatalf("empty: %d %v", code, doc)
	}
	choices := fmt.Sprint(doc["nodeChoices"])
	if !strings.Contains(choices, "node:node-a v4:[203.0.113.21]") || !strings.Contains(choices, "node:node-b v4:[] v6:[]") {
		t.Fatalf("node choices: %s", choices)
	}
	www := map[string]any{"id": "www-a", "name": "www", "kind": "host-v4", "slots": []map[string]any{
		{"id": "s1", "manual": true, "sourceText": "198.51.100.5"},
		{"id": "s2", "manual": false, "sourceNode": "node-a"},
	}}
	// plan first, then write
	code, p := f.do("POST", path+"/plan", map[string]any{"op": "record-add", "record": www})
	if code != 200 || p["revision"] != float64(1) || p["code"] != nil {
		t.Fatalf("plan: %d %v", code, p)
	}
	if code, out := f.do("PATCH", path, map[string]any{"opId": op(), "op": "record-add", "record": www}); opState(t, code, out) != "applied" {
		t.Fatalf("add: %d %v", code, out)
	}
	_, doc = f.do("GET", path, nil)
	rec := doc["records"].([]any)[0].(map[string]any)
	if doc["revision"] != float64(1) || rec["ttl"] != float64(300) || !strings.Contains(fmt.Sprint(rec["slots"]), "resolved:[203.0.113.21]") || doc["owner"].(map[string]any)["tenant"] != "shop" {
		t.Fatalf("after add: %v", doc)
	}
	// typed refusals: same (name, kind), a node without an address, stale
	for _, c := range []struct {
		body   map[string]any
		status int
		code   string
	}{
		{map[string]any{"op": "record-add", "record": map[string]any{"id": "www-a-2", "name": "www", "kind": "host-v4", "slots": []map[string]any{{"id": "s1", "manual": true, "sourceText": "198.51.100.6"}}}}, 422, "DNS_RECORD_CONFLICT"},
		{map[string]any{"op": "slot-add", "recordId": "www-a", "slot": map[string]any{"id": "s3", "manual": false, "sourceNode": "node-b"}}, 422, "DNS_SLOT_SOURCE_NO_ADDRESS"},
		{map[string]any{"op": "record-set", "expected": 7, "record": www}, 409, "DNS_RECORDS_STALE"},
		{map[string]any{"op": "slot-remove", "recordId": "nope", "slotId": "s1"}, 404, "DNS_RECORD_UNKNOWN"},
		{map[string]any{"op": "record-add", "record": map[string]any{"id": "t", "name": "t", "kind": "txt", "ttl": 2, "slots": []map[string]any{{"id": "s1", "manual": true, "sourceText": "x"}}}}, 422, "DNS_RECORD_TTL_RANGE"},
	} {
		c.body["opId"] = op()
		code, out := f.do("PATCH", path, c.body)
		if code != c.status || !strings.Contains(fmt.Sprint(out), c.code) {
			t.Fatalf("%v: %d %v", c.body, code, out)
		}
	}
	if code, out := f.do("PATCH", path, map[string]any{"opId": op(), "op": "slot-remove", "recordId": "www-a", "slotId": "s1"}); opState(t, code, out) != "applied" {
		t.Fatalf("slot remove: %d %v", code, out)
	}
	code, list := f.do("GET", "/api/v1/dns/cluster-records", nil)
	if code != 200 || !strings.Contains(fmt.Sprint(list["items"]), "domain:shop.example records:1 revision:2") {
		t.Fatalf("list: %d %v", code, list)
	}
	// the tenant's manager: manual slots only, no node choices
	fakeLogin(t, f, "alice")
	_, doc = f.do("GET", path, nil)
	if doc["nodeChoices"] != nil || doc["revision"] != float64(2) {
		t.Fatalf("tenant read: %v", doc)
	}
	if code, out := f.do("PATCH", path, map[string]any{"opId": op(), "op": "slot-add", "recordId": "www-a", "slot": map[string]any{"id": "s3", "manual": false, "sourceNode": "node-a"}}); code != 403 || !strings.Contains(fmt.Sprint(out), "DNS_SLOT_SOURCE_NODE_ADMIN") {
		t.Fatalf("tenant node slot: %d %v", code, out)
	}
	mx := map[string]any{"id": "apex-mx", "name": "@", "kind": "mx", "ttl": 3600, "slots": []map[string]any{{"id": "s1", "manual": true, "sourceText": "mx.mail.example", "priority": 10}}}
	if code, out := f.do("PATCH", path, map[string]any{"opId": op(), "op": "record-add", "record": mx}); opState(t, code, out) != "applied" {
		t.Fatalf("tenant mx: %d %v", code, out)
	}
	// a viewer reads but does not write
	bobLogin(t, f)
	if code, _ := f.do("GET", path, nil); code != 200 {
		t.Fatalf("viewer read: %d", code)
	}
	if code, out := f.do("PATCH", path, map[string]any{"opId": op(), "op": "record-remove", "recordId": "apex-mx"}); code < 400 && opState(t, code, out) == "applied" {
		t.Fatalf("viewer write: %d %v", code, out)
	}
}

func TestRealServerClusterRecords(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 1)
	op := realOpID()
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	code, out := f.do("POST", "/api/v1/cluster/ingress/tree/changes", map[string]any{"opId": op(), "ops": []map[string]any{{"op": "domain-add", "address": "real.example", "value": map[string]any{"owner": map[string]any{"kind": "cluster"}}}}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("domain: %d %v", code, out)
	}
	path := "/api/v1/dns/domains/real.example/cluster-records"
	code, doc := f.do("GET", path, nil)
	if code != 200 || doc["revision"] != float64(0) || !strings.Contains(fmt.Sprint(doc["nodeChoices"]), "v4:[] v6:[]") {
		t.Fatalf("empty: %d %v", code, doc)
	}
	txt := map[string]any{"id": "dmarc-txt", "name": "_dmarc", "kind": "txt", "ttl": 60, "slots": []map[string]any{{"id": "s1", "manual": true, "sourceText": "v=DMARC1; p=none"}}}
	if code, out := f.do("PATCH", path, map[string]any{"opId": op(), "op": "record-add", "record": txt}); opState(t, code, out) != "applied" {
		t.Fatalf("add: %d %v", code, out)
	}
	_, doc = f.do("GET", path, nil)
	if doc["revision"] == float64(0) || !strings.Contains(fmt.Sprint(doc["records"]), "resolved:[v=DMARC1; p=none]") {
		t.Fatalf("after add: %v", doc)
	}
	node := doc["nodeChoices"].([]any)[0].(map[string]any)["node"].(string)
	code, out = f.do("PATCH", path, map[string]any{"opId": op(), "op": "record-add", "record": map[string]any{"id": "www-a", "name": "www", "kind": "host-v4", "slots": []map[string]any{{"id": "s1", "manual": false, "sourceNode": node}}}})
	if code != 422 || !strings.Contains(fmt.Sprint(out), "DNS_SLOT_SOURCE_NO_ADDRESS") {
		t.Fatalf("node without address: %d %v", code, out)
	}
	code, list := f.do("GET", "/api/v1/dns/cluster-records", nil)
	if code != 200 || !strings.Contains(fmt.Sprint(list["items"]), "domain:real.example records:1") {
		t.Fatalf("list: %d %v", code, list)
	}
}

func TestFakeClusterRecordsPublish(t *testing.T) {
	f, world, _ := dnsFixture(t)
	op := opSeq("d5e0c0df")
	fakeLogin(t, f, "admin")
	code, out := f.do("POST", "/api/v1/cluster/ingress/tree/changes", map[string]any{"opId": op(), "ops": []map[string]any{{"op": "domain-add", "address": "example.com", "value": map[string]any{"owner": map[string]any{"kind": "tenant", "tenant": "shop"}}}}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("domain: %d %v", code, out)
	}
	path := "/api/v1/dns/domains/example.com/cluster-records"
	add := func(rec map[string]any) {
		t.Helper()
		if code, out := f.do("PATCH", path, map[string]any{"opId": op(), "op": "record-add", "record": rec}); opState(t, code, out) != "applied" {
			t.Fatalf("add %v: %d %v", rec["id"], code, out)
		}
	}
	add(map[string]any{"id": "api-a", "name": "api", "kind": "host-v4", "ttl": 30, "slots": []map[string]any{{"id": "s2", "manual": true, "sourceText": "203.0.113.9"}, {"id": "s1", "manual": true, "sourceText": "203.0.113.8"}}})
	// no provider connected yet: recorded only
	code, out = f.do("POST", path+"/sync", nil)
	if code != 200 || !strings.Contains(fmt.Sprint(out), "state:no-provider") {
		t.Fatalf("sync without provider: %d %v", code, out)
	}
	addExampleDomain(t, f)
	fakeLogin(t, f, "admin")
	_, doc := f.do("GET", path, nil)
	if !strings.Contains(fmt.Sprint(doc["unmanaged"]), "name:www") || strings.Contains(fmt.Sprint(doc["unmanaged"]), "name:api") {
		t.Fatalf("unmanaged before: %v", doc["unmanaged"])
	}
	before := world.Applies()
	code, out = f.do("POST", path+"/sync", nil)
	if code != 200 || !strings.Contains(fmt.Sprint(out), "state:in-sync") || world.Applies() != before+1 {
		t.Fatalf("sync: %d %v applies %d", code, out, world.Applies()-before)
	}
	_, doc = f.do("GET", path, nil)
	rec := doc["records"].([]any)[0].(map[string]any)
	pub := fmt.Sprint(rec["publish"])
	if !strings.Contains(pub, "state:in-sync") || !strings.Contains(pub, "ttl:60") || !strings.Contains(pub, "ttl-raised") || !strings.Contains(pub, "values:[203.0.113.8 203.0.113.9]") {
		t.Fatalf("record publish: %v", rec["publish"])
	}
	// nothing changed: no second write
	f.do("POST", path+"/sync", nil)
	if world.Applies() != before+1 {
		t.Fatalf("idempotent sync wrote again")
	}
	// a value changed at the provider is put back
	world.SetRecord("example.com", dns.RRSet{Name: "api", Type: "A", TTL: 60, Records: []dns.Record{{Content: "192.0.2.1"}}})
	f.do("POST", path+"/sync", nil)
	if world.Applies() != before+2 {
		t.Fatalf("drift not put back")
	}
	// import the provider's MX, then remove the A record: its RRSet goes
	code, out = f.do("POST", path+"/import", map[string]any{"opId": op(), "name": "@", "type": "MX"})
	if opState(t, code, out) != "applied" {
		t.Fatalf("import: %d %v", code, out)
	}
	_, doc = f.do("GET", path, nil)
	if s := fmt.Sprint(doc["records"]); !strings.Contains(s, "id:apex-mx") || !strings.Contains(s, "sourceText:mail.example.com") || strings.Contains(fmt.Sprint(doc["unmanaged"]), "type:MX") {
		t.Fatalf("imported: %v", doc)
	}
	if code, out := f.do("PATCH", path, map[string]any{"opId": op(), "op": "record-remove", "recordId": "api-a"}); opState(t, code, out) != "applied" {
		t.Fatalf("remove: %d %v", code, out)
	}
	f.do("POST", path+"/sync", nil)
	_, doc = f.do("GET", path, nil)
	if s := fmt.Sprint(doc["unmanaged"]); strings.Contains(s, "name:api") {
		t.Fatalf("removed record still at the provider: %v", s)
	}
	_, hist := f.do("GET", "/api/v1/dns/domains/example.com/history", nil)
	if n := len(hist["items"].([]any)); n < 3 {
		t.Fatalf("history rows: %d", n)
	}
	// the MX was imported as is: publishing it changed nothing
	if mx := doc["records"].([]any)[0].(map[string]any); !strings.Contains(fmt.Sprint(mx["publish"]), "values:[10 mail.example.com.]") {
		t.Fatalf("mx publish: %v", mx["publish"])
	}
}

func TestRecordIDFor(t *testing.T) {
	none := func(string) bool { return false }
	for _, c := range [][3]string{{"www", "host-v4", "www-a"}, {"@", "mx", "apex-mx"}, {"_dmarc", "txt", "dmarc-txt"}, {"*.api", "host-v6", "wildcard-api-aaaa"}, {"a.very-long-name.with.many.labels", "cname", "a-very-long-name-with-many-cname"}} {
		if got := recordIDFor(c[0], c[1], none); got != c[2] {
			t.Errorf("%s %s: %s, want %s", c[0], c[1], got, c[2])
		}
	}
	if got := recordIDFor("www", "host-v4", func(id string) bool { return id == "www-a" }); got != "www-a-2" {
		t.Errorf("taken: %s", got)
	}
}
