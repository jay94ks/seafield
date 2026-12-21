// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/userauth/api"
)

func TestValidAdoptCheck(t *testing.T) {
	ok := api.AdoptCheckQuery{Node: "node-a", Native: "sfc-volume-old", Owner: "old/key", ExportDigest: [32]byte{1}}
	if !validAdoptCheck(ok) {
		t.Fatal("a good question was refused")
	}
	for name, mut := range map[string]func(*api.AdoptCheckQuery){
		"no node":     func(q *api.AdoptCheckQuery) { q.Node = "" },
		"bad node":    func(q *api.AdoptCheckQuery) { q.Node = "a b" },
		"no native":   func(q *api.AdoptCheckQuery) { q.Native = "" },
		"long native": func(q *api.AdoptCheckQuery) { q.Native = strings.Repeat("v", 257) },
		"no owner":    func(q *api.AdoptCheckQuery) { q.Owner = "" },
		"long owner":  func(q *api.AdoptCheckQuery) { q.Owner = strings.Repeat("o", 257) },
		"no digest":   func(q *api.AdoptCheckQuery) { q.ExportDigest = [32]byte{} },
	} {
		q := ok
		mut(&q)
		if validAdoptCheck(q) {
			t.Errorf("%s was accepted", name)
		}
	}
}
