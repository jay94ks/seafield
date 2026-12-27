// SPDX-License-Identifier: Apache-2.0

package network

import (
	"sync"
	"testing"

	"github.com/google/nftables"
	"github.com/mdlayher/netlink"
)

// Conns share the set ID counter: their sets take different IDs when added at
// once (run with -race).
func TestSetIDsAcrossConns(t *testing.T) {
	const conns, sets = 4, 50
	ids := make(chan uint32, conns*sets)
	var wg sync.WaitGroup
	for range conns {
		c, err := nftables.New(nftables.WithTestDial(func(req []netlink.Message) ([]netlink.Message, error) { return req, nil }))
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range sets {
				s := &nftables.Set{Table: &nftables.Table{Name: "t", Family: nftables.TableFamilyIPv4}, Anonymous: true, Constant: true, KeyType: nftables.TypeIPAddr}
				if err := c.AddSet(s, nil); err != nil {
					t.Error(err)
					return
				}
				ids <- s.ID
			}
		}()
	}
	wg.Wait()
	close(ids)
	seen := map[uint32]bool{}
	for id := range ids {
		if seen[id] {
			t.Fatal("two sets took ID", id)
		}
		seen[id] = true
	}
}
