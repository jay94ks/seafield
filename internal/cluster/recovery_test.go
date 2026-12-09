// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"crypto/sha256"
	"errors"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"reflect"
	"testing"
)

type recoveryFakeStore struct {
	node RecoveryNode
	fail bool
	acks int
}

func (s *recoveryFakeStore) publish(candidate RecoveryNode) error {
	if s.fail {
		return errors.New("injected sync failure")
	}
	s.node = candidate
	return nil
}
func recoveryCmd(id, key, value string, expected uint64) state.Command {
	return state.Command{Actor: "admin", Epoch: 1, RequestID: id, Key: "workload/" + key, Value: value, Expected: expected}
}
func recoveryFixture(t *testing.T) (RecoveryNode, RecoveryVerified, []byte) {
	t.Helper()
	s, _ := state.New("admin")
	n := RecoveryNode{Shared: s, CurrentTerm: 7, Vote: "original-vote", Local: map[string]string{"private": "keep", "journal": "unknown"}}
	var err error
	n, err = RecoveryAdd(n, []RecoveryEntry{{1, 1, recoveryCmd("one", "task", "old", 0)}, {2, 1, recoveryCmd("two", "task", "new", 1)}, {3, 2, recoveryCmd("three", "other", "suffix", 0)}})
	if err != nil {
		t.Fatal(err)
	}
	n, err = RecoveryReplay(n, 2)
	if err != nil {
		t.Fatal(err)
	}
	m, b, err := RecoveryBuild(n.Shared, n.AppliedTerm, [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	r, _ := RecoveryBegin(m)
	if err := r.Append(0, b); err != nil {
		t.Fatal(err)
	}
	v, err := r.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return n, v, b
}
func TestStagingCrashAtomicInstallAndSuffixReplay(t *testing.T) {
	n, v, b := recoveryFixture(t)
	target, _ := state.New("admin")
	store := recoveryFakeStore{node: RecoveryNode{Shared: target, CurrentTerm: 9, Vote: "local", Local: map[string]string{"key": "secret"}, Log: n.Log}}
	r, _ := RecoveryBegin(v.meta)
	half := len(b) / 2
	if err := r.Append(0, b[:half]); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Finish(); err == nil {
		t.Fatal("partial installed")
	}
	if err := r.Append(1, b[:1]); err == nil {
		t.Fatal("conflicting overlap")
	}
	if err := r.Append(0, b[:half]); err != nil {
		t.Fatal("exact retransmit denied")
	}
	r, err := RecoveryResume(v.meta, r.Prefix())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Append(half, b[half:]); err != nil {
		t.Fatal(err)
	}
	verified, err := r.Finish()
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := RecoveryInstall(store.node, verified)
	if err != nil {
		t.Fatal(err)
	}
	store.fail = true
	if store.publish(candidate) == nil {
		t.Fatal("missing sync failure")
	}
	if store.node.Shared.Index() != 0 || store.acks != 0 {
		t.Fatal("ack/partial active state before sync")
	}
	store.fail = false
	if err := store.publish(candidate); err != nil {
		t.Fatal(err)
	}
	store.acks++
	if _, err := RecoveryInstall(store.node, verified); err != nil {
		t.Fatal("same durable snapshot reinstall", err)
	}
	if store.node.CurrentTerm != 9 || store.node.Vote != "local" || store.node.Local["key"] != "secret" || len(store.node.Log) != 1 {
		t.Fatal("local original/suffix replaced")
	}
	store.node, err = RecoveryReplay(store.node, 3)
	if err != nil || store.node.Shared.Object("workload/other").Value != "suffix" {
		t.Fatal("suffix replay", err)
	}
	if _, err := RecoveryInstall(store.node, v); err == nil {
		t.Fatal("installed stale snapshot")
	}
}
func TestCheckpointGCReplayGapsAndCorruption(t *testing.T) {
	n, v, b := recoveryFixture(t)
	before := n
	candidate, err := RecoveryCheckpoint(n, v)
	if err != nil || len(candidate.Log) != 1 || candidate.Installed.Index != 2 {
		t.Fatal(err)
	}
	if len(n.Log) != 3 || !reflect.DeepEqual(n, before) {
		t.Fatal("prefix removed before publication")
	}
	candidate, err = RecoveryReplay(candidate, 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RecoveryReplay(candidate, 4); err == nil {
		t.Fatal("missing committed suffix accepted")
	}
	if _, err := RecoveryAdd(n, []RecoveryEntry{{5, 2, recoveryCmd("gap", "a", "x", 0)}}); err == nil {
		t.Fatal("gap accepted")
	}
	if _, err := RecoveryAdd(n, []RecoveryEntry{{3, 2, recoveryCmd("conflict", "a", "x", 0)}}); err == nil {
		t.Fatal("divergent duplicate")
	}
	if got, err := RecoveryAdd(n, n.Log); err != nil || len(got.Log) != 3 {
		t.Fatal("same log replay", err)
	}
	for _, mutate := range []func(*RecoveryMetadata, []byte){func(m *RecoveryMetadata, b []byte) { b[0] ^= 1 }, func(m *RecoveryMetadata, b []byte) { m.Index++ }, func(m *RecoveryMetadata, b []byte) { m.Schema = 2 }, func(m *RecoveryMetadata, b []byte) { m.Configuration = [32]byte{} }} {
		m := v.meta
		data := append([]byte(nil), b...)
		mutate(&m, data)
		r, err := RecoveryBegin(m)
		if err == nil {
			_ = r.Append(0, data)
			_, err = r.Finish()
		}
		if err == nil {
			t.Fatal("corrupted snapshot accepted")
		}
	}
	wrong := v
	wrong.meta.Term = 8
	fresh, _ := state.New("admin")
	out, err := RecoveryInstall(RecoveryNode{Shared: fresh, Log: n.Log}, wrong)
	if err != nil || len(out.Log) != 0 {
		t.Fatal("kept mismatched suffix", err)
	}
	if _, err := RecoveryInstall(RecoveryNode{Shared: fresh}, RecoveryVerified{}); err == nil {
		t.Fatal("unverified install")
	}
	m := v.meta
	m.Digest = sha256.Sum256([]byte("bad"))
	if _, err := RecoveryResume(m, make([]byte, m.Size+1)); err == nil {
		t.Fatal("oversized stage")
	}
}

func TestMissingAppliedLogAndWrongTermAreRejected(t *testing.T) {
	n, _, _ := recoveryFixture(t)
	bad := n
	bad.Log = nil
	if _, err := RecoveryReplay(bad, 2); err == nil {
		t.Fatal("lost applied prefix accepted without snapshot")
	}
	bad = n
	bad.AppliedTerm = 2
	if _, err := RecoveryReplay(bad, 2); err == nil {
		t.Fatal("wrong applied term accepted")
	}
}
