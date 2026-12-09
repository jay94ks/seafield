// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"encoding/json"
	"testing"
)

func TestDrainKeepsInstalledMembershipAndOriginalSelection(t *testing.T) {
	d, _, bk := runtimeMembers(t)
	before, _ := d.Entry("b")
	topology, _ := d.Topology()
	n, err := d.BeginDrain("b", "drain-b", 0, json.RawMessage(`{"signed":"original"}`), json.RawMessage(`{"plan":"fixed"}`))
	d = checked(t, n, err)
	after, _ := d.Entry("b")
	current, _ := d.Topology()
	if before.Peer != after.Peer || current.Configuration().Index != topology.Configuration().Index || !d.MemberKey(memberKey(bk)) || !d.WorkKey(memberKey(bk)) || !d.Cordon("b").Enabled || len(d.Drains) != 1 {
		t.Fatal("drain isolated/removed node or lost original plan")
	}
	n, err = d.BeginDrain("b", "drain-b", d.Cordon("b").Revision, json.RawMessage(`{}`), json.RawMessage(`{}`))
	assertRejected(t, d, n, err)
}

func TestForgetDrainsKeepsRowsWithMovesLeft(t *testing.T) {
	d, _, _ := runtimeMembers(t)
	origin, plan := json.RawMessage(`{"signed":"original"}`), json.RawMessage(`{"plan":"fixed"}`)
	n, err := d.BeginDrain("a", "drain-a", 0, origin, plan, 1)
	d = checked(t, n, err)
	n, err = d.BeginDrain("b", "drain-b", 0, origin, plan)
	d = checked(t, n, err)
	n, err = d.ForgetDrains([]string{"drain-a"})
	assertRejected(t, d, n, err)
	n, err = d.ForgetDrains([]string{"missing"})
	assertRejected(t, d, n, err)
	n, err = d.ForgetDrains([]string{"drain-b"})
	d = checked(t, n, err)
	if len(d.Drains) != 1 || d.Drains[0].Operation != "drain-a" {
		t.Fatalf("drain rows %+v", d.Drains)
	}
}
