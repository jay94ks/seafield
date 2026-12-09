// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/userauth/api"
)

// A long or multi-line error fits a Refusal reason.
func TestShortReason(t *testing.T) {
	if got := shortReason("a\nb  c"); got != "a b c" {
		t.Fatal(got)
	}
	long := strings.Repeat("가", 200)
	got := shortReason(long)
	if len(got) > api.MaxRefusalReason || !utf8.ValidString(got) || !(api.Refusal{Code: api.RefuseFeatureUnavailable, Reason: got}).Valid() {
		t.Fatal(len(got))
	}
}
