// SPDX-License-Identifier: Apache-2.0

package tenancy

import "testing"

func TestRaisedIngressDefaultsKeptAcrossChanges(t *testing.T) {
	base, err := NewQuotas([32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	base = base.WithServerDefaults(map[string][32]byte{"node-a": {2}})
	for _, c := range []struct {
		kept     bool
		requests int
		buffer   int
	}{
		{false, DefaultNodeLimit("node-a", [32]byte{2}).MaxIngressRequests, DefaultNodeLimit("node-a", [32]byte{2}).IngressBufferBytes},
		{true, RaisedMaxIngressRequests, RaisedIngressBufferBytes},
	} {
		q := base.WithRaisedIngressDefaults(true, c.kept)
		for i := range 2 { // a clone of a clone too
			if q, err = q.clone(); err != nil {
				t.Fatal(err)
			}
			v, ok := q.Limit("", "node-a")
			if !ok || v.MaxIngressRequests != c.requests || v.IngressBufferBytes != c.buffer {
				t.Fatal(c.kept, i, v.MaxIngressRequests, v.IngressBufferBytes)
			}
		}
	}
}
