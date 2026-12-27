// SPDX-License-Identifier: Apache-2.0

package network

import (
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"slices"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"
)

// A build's refused destinations are kept in a table of its own, so that a
// rewrite of the egress table does not empty it. Its chain runs after the
// egress table marked what may go out and before the isolation table drops
// the rest: a new packet of the build without the mark is one the lists do
// not allow. Nothing is logged per packet.

// maxBlockedDestinations is how many destinations one build keeps.
const maxBlockedDestinations = 64

const blockedSet = "blocked"

// BlockedDestination is one address and port a build was refused.
type BlockedDestination struct {
	Addr     netip.Addr
	Protocol uint8 // unix.IPPROTO_TCP or unix.IPPROTO_UDP
	Port     uint16
}

func blockedTableName(job [32]byte) string { return "sfc_blocked_" + hex.EncodeToString(job[:8]) }

func blockedTable(c *nftables.Conn, job [32]byte) (*nftables.Table, error) {
	tables, err := c.ListTablesOfFamily(nftables.TableFamilyIPv4)
	if err != nil {
		return nil, err
	}
	name := blockedTableName(job)
	i := slices.IndexFunc(tables, func(t *nftables.Table) bool { return t.Name == name })
	if i < 0 {
		return nil, nil
	}
	return tables[i], nil
}

// WatchBlocked starts keeping what source is refused for job. A table the
// job already has stays, with what it holds.
func WatchBlocked(job [32]byte, source netip.Addr) error {
	if !source.Is4() {
		return ErrPolicy
	}
	c := nftConn()
	if t, err := blockedTable(c, job); err != nil || t != nil {
		return err
	}
	t := c.AddTable(&nftables.Table{Name: blockedTableName(job), Family: nftables.TableFamilyIPv4})
	set := &nftables.Set{Table: t, Name: blockedSet, KeyType: nftables.MustConcatSetType(nftables.TypeIPAddr, nftables.TypeInetProto, nftables.TypeInetService), Concatenation: true, Dynamic: true, Size: maxBlockedDestinations}
	if err := c.AddSet(set, nil); err != nil {
		return err
	}
	accept := nftables.ChainPolicyAccept
	chain := c.AddChain(&nftables.Chain{Name: "forward", Table: t, Type: nftables.ChainTypeFilter, Hooknum: nftables.ChainHookForward, Priority: nftables.ChainPriorityRef(-20), Policy: &accept})
	address := source.As4()
	for _, protocol := range []byte{unix.IPPROTO_TCP, unix.IPPROTO_UDP} {
		c.AddRule(&nftables.Rule{Table: t, Chain: chain, Exprs: []expr.Any{
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: 12, Len: 4},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: address[:]},
			&expr.Meta{Key: expr.MetaKeyMARK, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: make([]byte, 4)},
			&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{protocol}},
			// The key is the three 4-byte registers from NFT_REG32_00.
			&expr.Payload{DestRegister: unix.NFT_REG32_00, Base: expr.PayloadBaseNetworkHeader, Offset: 16, Len: 4},
			&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: unix.NFT_REG32_01},
			&expr.Payload{DestRegister: unix.NFT_REG32_02, Base: expr.PayloadBaseTransportHeader, Offset: 2, Len: 2},
			&expr.Dynset{SrcRegKey: unix.NFT_REG32_00, SetName: set.Name, SetID: set.ID, Operation: unix.NFT_DYNSET_OP_ADD},
		}})
	}
	return flushNFT(c)
}

// ReadBlocked is what job was refused, nothing when it is not watched.
func ReadBlocked(job [32]byte) ([]BlockedDestination, error) {
	c := nftConn()
	t, err := blockedTable(c, job)
	if err != nil || t == nil {
		return nil, err
	}
	set, err := c.GetSetByName(t, blockedSet)
	if err != nil {
		return nil, err
	}
	elements, err := c.GetSetElements(set)
	if err != nil {
		return nil, err
	}
	var out []BlockedDestination
	for _, e := range elements {
		if len(e.Key) != 12 {
			continue
		}
		out = append(out, BlockedDestination{Addr: netip.AddrFrom4([4]byte(e.Key[:4])), Protocol: e.Key[4], Port: binary.BigEndian.Uint16(e.Key[8:10])})
	}
	slices.SortFunc(out, func(a, b BlockedDestination) int {
		if c := a.Addr.Compare(b.Addr); c != 0 {
			return c
		}
		return int(a.Port) - int(b.Port)
	})
	return out, nil
}

// UnwatchBlocked removes job's table.
func UnwatchBlocked(job [32]byte) error {
	c := nftConn()
	t, err := blockedTable(c, job)
	if err != nil || t == nil {
		return err
	}
	c.DelTable(t)
	return flushNFT(c)
}
