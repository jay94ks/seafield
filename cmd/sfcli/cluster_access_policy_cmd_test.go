// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/jay94ks/seafield/internal/access"
)

// A lifetime flag takes seconds, a whole-second duration or "default" (0),
// and only the flags given are sent.
func TestAccessPolicyLifetimeFlags(t *testing.T) {
	for in, want := range map[string]int64{"3600": 3600, "90m": 5400, "24h": 86400, "default": 0} {
		var got *int64
		if err := lifetimeFlag(&got)(in); err != nil || got == nil || *got != want {
			t.Fatal(in, got, err)
		}
	}
	for _, bad := range []string{"", "0", "-5", "1.5s", "soon", "-1h"} {
		var got *int64
		if err := lifetimeFlag(&got)(bad); err == nil || got != nil {
			t.Fatal("accepted", bad)
		}
	}
	var f changeFlags
	hour := int64(3600)
	ch := accessPolicyChange(f, access.AccessPolicy{Revision: 7}, access.AccessPolicyChange{AccessTokenSeconds: &hour})
	if ch.Expected != 7 || ch.Summary != "cluster access-policy set access=3600s" {
		t.Fatal(ch)
	}
}
