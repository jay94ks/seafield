// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func TestValidAdoptCertificate(t *testing.T) {
	ok := api.AdoptCertificateQuery{Request: "req-1", Adoption: exportbundle.Adoption{Kind: "certs", OldID: "ab12", BundleID: "bundle-1", ImportCluster: [32]byte{9}, ImportEpoch: 2, Data: []byte(`{}`), Boxes: []exportbundle.Box{{Voter: [32]byte{4}, Sealed: []byte{1}}}}}
	if !validAdoptCertificate(ok) {
		t.Fatal("a good question was refused")
	}
	for name, mut := range map[string]func(*api.AdoptCertificateQuery){
		"no request":   func(q *api.AdoptCertificateQuery) { q.Request = "" },
		"long request": func(q *api.AdoptCertificateQuery) { q.Request = strings.Repeat("r", 257) },
		"other kind":   func(q *api.AdoptCertificateQuery) { q.Adoption.Kind = "secrets" },
		"no old id":    func(q *api.AdoptCertificateQuery) { q.Adoption.OldID = "" },
		"no bundle":    func(q *api.AdoptCertificateQuery) { q.Adoption.BundleID = "" },
		"no data":      func(q *api.AdoptCertificateQuery) { q.Adoption.Data = nil },
		"big data":     func(q *api.AdoptCertificateQuery) { q.Adoption.Data = make([]byte, 256<<10+1) },
		"no box":       func(q *api.AdoptCertificateQuery) { q.Adoption.Boxes = nil },
		"big box": func(q *api.AdoptCertificateQuery) {
			q.Adoption.Boxes = []exportbundle.Box{{Voter: [32]byte{4}, Sealed: make([]byte, 32<<10+1)}}
		},
		"no window": func(q *api.AdoptCertificateQuery) { q.Adoption.ImportEpoch = 0 },
	} {
		q := ok
		mut(&q)
		if validAdoptCertificate(q) {
			t.Errorf("%s was accepted", name)
		}
	}
}
