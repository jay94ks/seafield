// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

func memoHolds(raw []byte) bool {
	decodedTopologies.mu.Lock()
	defer decodedTopologies.mu.Unlock()
	for _, row := range decodedTopologies.rows {
		if row.raw != nil && bytes.Equal(row.raw, raw) {
			return true
		}
	}
	return false
}

func sameTopology(t *testing.T, want, got lifecycle.Topology, nodes ...string) {
	t.Helper()
	if want.Epoch() != got.Epoch() || want.Revision() != got.Revision() || want.Cluster() != got.Cluster() || !reflect.DeepEqual(want.Configuration(), got.Configuration()) || !reflect.DeepEqual(want.Operations(), got.Operations()) {
		t.Fatal("remembered topology differs from a fresh decode")
	}
	for _, id := range nodes {
		a, aok := want.Node(id)
		b, bok := got.Node(id)
		if aok != bok || !reflect.DeepEqual(a, b) {
			t.Fatal("remembered node differs", id)
		}
	}
}

// The key checks remember decoded topologies by their exact bytes. Changed
// bytes are decoded again, the memo keeps its own copy of the bytes, and a
// topology that fails to decode is never remembered.
func TestReadTopologyRemembersExactBytesOnly(t *testing.T) {
	d, _, bk := runtimeMembers(t)
	fresh, err := d.Topology()
	if err != nil {
		t.Fatal(err)
	}
	if !d.checkTopology(func(got lifecycle.Topology) bool { sameTopology(t, fresh, got, "a", "b"); return true }) {
		t.Fatal("good topology answered false")
	}
	if !memoHolds(d.Runtime.Topology) {
		t.Fatal("decoded topology was not remembered")
	}
	if !d.MemberKey(memberKey(bk)) || !d.WorkKey(memberKey(bk)) || !d.ReplicationKey(memberKey(bk)) {
		t.Fatal("remembered topology changed the key answers")
	}

	// The memo owns its bytes: a caller changing its slice cannot make an
	// old decode answer for new bytes.
	raw := bytes.Clone(d.Runtime.Topology)
	d.Runtime.Topology[len(d.Runtime.Topology)/2] ^= 0xff
	if memoHolds(d.Runtime.Topology) || !memoHolds(raw) {
		t.Fatal("memo shares the caller's bytes")
	}
	d.Runtime.Topology = raw

	// A changed topology is decoded fresh, and the older one still answers.
	changed := beginRuntimeNode(t, d, "b", "remove-b", lifecycle.Remove)
	if bytes.Equal(changed.Runtime.Topology, d.Runtime.Topology) {
		t.Fatal("fixture did not change the topology")
	}
	freshChanged, _ := changed.Topology()
	if !changed.checkTopology(func(got lifecycle.Topology) bool { sameTopology(t, freshChanged, got, "a", "b"); return true }) {
		t.Fatal("changed topology answered false")
	}
	if !d.checkTopology(func(got lifecycle.Topology) bool { sameTopology(t, fresh, got, "a", "b"); return true }) {
		t.Fatal("older topology answered false")
	}

	// Failures are never kept.
	bad := []byte("not a topology")
	for i := 0; i < 2; i++ {
		if decodedTopologies.check(bad, func(lifecycle.Topology) bool { t.Fatal("bad topology decoded"); return true }) {
			t.Fatal("bad topology answered true")
		}
	}
	if memoHolds(bad) {
		t.Fatal("a failed decode was remembered")
	}
	if !memoHolds(d.Runtime.Topology) || !memoHolds(changed.Runtime.Topology) {
		t.Fatal("a failed decode pushed out a good row")
	}
}
