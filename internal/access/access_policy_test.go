// SPDX-License-Identifier: Apache-2.0

package access

import (
	"bytes"
	"encoding/json"
	"testing"
)

// The access policy is a catalog policy: defaults 1h/1d without a stored
// policy (no checkpoint bytes change), only a system administrator sets it,
// with its own CAS, changing only the named lifetimes; the whole result is
// checked, so a one-field change cannot leave a refresh shorter than an
// access token; snapshots and rows keep it.
func TestAccessPolicyDeltaCASRangeAndRoundTrip(t *testing.T) {
	c := enrolled(t)
	before, _ := c.Encode()
	if bytes.Contains(before, []byte("Access")) || c.Access() != (AccessPolicy{}) || c.Access().AccessTokenLifetime() != 3600 || c.Access().RefreshTokenLifetime() != 86400 {
		t.Fatal("default access policy changed checkpoint bytes or lifetimes")
	}
	secs := func(v int64) *int64 { return &v }
	if _, err := c.SetAccessPolicy("missing", 0, AccessPolicyChange{AccessTokenSeconds: secs(600)}); err != ErrDenied {
		t.Fatal("non-admin set the policy", err)
	}
	if _, err := c.SetAccessPolicy("admin", 0, AccessPolicyChange{}); err != ErrInvalid {
		t.Fatal("empty change accepted", err)
	}
	for _, bad := range []AccessPolicyChange{
		{AccessTokenSeconds: secs(299)}, {AccessTokenSeconds: secs(86401)}, {AccessTokenSeconds: secs(-1)},
		{RefreshTokenSeconds: secs(3599)}, {RefreshTokenSeconds: secs(2592001)},
		// The other field keeps its default: a 2-hour refresh under the
		// default 1-hour access is fine, a 2-day access over the default
		// 1-day refresh is not.
		{AccessTokenSeconds: secs(86400 * 2)},
		{AccessTokenSeconds: secs(7200), RefreshTokenSeconds: secs(3600)},
	} {
		if _, err := c.SetAccessPolicy("admin", 0, bad); err != ErrInvalid {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	n, err := c.SetAccessPolicy("admin", 0, AccessPolicyChange{RefreshTokenSeconds: secs(7200)})
	if err != nil || n.Access().Revision != n.Revision() || n.Access().RefreshTokenLifetime() != 7200 || n.Access().AccessTokenLifetime() != 3600 || c.Access() != (AccessPolicy{}) {
		t.Fatal("set refresh", err, n.Access())
	}
	// Applied to the stored refresh (2h), a 3h access is refused although
	// the request names only the access lifetime.
	if _, err = n.SetAccessPolicy("admin", n.Access().Revision, AccessPolicyChange{AccessTokenSeconds: secs(10800)}); err != ErrInvalid {
		t.Fatal("delta left refresh shorter than access", err)
	}
	if _, err = n.SetAccessPolicy("admin", 0, AccessPolicyChange{AccessTokenSeconds: secs(600)}); err != ErrConflict {
		t.Fatal("stale policy CAS accepted", err)
	}
	same, err := n.SetAccessPolicy("admin", n.Access().Revision, AccessPolicyChange{RefreshTokenSeconds: secs(7200)})
	if err != nil || same.Revision() != n.Revision() {
		t.Fatal("no-op change wrote", err)
	}
	n, err = n.SetAccessPolicy("admin", n.Access().Revision, AccessPolicyChange{AccessTokenSeconds: secs(600)})
	if err != nil || n.Access().AccessTokenSeconds != 600 || n.Access().RefreshTokenSeconds != 7200 {
		t.Fatal("access delta changed the refresh", err, n.Access())
	}
	raw, err := n.Encode()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := Decode(raw)
	if err != nil || restored.Access() != n.Access() {
		t.Fatal("snapshot restore", err)
	}
	meta, rows, err := n.Rows()
	if err != nil {
		t.Fatal(err)
	}
	fromRows, err := DecodeRows(meta, rows)
	if err != nil || fromRows.Access() != n.Access() {
		t.Fatal("rows restore", err)
	}
	for _, mutate := range []func(*AccessPolicy){
		func(p *AccessPolicy) { p.Revision = 0 },
		func(p *AccessPolicy) { p.Revision = 1 << 40 },
		func(p *AccessPolicy) { p.AccessTokenSeconds = 100 },
		func(p *AccessPolicy) { p.RefreshTokenSeconds = 3600; p.AccessTokenSeconds = 7200 },
	} {
		var record catalogRecord
		_ = json.Unmarshal(raw, &record)
		mutate(record.Access)
		invalid, _ := json.Marshal(record)
		if _, err := Decode(invalid); err == nil {
			t.Fatalf("invalid stored policy accepted: %+v", *record.Access)
		}
	}
}
