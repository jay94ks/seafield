// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

func TestDeployDigestSeparatesReplaceAllOnly(t *testing.T) {
	a := deployReq{YAML: "x", Deployment: "d"}
	b := a
	b.ReplaceAll = true
	if a.digest() == b.digest() {
		t.Fatal("a whole replacement is a different change: the same opId must not continue the rolling one")
	}
	c := a
	if a.digest() != c.digest() {
		t.Fatal("digest not stable")
	}
}
