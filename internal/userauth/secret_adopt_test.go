// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"testing"

	"github.com/jay94ks/seafield/internal/exportbundle"
)

// An adopted secret's request carries the sealed box instead of values, only
// in execute mode, and never beside values or in another request kind.
func TestValidSecretRequestAdopt(t *testing.T) {
	adopt := func() *SecretAdopt {
		return &SecretAdopt{Kind: "secrets", OldID: "r/s", BundleID: "b", ImportCluster: [32]byte{9}, ImportEpoch: 2, Data: []byte(`{}`), Boxes: []exportbundle.Box{{Voter: [32]byte{4}, Sealed: []byte("box")}}}
	}
	base := SecretRequest{Schema: 1, Nonce: [32]byte{1}, Realm: "r", ID: "s", Mode: "execute"}
	good := base
	good.Adopt = adopt()
	if !validSecretRequest(good) {
		t.Fatal("a well-formed adopt request was refused")
	}
	bad := map[string]func(*SecretRequest){
		"values beside the box": func(q *SecretRequest) { q.Values = map[string][]byte{"k": []byte("v")} },
		"recover mode":          func(q *SecretRequest) { q.Mode = "recover" },
		"another kind":          func(q *SecretRequest) { q.Adopt.Kind = "certs" },
		"no sealed":             func(q *SecretRequest) { q.Adopt.Boxes = nil },
		"no bundle":             func(q *SecretRequest) { q.Adopt.BundleID = "" },
		"huge box": func(q *SecretRequest) {
			q.Adopt.Boxes = []exportbundle.Box{{Voter: [32]byte{4}, Sealed: make([]byte, 33<<10)}}
		},
		"no window":        func(q *SecretRequest) { q.Adopt.ImportEpoch = 0 },
		"as a certificate": func(q *SecretRequest) { q.Mode = "certificate" },
	}
	for name, mutate := range bad {
		q := base
		q.Adopt = adopt()
		mutate(&q)
		if validSecretRequest(q) {
			t.Fatalf("%s: accepted", name)
		}
	}
}
