// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
)

func TestCompatCacheKeysByRevisionAndPassword(t *testing.T) {
	var k compatCache
	now := time.Unix(1_800_000_000, 0)
	req := compatCheckRequest{User: "alice", Credential: "docker", Revision: 7, Purpose: "registry", Password: []byte("secret-one")}
	d := k.digest(req)
	k.put(d, "ok", now)
	if code, ok := k.get(d, now.Add(299*time.Second)); !ok || code != "ok" {
		t.Fatal("a success is kept five minutes")
	}
	if _, ok := k.get(d, now.Add(300*time.Second)); ok {
		t.Fatal("kept past five minutes")
	}
	for _, other := range []compatCheckRequest{
		{User: "alice", Credential: "docker", Revision: 8, Purpose: "registry", Password: []byte("secret-one")},
		{User: "alice", Credential: "docker", Revision: 7, Purpose: "registry", Password: []byte("secret-two")},
	} {
		if k.digest(other) == d {
			t.Fatal("same key for another revision or password")
		}
	}
	bad := k.digest(compatCheckRequest{User: "alice", Credential: "docker", Revision: 7, Purpose: "registry", Password: []byte("wrong")})
	k.put(bad, "denied", now)
	if _, ok := k.get(bad, now.Add(31*time.Second)); ok {
		t.Fatal("a refusal kept past thirty seconds")
	}
	k.put(bad, "throttled", now)
	if code, _ := k.get(bad, now); code == "throttled" {
		t.Fatal("throttled remembered")
	}
}

// A compat password never shows in a formatted request or a refusal.
func TestCompatCheckKeepsThePasswordOut(t *testing.T) {
	req := compatCheckRequest{User: "alice", Credential: "docker", Revision: 7, Purpose: "registry", Password: []byte("never-printed-pw"), Source: "registry:203.0.113.7"}
	for _, text := range []string{fmt.Sprint(req), fmt.Sprintf("%v %+v %#v %s", req, req, req, req)} {
		if strings.Contains(text, "never-printed-pw") {
			t.Fatal("password formatted", text)
		}
	}
	raw, _ := json.Marshal(compatCheckRequest{Password: []byte("never-printed-pw")})
	r := &Runtime{}
	if _, err := r.nodeReadCompatCheck(context.Background(), compatCheckMethod, "0123456789abcdef0123", raw, cluster.View{}); err == nil || strings.Contains(err.Error(), "never-printed-pw") {
		t.Fatal("refusal", err)
	}
	for _, code := range []string{compatCode(nil), compatCode(errors.New("never-printed-pw"))} {
		if strings.Contains(code, "never-printed-pw") {
			t.Fatal("code", code)
		}
	}
}
