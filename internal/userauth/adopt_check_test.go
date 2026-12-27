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

func TestValidAdoptCheckStopQuestion(t *testing.T) {
	ok := api.AdoptCheckQuery{Node: "node-a", ExportDigest: [32]byte{1}, OldRoot: "/var/lib/sfc", OldSockets: []string{"/run/sfc/mgmt.sock"}}
	if !validAdoptCheck(ok) {
		t.Fatal("a good stop question was refused")
	}
	for name, mut := range map[string]func(*api.AdoptCheckQuery){
		"relative root":    func(q *api.AdoptCheckQuery) { q.OldRoot = "var/lib/sfc" },
		"unclean root":     func(q *api.AdoptCheckQuery) { q.OldRoot = "/var/lib/../sfc" },
		"long root":        func(q *api.AdoptCheckQuery) { q.OldRoot = "/" + strings.Repeat("r", 1030) },
		"control char":     func(q *api.AdoptCheckQuery) { q.OldRoot = "/var/lib/sfc\n" },
		"relative socket":  func(q *api.AdoptCheckQuery) { q.OldSockets = []string{"run/x.sock"} },
		"long socket":      func(q *api.AdoptCheckQuery) { q.OldSockets = []string{"/" + strings.Repeat("s", 110)} },
		"too many sockets": func(q *api.AdoptCheckQuery) { q.OldSockets = make([]string, api.MaxOldSockets+1) },
		"also a volume":    func(q *api.AdoptCheckQuery) { q.Native = "sfc-volume-old" },
		"no digest":        func(q *api.AdoptCheckQuery) { q.ExportDigest = [32]byte{} },
	} {
		q := ok
		mut(&q)
		if validAdoptCheck(q) {
			t.Errorf("%s was accepted", name)
		}
	}
	// A volume question names no sockets.
	v := api.AdoptCheckQuery{Node: "node-a", Native: "sfc-volume-old", Owner: "old/key", ExportDigest: [32]byte{1}, OldSockets: []string{"/run/x.sock"}}
	if validAdoptCheck(v) {
		t.Error("a volume question with sockets was accepted")
	}
}

func TestValidAdoptCheckImageQuestion(t *testing.T) {
	q := api.AdoptCheckQuery{Node: "jay1", Images: []api.ImageWanted{{Ref: "docker.io/library/nginx:1"}}}
	if !validAdoptCheck(q) {
		t.Fatal("an image question")
	}
	for name, change := range map[string]func(*api.AdoptCheckQuery){
		"with a volume": func(q *api.AdoptCheckQuery) { q.Native = "v" },
		"with a path":   func(q *api.AdoptCheckQuery) { q.FixedPath = "/x" },
		"empty ref":     func(q *api.AdoptCheckQuery) { q.Images = []api.ImageWanted{{}} },
		"too many":      func(q *api.AdoptCheckQuery) { q.Images = make([]api.ImageWanted, api.MaxImageQuestion+1) },
	} {
		bad := q
		change(&bad)
		if validAdoptCheck(bad) {
			t.Fatal(name)
		}
	}
}
