// SPDX-License-Identifier: Apache-2.0

package nodestorage

import "testing"

func TestResolveRegisterPath(t *testing.T) {
	for _, c := range []struct {
		in, want string
		ok       bool
	}{
		{"/mnt/hdd/db", "/mnt/hdd/db", true},
		{"db", "/mnt/hdd/tenants/t/db", true},
		{"a/b.c_d-e", "/mnt/hdd/tenants/t/a/b.c_d-e", true},
		{"", "", false}, {"..", "", false}, {"a/../b", "", false}, {"a//b", "", false}, {"./a", "", false},
		{"a/", "", false}, {"a b", "", false}, {"a\nb", "", false}, {"é", "", false}, {"a/b/c/d/e/f/g/h/i", "", false},
	} {
		got, ok := ResolveRegisterPath("/mnt/hdd", "t", c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("%q: got %q %v want %q %v", c.in, got, ok, c.want, c.ok)
		}
	}
	if _, ok := ResolveRegisterPath("/mnt/hdd", "../x", "db"); ok {
		t.Error("tenant escape accepted")
	}
	if !InTenantRegisterDir("/mnt/hdd", "t", "/mnt/hdd/tenants/t/a/b") || InTenantRegisterDir("/mnt/hdd", "t", "/mnt/hdd/tenants/u/a") || InTenantRegisterDir("/mnt/hdd", "t", "/mnt/hdd/tenants/t") || InTenantRegisterDir("/mnt/hdd", "t", "/mnt/hdd/db") {
		t.Error("InTenantRegisterDir")
	}
}
