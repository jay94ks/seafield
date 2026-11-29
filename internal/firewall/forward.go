// SPDX-License-Identifier: Apache-2.0

package firewall

import (
	"context"
	"slices"
	"strings"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
)

// Block is another firewall's table on this server that can stop the
// packets sfcd forwards (containers, TUN networks): sfcd only warns, it
// never changes them. Code is one of BlockCodes; Family, Table and Chain
// name where (Chain is the first such chain of that table).
type Block struct {
	Code, Family, Table, Chain string
}

const (
	// BlockForwardPolicy: a base chain on the forward hook has policy drop.
	BlockForwardPolicy = "FORWARD_POLICY_DROP"
	// BlockForwardRule: a base chain on the forward hook drops or rejects
	// every packet with a rule that matches nothing.
	BlockForwardRule = "FORWARD_RULE_DROP"
	// BlockDocker: chains Docker leaves behind (DOCKER, DOCKER-USER, …).
	BlockDocker = "DOCKER_LEFTOVER"
)

// BlockCodes are the fixed Block codes.
var BlockCodes = []string{BlockForwardPolicy, BlockForwardRule, BlockDocker}

// MaxBlocks bounds what one server reports.
const MaxBlocks = 16

// Blocks reads the kernel ruleset over netlink and lists the tables that
// can block forwarded packets. sfcd's own sfc_* tables are left out. A
// server on iptables-legacy reports ErrLegacy: x_tables are not read.
func Blocks(ctx context.Context) ([]Block, error) {
	if legacy() {
		return nil, ErrLegacy
	}
	c, err := conn()
	if err != nil {
		return nil, err
	}
	defer c.CloseLasting()
	chains, err := c.ListChains()
	if err != nil {
		return nil, err
	}
	return forwardBlocks(chains, func(ch *nftables.Chain) ([]*nftables.Rule, error) { return c.GetRules(ch.Table, ch) })
}

func forwardBlocks(chains []*nftables.Chain, rules func(*nftables.Chain) ([]*nftables.Rule, error)) ([]Block, error) {
	out := []Block{}
	docker := map[string]bool{}
	add := func(b Block) {
		if len(out) < MaxBlocks && !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	for _, ch := range chains {
		if !shownFamily(ch.Table.Family) || strings.HasPrefix(ch.Table.Name, "sfc_") {
			continue
		}
		fam := familyName(ch.Table.Family)
		if strings.HasPrefix(ch.Name, "DOCKER") {
			key := fam + " " + ch.Table.Name
			if !docker[key] {
				docker[key] = true
				add(Block{Code: BlockDocker, Family: fam, Table: ch.Table.Name, Chain: ch.Name})
			}
		}
		if ch.Hooknum == nil || *ch.Hooknum != *nftables.ChainHookForward || ch.Type != nftables.ChainTypeFilter {
			continue
		}
		if policy(ch) == "drop" {
			add(Block{Code: BlockForwardPolicy, Family: fam, Table: ch.Table.Name, Chain: ch.Name})
			continue
		}
		list, err := rules(ch)
		if err != nil {
			return out, err
		}
		for _, r := range list {
			if dropsAll(r.Exprs) {
				add(Block{Code: BlockForwardRule, Family: fam, Table: ch.Table.Name, Chain: ch.Name})
				break
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Block) int {
		return strings.Compare(a.Family+" "+a.Table+" "+a.Chain+" "+a.Code, b.Family+" "+b.Table+" "+b.Chain+" "+b.Code)
	})
	return out, nil
}

// dropsAll: the rule has no match, only counters and a drop or reject.
func dropsAll(exprs []expr.Any) bool {
	drop := false
	for _, e := range exprs {
		switch v := e.(type) {
		case *expr.Counter, *expr.Log:
		case *expr.Reject:
			drop = true
		case *expr.Verdict:
			drop = v.Kind == expr.VerdictDrop
		case *expr.Target:
			if v.Name != "REJECT" && v.Name != "DROP" {
				return false
			}
			drop = true
		default:
			return false
		}
	}
	return drop
}

// Text says what b is and how the operator fixes it, in one line for the
// CLI and the daemon log. sfcd never runs it.
func (b Block) Text() string {
	where := b.Family + " " + b.Table + " " + b.Chain
	tool := map[string]string{"ip": "iptables", "ip6": "ip6tables"}[b.Family]
	switch b.Code {
	case BlockForwardPolicy:
		if tool != "" && b.Table == "filter" {
			return where + " has policy drop: forwarded container and TUN traffic is dropped; run " + tool + " -P " + b.Chain + " ACCEPT, or accept md+ and mt+ there"
		}
		return where + " has policy drop: forwarded container and TUN traffic is dropped; nft chain " + where + " '{ policy accept; }', or accept md* and mt* there"
	case BlockForwardRule:
		return where + " drops every forwarded packet: delete that rule, or accept md+ and mt+ before it"
	case BlockDocker:
		return where + " and other DOCKER* chains are Docker's: if Docker is gone, delete the jumps to them, then the chains (-F, -X)"
	}
	return where
}
