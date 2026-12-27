// SPDX-License-Identifier: Apache-2.0

package network

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"slices"
	"strings"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"
)

// GatewayUse is one kind of connection a container opened to its own
// gateway on another port than DNS: what it reaches of its server.
type GatewayUse struct {
	Container netip.Addr
	Protocol  string // tcp or udp
	Port      uint16
}

// MaxGatewayUses bounds each address family's set; further kinds of
// connection are not recorded.
const MaxGatewayUses = 256

// The counting table is its own: it only counts, never drops, is not part
// of the isolation table's read-back, and keeps its sets while the Bridges
// change.
func gatewayUseTable(owner string) *nftables.Table {
	h := sha256.Sum256([]byte("sfc-gateway-use-1\x00" + owner))
	return &nftables.Table{Name: "sfc_gwuse_" + hex.EncodeToString(h[:16]), Family: nftables.TableFamilyINet}
}

var gatewayUseSets = []struct {
	name string
	v6   bool
	addr nftables.SetDatatype
}{{"use4", false, nftables.TypeIPAddr}, {"use6", true, nftables.TypeIP6Addr}}

// bridgeDevices are the devices of the managed Bridges, sorted.
func bridgeDevices(s IsolationSpec) []string {
	var out []string
	for _, b := range s.Bridges {
		if b.Managed {
			out = append(out, b.Device)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// CountGatewayUse makes owner's counting table hold the rules of s's managed
// Bridges. It is idempotent and keeps what was recorded.
func CountGatewayUse(ctx context.Context, s IsolationSpec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return countDevices(s.Owner, bridgeDevices(s))
}

func countDevices(owner string, devices []string) error {
	c := nftConn()
	table := gatewayUseTable(owner)
	priority := nftables.ChainPriority(-9) // after isolation (-10): what it drops is not counted
	policy := nftables.ChainPolicyAccept
	chain := &nftables.Chain{Name: "input", Table: table, Type: nftables.ChainTypeFilter, Hooknum: nftables.ChainHookInput, Priority: &priority, Policy: &policy}
	mark := gatewayUseMark(devices)
	if gatewayUseCurrent(c, table, chain, devices) {
		return nil
	}
	c.AddTable(table)
	sets := make([]*nftables.Set, len(gatewayUseSets))
	for i, set := range gatewayUseSets {
		sets[i] = &nftables.Set{Table: table, Name: set.name, KeyType: nftables.MustConcatSetType(set.addr, nftables.TypeInetProto, nftables.TypeInetService), Concatenation: true, Dynamic: true, Size: MaxGatewayUses}
		if err := c.AddSet(sets[i], nil); err != nil {
			return err
		}
	}
	c.AddChain(chain)
	c.FlushChain(chain)
	for _, device := range devices {
		for i, set := range gatewayUseSets {
			for _, proto := range []byte{unix.IPPROTO_TCP, unix.IPPROTO_UDP} {
				c.AddRule(&nftables.Rule{Table: table, Chain: chain, UserData: mark, Exprs: gatewayUseRule(device, sets[i], set.v6, proto)})
			}
		}
	}
	return flushNFT(c)
}

// gatewayUseMark names the Bridges a rule was written for. It is a hash:
// the kernel takes at most 256 bytes of rule user data.
func gatewayUseMark(devices []string) []byte {
	h := sha256.Sum256([]byte(strings.Join(devices, ",")))
	return []byte("sfc-gateway-use:" + hex.EncodeToString(h[:]))
}

// gatewayUseCurrent reports that the chain exists with exactly devices'
// rules; with no Bridge that is a chain without rules.
func gatewayUseCurrent(c *nftables.Conn, table *nftables.Table, chain *nftables.Chain, devices []string) bool {
	if _, err := c.ListChain(table, chain.Name); err != nil {
		return false
	}
	got, err := c.GetRules(table, chain)
	mark := gatewayUseMark(devices)
	return err == nil && len(got) == len(devices)*len(gatewayUseSets)*2 &&
		!slices.ContainsFunc(got, func(r *nftables.Rule) bool { return !bytes.Equal(r.UserData, mark) })
}

// gatewayUseRule records source address, protocol and destination port of a
// new connection from device to another port than 53.
func gatewayUseRule(device string, set *nftables.Set, v6 bool, proto byte) []expr.Any {
	name := make([]byte, 16)
	copy(name, device)
	family, offset, length, words := byte(unix.NFPROTO_IPV4), uint32(12), uint32(4), uint32(1)
	if v6 {
		family, offset, length, words = unix.NFPROTO_IPV6, 8, 16, 4
	}
	// The key is loaded into consecutive 32-bit registers.
	key := uint32(unix.NFT_REG32_00)
	return []expr.Any{
		&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1}, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: name},
		&expr.Meta{Key: expr.MetaKeyNFPROTO, Register: 1}, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{family}},
		&expr.Ct{Key: expr.CtKeySTATE, Register: 1},
		&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: 4, Mask: binary.NativeEndian.AppendUint32(nil, expr.CtStateBitNEW), Xor: make([]byte, 4)},
		&expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: make([]byte, 4)},
		&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1}, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{proto}},
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 2, Len: 2}, &expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: []byte{0, 53}},
		&expr.Payload{DestRegister: key, Base: expr.PayloadBaseNetworkHeader, Offset: offset, Len: length},
		&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: key + words},
		&expr.Payload{DestRegister: key + words + 1, Base: expr.PayloadBaseTransportHeader, Offset: 2, Len: 2},
		&expr.Dynset{SrcRegKey: key, SetName: set.Name, SetID: set.ID, Operation: unix.NFT_DYNSET_OP_ADD},
	}
}

// GatewayUses reads what was recorded since owner's counting table was made,
// sorted; full says a set holds MaxGatewayUses, so there may be more.
func GatewayUses(owner string) (uses []GatewayUse, full bool, err error) {
	c := nftConn()
	table := gatewayUseTable(owner)
	sets, err := nftRetry(func() ([]*nftables.Set, error) { return c.GetSets(table) })
	if err != nil {
		if tables, e := c.ListTablesOfFamily(table.Family); e == nil && !slices.ContainsFunc(tables, func(t *nftables.Table) bool { return t.Name == table.Name }) {
			return nil, false, nil
		}
		return nil, false, err
	}
	for _, want := range gatewayUseSets {
		i := slices.IndexFunc(sets, func(s *nftables.Set) bool { return s.Name == want.name })
		if i < 0 {
			continue
		}
		elements, err := nftRetry(func() ([]nftables.SetElement, error) { return c.GetSetElements(sets[i]) })
		if err != nil {
			return nil, false, err
		}
		full = full || len(elements) >= MaxGatewayUses
		for _, e := range elements {
			if u, ok := gatewayUseKey(e.Key, want.v6); ok {
				uses = append(uses, u)
			}
		}
	}
	slices.SortFunc(uses, func(a, b GatewayUse) int {
		if n := a.Container.Compare(b.Container); n != 0 {
			return n
		}
		if n := strings.Compare(a.Protocol, b.Protocol); n != 0 {
			return n
		}
		return int(a.Port) - int(b.Port)
	})
	return uses, full, nil
}

// gatewayUseKey splits a set key: the address, then protocol and port each
// padded to four bytes.
func gatewayUseKey(key []byte, v6 bool) (GatewayUse, bool) {
	n := 4
	if v6 {
		n = 16
	}
	if len(key) < n+8 {
		return GatewayUse{}, false
	}
	address, ok := netip.AddrFromSlice(key[:n])
	protocol := map[byte]string{unix.IPPROTO_TCP: "tcp", unix.IPPROTO_UDP: "udp"}[key[n]]
	if !ok || protocol == "" {
		return GatewayUse{}, false
	}
	return GatewayUse{Container: address, Protocol: protocol, Port: binary.BigEndian.Uint16(key[n+4:])}, true
}
