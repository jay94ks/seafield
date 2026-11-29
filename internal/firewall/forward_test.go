// SPDX-License-Identifier: Apache-2.0

package firewall

import (
	"reflect"
	"testing"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"

	"github.com/jay94ks/seafield/internal/observability"
)

// Forward-hook drops and Docker's leftovers are found; sfcd's own sfc_*
// tables and rules that match something are not.
func TestForwardBlocks(t *testing.T) {
	ip := &nftables.Table{Family: nftables.TableFamilyIPv4, Name: "filter"}
	ip6 := &nftables.Table{Family: nftables.TableFamilyIPv6, Name: "filter"}
	nat := &nftables.Table{Family: nftables.TableFamilyIPv4, Name: "nat"}
	own := &nftables.Table{Family: nftables.TableFamilyINet, Name: "sfc_i_0011"}
	ops := &nftables.Table{Family: nftables.TableFamilyINet, Name: "ops"}
	drop, accept := nftables.ChainPolicyDrop, nftables.ChainPolicyAccept
	fwd := func(t *nftables.Table, name string, p *nftables.ChainPolicy) *nftables.Chain {
		return &nftables.Chain{Name: name, Table: t, Type: nftables.ChainTypeFilter, Hooknum: nftables.ChainHookForward, Priority: nftables.ChainPriorityFilter, Policy: p}
	}
	chains := []*nftables.Chain{
		fwd(ip, "FORWARD", &drop),
		{Name: "DOCKER", Table: ip}, {Name: "DOCKER-USER", Table: ip}, {Name: "DOCKER", Table: nat},
		fwd(ip6, "FORWARD", &accept),
		fwd(own, "forward", &drop),
		fwd(ops, "fw", &accept),
	}
	rules := map[*nftables.Chain][]*nftables.Rule{
		chains[4]: {{Exprs: []expr.Any{&expr.Counter{}, &expr.Verdict{Kind: expr.VerdictDrop}}}},
		chains[6]: {{Exprs: []expr.Any{&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1}, &expr.Cmp{Register: 1, Data: []byte("eth9\x00")}, &expr.Verdict{Kind: expr.VerdictDrop}}}},
	}
	got, err := forwardBlocks(chains, func(c *nftables.Chain) ([]*nftables.Rule, error) { return rules[c], nil })
	want := []Block{
		{BlockDocker, "ip", "filter", "DOCKER"},
		{BlockForwardPolicy, "ip", "filter", "FORWARD"},
		{BlockDocker, "ip", "nat", "DOCKER"},
		{BlockForwardRule, "ip6", "filter", "FORWARD"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v (%v)", got, want, err)
	}
}

// The host report accepts exactly the codes Blocks can report.
func TestBlockCodesMatchTheReport(t *testing.T) {
	if !reflect.DeepEqual(BlockCodes, observability.ForwardBlockCodes) {
		t.Fatal(BlockCodes, observability.ForwardBlockCodes)
	}
}
