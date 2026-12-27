// SPDX-License-Identifier: Apache-2.0

package server

import (
	"reflect"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/store"
)

func TestACMEIssuedCount(t *testing.T) {
	f, _, _, _ := acmeFixture(t)
	s := f.srv
	now := s.now()
	put := func(id, cert string, finalized time.Time, state, ca string, names ...string) {
		o := &store.ACMEOrder{ID: id, Cert: cert, At: finalized.Add(-time.Minute), State: state, CA: ca, Names: names,
			Steps: []store.ACMEStep{{Name: "finalize", State: "done", At: finalized}}}
		if err := s.opt.Store.PutACMEOrder(o); err != nil {
			t.Fatal(err)
		}
	}
	put("edge-out", "a", now.Add(-acmeWindow-time.Second), "done", "letsencrypt", "a.example.com")
	put("edge-in", "a", now.Add(-acmeWindow+time.Minute), "done", "letsencrypt", "a.example.com")
	put("store-failed", "b", now.Add(-time.Hour), "failed", "letsencrypt-staging", "a.example.com", "b.example.co.uk")
	put("old-row", "def", now.Add(-time.Minute), "done", "")
	put("old-deleted", "gone", now.Add(-time.Minute), "done", "")
	if err := s.opt.Store.PutACMEOrder(&store.ACMEOrder{ID: "no-finalize", Cert: "a", At: now, State: "failed", CA: "letsencrypt", Names: []string{"a.example.com"}}); err != nil {
		t.Fatal(err)
	}

	got, err := s.acmeIssued([]*store.ACMECert{{Name: "def", Names: []string{"Z.Example.com", "y.example.com"}, Account: "le"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %+v", got)
	}
	if !reflect.DeepEqual(got[1].Domains, []string{"example.co.uk", "example.com"}) || got[1].CA != "letsencrypt-staging" {
		t.Fatalf("two domains, staging: %+v", got[1])
	}
	if !reflect.DeepEqual(got[2].Names, []string{"y.example.com", "z.example.com"}) || got[2].Account != "le" || got[2].CA != "" {
		t.Fatalf("row without names: %+v", got[2])
	}
}
