// SPDX-License-Identifier: Apache-2.0

package schema

import "testing"

func TestDecodeLenientKeepsKnownFieldsOnly(t *testing.T) {
	type v struct{ A int }
	got, err := DecodeLenient[v]([]byte(`{"A":1,"FromNewerBuild":true}`))
	if err != nil || got.A != 1 {
		t.Fatal(got, err)
	}
	if _, err := Decode[v]([]byte(`{"A":1,"FromNewerBuild":true}`)); err == nil {
		t.Fatal("Decode stays strict")
	}
	if _, err := DecodeLenient[v]([]byte(`{"A":1} {"A":2}`)); err == nil {
		t.Fatal("a trailing value accepted")
	}
}
