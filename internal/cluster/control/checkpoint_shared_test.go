// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

func sharedCheckpointFixture(t testing.TB, size int) (state.State, Policy, []byte) {
	p := Policy{Cluster: [32]byte{91}, TrustRoot: [32]byte{93}}
	empty, _ := state.New("admin")
	raw := []byte(`{"Rows":[{"V":"` + strings.Repeat("a", size) + `"}],"Revision":1}`)
	writes, code := writeCheckpoint(empty, MembersKey, p.Cluster, p.TrustRoot, 1, raw)
	if code != state.Applied {
		t.Fatal("write", code)
	}
	c := state.Command{Kind: state.Module, Actor: "admin", Epoch: 1, RequestID: "shared1", Key: MembersKey, Value: "fixed-test-checkpoint"}
	s, result, err := state.ApplyReduced(empty, 1, c, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil || result.Code != state.Applied {
		t.Fatal("apply", result, err)
	}
	return s, p, raw
}

// The shared read gives the same bytes and revision as the owned read, on a
// miss and on a hit, does not copy on a hit, and leaves the owned read's
// copies independent of what it hands out.
func TestReadCheckpointSharedMatchesOwned(t *testing.T) {
	s, p, want := sharedCheckpointFixture(t, 3*blobPartSize)
	for i := 0; i < 3; i++ {
		owned, ownedRev, err := readCheckpoint(s, MembersKey, p.Cluster, p.TrustRoot)
		if err != nil || !bytes.Equal(owned, want) {
			t.Fatal("owned read", i, err)
		}
		shared, sharedRev, err := readCheckpointShared(s, MembersKey, p.Cluster, p.TrustRoot)
		if err != nil || !bytes.Equal(shared, want) || sharedRev != ownedRev {
			t.Fatal("shared read", i, err)
		}
		owned[0] = 'X'
		if again, _, _ := readCheckpointShared(s, MembersKey, p.Cluster, p.TrustRoot); !bytes.Equal(again, want) {
			t.Fatal("an owned copy changed the memo")
		}
	}
	a, _, _ := readCheckpointShared(s, MembersKey, p.Cluster, p.TrustRoot)
	b, _, _ := readCheckpointShared(s, MembersKey, p.Cluster, p.TrustRoot)
	if &a[0] != &b[0] {
		t.Fatal("a hit copied the book")
	}
	if !sameBytes(a, b) || sameBytes(a, append([]byte(nil), a[:len(a)-1]...)) {
		t.Fatal("sameBytes")
	}
	foreign := p
	foreign.TrustRoot = [32]byte{99}
	if _, _, err := readCheckpointShared(s, MembersKey, foreign.Cluster, foreign.TrustRoot); err == nil {
		t.Fatal("other trust root accepted from the memo")
	}
}

func BenchmarkReadCheckpoint(b *testing.B) {
	s, p, _ := sharedCheckpointFixture(b, 24*blobPartSize)
	for _, mode := range []string{"owned", "shared"} {
		b.Run(fmt.Sprint(mode), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if mode == "owned" {
					readCheckpoint(s, MembersKey, p.Cluster, p.TrustRoot)
				} else {
					readCheckpointShared(s, MembersKey, p.Cluster, p.TrustRoot)
				}
			}
		})
	}
}
