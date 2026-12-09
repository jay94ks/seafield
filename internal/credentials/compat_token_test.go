// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"strings"
	"testing"
)

// A compat token is sfr_ + base64url of 32 bytes; its digest is the
// SHA-256 of those bytes; any other shape (padding, a short or long
// secret, a password) has no digest.
func TestCompatTokenShapeAndDigest(t *testing.T) {
	a, da, err := NewCompatToken()
	if err != nil {
		t.Fatal(err)
	}
	b, db, _ := NewCompatToken()
	if !bytes.HasPrefix(a, []byte(CompatTokenPrefix)) || len(a) != 47 || bytes.Equal(a, b) || da == db || len(da) != 64 {
		t.Fatal("shape", string(a), da)
	}
	if d, ok := CompatTokenDigest(a); !ok || d != da {
		t.Fatal("digest")
	}
	if ValidCompatPassword(a) {
		t.Fatal("a token is a valid password")
	}
	for _, bad := range []string{"", "sfr_", string(a) + "=", string(a[:46]), "sfx_" + string(a[4:]), strings.ToUpper(string(a)), string(a[:46]) + "!"} {
		if _, ok := CompatTokenDigest([]byte(bad)); ok {
			t.Fatal("accepted", bad)
		}
	}
}
