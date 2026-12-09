// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// An applied isolation whose table is gone is made again; one that is there
// but differs is refused, and both say which table.
func TestRepairIsolationRemakesOnlyAMissingTable(t *testing.T) {
	spec := network.IsolationSpec{Schema: 1, Owner: "a/b"}
	name := network.IsolationTableName(spec.Owner)
	present := false
	applied := 0
	inspect := func(network.IsolationSpec) (bool, error) { return present, nil }
	apply := func(_ context.Context, previous *network.IsolationSpec, target network.IsolationSpec, create bool) error {
		if previous != nil || !create || target.Owner != spec.Owner {
			t.Fatal("not a fresh create of the applied spec")
		}
		applied++
		present = true
		return nil
	}
	if err := repairIsolation(context.Background(), spec, inspect, apply); err != nil || applied != 1 {
		t.Fatal(err, applied)
	}
	if err := repairIsolation(context.Background(), spec, inspect, apply); err != nil || applied != 1 {
		t.Fatal("a present table was made again", err, applied)
	}
	present = false
	failing := func(context.Context, *network.IsolationSpec, network.IsolationSpec, bool) error {
		return errors.New("nft busy")
	}
	if err := repairIsolation(context.Background(), spec, inspect, failing); !errors.Is(err, network.ErrKernelOwnership) || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "nft busy") {
		t.Fatal(err)
	}
	differs := func(network.IsolationSpec) (bool, error) { return false, errors.New("chain forward: 3 rules, want 4") }
	if err := repairIsolation(context.Background(), spec, differs, func(context.Context, *network.IsolationSpec, network.IsolationSpec, bool) error {
		t.Fatal("a table that differs was replaced")
		return nil
	}); !errors.Is(err, network.ErrKernelOwnership) || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "3 rules") {
		t.Fatal(err)
	}
}

// A new consumer (a Task joining a network) is admitted only when the kernel
// holds the applied isolation table now. A record that says applied while
// the table is gone or differs refuses it: fail-closed, also while the owner
// pass is failing and the workloads run anyway.
func TestIsolationAdmissionFailsClosedOnKernelReadback(t *testing.T) {
	record := isolationRecordFixture(t)
	op := record.State.Pending
	var err error
	if record.State, err = reconcile.Settle(record.State, op.ID, reconcile.EffectApplied); err != nil {
		t.Fatal(err)
	}
	if record.State.Pending != nil || !record.State.Applied.Present {
		t.Fatal("fixture not applied")
	}
	source := record.Source
	present := func(network.IsolationSpec) (bool, error) { return true, nil }
	if err := isolationAdmission(record, source, present); err != nil {
		t.Fatal("an applied, present table refused", err)
	}
	missing := func(network.IsolationSpec) (bool, error) { return false, nil }
	if err := isolationAdmission(record, source, missing); !errors.Is(err, network.ErrKernelOwnership) {
		t.Fatal("a consumer was admitted while the isolation table is gone", err)
	}
	differs := func(network.IsolationSpec) (bool, error) { return false, errors.New("chain forward: 3 rules, want 4") }
	if err := isolationAdmission(record, source, differs); !errors.Is(err, network.ErrKernelOwnership) {
		t.Fatal("a consumer was admitted while the isolation table differs", err)
	}
	if err := isolationAdmission(record, [32]byte{1}, present); !errors.Is(err, reconcile.ErrPending) {
		t.Fatal("a consumer was admitted on an isolation of other sources", err)
	}
}

// An Apply retry whose owner table is gone entirely (create false: jay2,
// 2026-12-01) first makes the applied spec again, exactly; a table that is
// there is left to the Apply, and a first Apply has nothing to repair.
func TestRepairPendingIsolationRemakesTheAppliedSpecFirst(t *testing.T) {
	previous := network.IsolationSpec{Schema: 1, Owner: "a/b"}
	exists, present := false, false
	var made []network.IsolationSpec
	existsFn := func(owner string) (bool, error) {
		if owner != previous.Owner {
			t.Fatal("asked another owner", owner)
		}
		return exists, nil
	}
	inspect := func(network.IsolationSpec) (bool, error) { return present, nil }
	apply := func(_ context.Context, old *network.IsolationSpec, target network.IsolationSpec, create bool) error {
		if old != nil || !create {
			t.Fatal("not a fresh create")
		}
		made = append(made, target)
		present = true
		return nil
	}
	if err := repairPendingIsolation(context.Background(), nil, existsFn, inspect, apply); err != nil || made != nil {
		t.Fatal("first Apply repaired", err, made)
	}
	if err := repairPendingIsolation(context.Background(), &previous, existsFn, inspect, apply); err != nil || len(made) != 1 || made[0].Owner != previous.Owner {
		t.Fatal(err, made)
	}
	exists, present = true, false
	if err := repairPendingIsolation(context.Background(), &previous, existsFn, inspect, apply); err != nil || len(made) != 1 {
		t.Fatal("a table that is there was made again", err, made)
	}
	broken := func(string) (bool, error) { return false, errors.New("netlink busy") }
	if err := repairPendingIsolation(context.Background(), &previous, broken, inspect, apply); err == nil || len(made) != 1 {
		t.Fatal("a failed readback was taken as missing", err, made)
	}
}
