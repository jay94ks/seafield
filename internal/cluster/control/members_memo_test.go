// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
)

// Members remembers checkpoints that passed full validation. A repeated read
// returns the same directory as a fresh owned copy, and the memo never
// answers for another policy.
func TestMembersMemoReturnsOwnedCopiesPerPolicy(t *testing.T) {
	peer := func(id string, i int) config.Peer {
		seed := sha256.Sum256([]byte(fmt.Sprint("memo", i)))
		key := ed25519.NewKeyFromSeed(seed[:])
		return config.Peer{ID: id, Key: hex.EncodeToString(key.Public().(ed25519.PublicKey)), Endpoint: fmt.Sprintf("127.0.0.1:%d", 9100+i), Voter: i == 0}
	}
	genesis := peer("node-a", 0)
	var root [32]byte
	public, _ := hex.DecodeString(genesis.Key)
	copy(root[:], public)
	p := Policy{Cluster: [32]byte{81}, BootstrapKey: [32]byte{82}, TrustRoot: root, Genesis: genesis}
	d, err := membership.New(p.Cluster, genesis)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = d.Invite(peer("node-b", 1), "join-b", nil); err != nil {
		t.Fatal(err)
	}
	s, _ := state.New("admin")
	writes, code := p.memberCheckpoint(s, d)
	if code != state.Applied {
		t.Fatal(code)
	}
	c := state.Command{Kind: state.Module, Actor: "admin", Epoch: 1, RequestID: "memo", Key: MembersKey, Value: "fixed-test-checkpoint"}
	s, result, err := state.ApplyReduced(s, 1, c, p.Validate, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil || result.Code != state.Applied {
		t.Fatal(result, err)
	}
	first, err := p.Members(s)
	if err != nil || !reflect.DeepEqual(d, first) {
		t.Fatal("first read", err)
	}
	if !checkedMembers.has(p.membersKey(mustMembersRaw(t, p, s))) {
		t.Fatal("validated checkpoint was not remembered")
	}
	first.Entries[0].Peer.ID = "changed-by-caller"
	second, err := p.Members(s)
	if err != nil || !reflect.DeepEqual(d, second) {
		t.Fatal("memo read differs or shares the caller's copy", err)
	}
	// Deeper changes do not reach the remembered directory either.
	second.Entries[0].Keys = append(second.Entries[0].Keys, second.Entries[0].Keys...)
	second.Entries = append(second.Entries[:1], second.Entries...)
	if third, err := p.Members(s); err != nil || !reflect.DeepEqual(d, third) {
		t.Fatal("a caller's nested change reached the memo", err)
	}
	// A changed members object is decoded again, not served from the memo.
	changed, err := d.Invite(peer("node-c", 2), "join-c", nil)
	if err != nil {
		t.Fatal(err)
	}
	empty, _ := state.New("admin")
	writes, code = p.memberCheckpoint(empty, changed)
	if code != state.Applied {
		t.Fatal(code)
	}
	s2, result, err := state.ApplyReduced(empty, 1, c, p.Validate, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil || result.Code != state.Applied {
		t.Fatal(result, err)
	}
	if got, err := p.Members(s2); err != nil || !reflect.DeepEqual(changed, got) {
		t.Fatal("changed members served from the memo", err)
	}
	if got, err := p.Members(s); err != nil || !reflect.DeepEqual(d, got) {
		t.Fatal("older view read the newer members", err)
	}
	other := p
	other.Cluster = [32]byte{83}
	if _, err = other.Members(s); err == nil {
		t.Fatal("memo answered for another cluster")
	}
}

func mustMembersRaw(t *testing.T, p Policy, s state.State) ([]byte, uint64) {
	t.Helper()
	raw, revision, err := readCheckpoint(s, MembersKey, p.Cluster, p.TrustRoot)
	if err != nil {
		t.Fatal(err)
	}
	return raw, revision
}

// Only a voter of the committed members is taken as one: the genesis voter,
// yes; an invited node and a key that is not in the directory, no.
func TestPolicyVoterKeyAnswersFromTheCommittedMembers(t *testing.T) {
	key := func(i int) (config.Peer, [32]byte) {
		seed := sha256.Sum256([]byte(fmt.Sprint("voter", i)))
		pub := ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey)
		var k [32]byte
		copy(k[:], pub)
		return config.Peer{ID: fmt.Sprint("node-", i), Key: hex.EncodeToString(pub), Endpoint: fmt.Sprintf("127.0.0.1:%d", 9200+i), Voter: i == 0}, k
	}
	genesis, voterKey := key(0)
	invited, invitedKey := key(1)
	_, strangerKey := key(2)
	p := Policy{Cluster: [32]byte{84}, BootstrapKey: [32]byte{85}, TrustRoot: voterKey, Genesis: genesis}
	d, err := membership.New(p.Cluster, genesis)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = d.Invite(invited, "join-1", nil); err != nil {
		t.Fatal(err)
	}
	s, _ := state.New("admin")
	writes, code := p.memberCheckpoint(s, d)
	if code != state.Applied {
		t.Fatal(code)
	}
	c := state.Command{Kind: state.Module, Actor: "admin", Epoch: 1, RequestID: "voter", Key: MembersKey, Value: "fixed-test-checkpoint"}
	s, result, err := state.ApplyReduced(s, 1, c, p.Validate, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil || result.Code != state.Applied {
		t.Fatal(result, err)
	}
	if !p.VoterKey(s, voterKey) {
		t.Fatal("the committed voter was refused")
	}
	if p.VoterKey(s, invitedKey) {
		t.Fatal("an invited node was taken as a voter")
	}
	if p.VoterKey(s, strangerKey) {
		t.Fatal("a stranger was taken as a voter")
	}
}
