// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
	"testing"
)

func TestParseProviderFeatures(t *testing.T) {
	got, err := parseProviderFeatures("hostinger", " vps-owned,dns,dns ")
	if err != nil || !slices.Equal(got, []string{"dns", "vps-owned"}) {
		t.Fatal(got, err)
	}
	for _, c := range []struct{ vendor, list string }{{"hostinger", "vps-managed"}, {"iwinv", ""}, {"nope", "dns"}, {"letsencrypt", "dns"}} {
		if _, err := parseProviderFeatures(c.vendor, c.list); err == nil {
			t.Error(c, "accepted")
		}
	}
}
