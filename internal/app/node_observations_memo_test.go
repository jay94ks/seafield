// SPDX-License-Identifier: Apache-2.0

package app

import (
	"crypto/ed25519"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/observability"
)

func memoReport(t *testing.T, seq uint64) (string, []byte, observability.Report) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	r := observability.Report{Kind: "node-observation", Schema: 1, Cluster: [32]byte{1}, Node: "node-a", Key: [32]byte(pub), Index: 5, At: 1000,
		DNSUpstream: &observability.DNSUpstream{Sequence: seq, ChangedAt: 900}}
	r.Signature = ed25519.Sign(priv, observability.SigningBytes(r))
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return "node-observation/node-a/" + r.Source(), raw, r
}

// A repeated read of unchanged bytes equals a fresh Decode; changed bytes
// are decoded again; a path that is no longer stored is dropped.
func TestDecodedObservationsMatchFreshDecode(t *testing.T) {
	var d decodedObservations
	path, raw, _ := memoReport(t, 1)
	fresh, err := observability.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		got, err := d.decode(path, raw)
		if err != nil || !reflect.DeepEqual(got, fresh) {
			t.Fatalf("read %d: %v %+v", i, err, got)
		}
	}
	_, raw2, _ := memoReport(t, 2)
	got, err := d.decode(path, raw2)
	want, _ := observability.Decode(raw2)
	if err != nil || !reflect.DeepEqual(got, want) || got.DNSUpstream.Sequence != 2 {
		t.Fatalf("changed bytes answered from the old report: %v %+v", err, got)
	}
	if _, err := d.decode("node-observation/node-a/other", raw2); err == nil {
		t.Fatal("a report stored under another path was accepted")
	}
	d.keep(map[string][]byte{})
	if len(d.byID) != 0 {
		t.Fatal("entry for a removed path kept")
	}
}
