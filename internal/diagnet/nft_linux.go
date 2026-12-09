// SPDX-License-Identifier: Apache-2.0

package diagnet

import (
	"encoding/hex"
	"fmt"
	"os"
	"reflect"
	"strings"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
)

// Nft reads every table of this namespace. Grep keeps only rules with an
// expression containing it (case-insensitive) and drops chains and tables
// left empty; "" keeps everything. Table limits the tables by name.
func Nft(table, grep string) ([]NftTable, error) {
	c := &nftables.Conn{}
	tables, err := c.ListTables()
	if err != nil {
		return nil, err
	}
	chains, err := c.ListChains()
	if err != nil {
		return nil, err
	}
	greps := grepForms(grep)
	out := []NftTable{}
	for _, t := range tables {
		if table != "" && t.Name != table {
			continue
		}
		nt := NftTable{Family: familyOf(t.Family), Name: t.Name, Chains: []NftChain{}}
		if sets, err := c.GetSets(t); err == nil {
			for _, s := range sets {
				nt.Sets = append(nt.Sets, s.Name)
			}
		}
		for _, ch := range chains {
			if ch.Table == nil || ch.Table.Name != t.Name || ch.Table.Family != t.Family {
				continue
			}
			nc := NftChain{Name: ch.Name, Type: string(ch.Type), Rules: []NftRule{}}
			if ch.Hooknum != nil {
				nc.Hook = hookName(t.Family, uint32(*ch.Hooknum))
			}
			if ch.Priority != nil {
				nc.Priority = fmt.Sprint(*ch.Priority)
			}
			if ch.Policy != nil {
				nc.Policy = map[nftables.ChainPolicy]string{nftables.ChainPolicyAccept: "accept", nftables.ChainPolicyDrop: "drop"}[*ch.Policy]
			}
			rules, err := c.GetRules(t, ch)
			if err != nil {
				return nil, err
			}
			for _, r := range rules {
				nr := NftRule{Handle: r.Handle}
				hit := len(greps) == 0
				for _, e := range r.Exprs {
					s := exprText(e)
					for _, g := range greps {
						hit = hit || strings.Contains(strings.ToLower(s), g)
					}
					nr.Exprs = append(nr.Exprs, s)
				}
				if hit {
					nc.Rules = append(nc.Rules, nr)
				}
			}
			if len(greps) == 0 || len(nc.Rules) > 0 {
				nt.Chains = append(nt.Chains, nc)
			}
		}
		if len(greps) == 0 || len(nt.Chains) > 0 {
			out = append(out, nt)
		}
	}
	return out, nil
}

func familyOf(f nftables.TableFamily) string {
	switch f {
	case nftables.TableFamilyINet:
		return "inet"
	case nftables.TableFamilyIPv4:
		return "ip"
	case nftables.TableFamilyIPv6:
		return "ip6"
	case nftables.TableFamilyARP:
		return "arp"
	case nftables.TableFamilyBridge:
		return "bridge"
	case nftables.TableFamilyNetdev:
		return "netdev"
	}
	return fmt.Sprintf("family-%d", f)
}

// exprText is an expression as "type Field=value ...": exported fields
// that are set, byte strings in hex, and verdicts by name.
func exprText(e expr.Any) string {
	if m, ok := e.(*expr.Meta); ok {
		s := "meta " + metaKey(m.Key)
		if m.SourceRegister {
			s += " set"
		}
		return fmt.Sprintf("%s Register=%d", s, m.Register)
	}
	if v, ok := e.(*expr.Verdict); ok {
		s := map[expr.VerdictKind]string{expr.VerdictAccept: "accept", expr.VerdictDrop: "drop", expr.VerdictReturn: "return", expr.VerdictJump: "jump", expr.VerdictGoto: "goto", expr.VerdictContinue: "continue", expr.VerdictBreak: "break"}[v.Kind]
		if s == "" {
			s = fmt.Sprint(v.Kind)
		}
		if v.Chain != "" {
			s += " " + v.Chain
		}
		return "verdict " + s
	}
	rv := reflect.ValueOf(e)
	if rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	parts := []string{strings.ToLower(rv.Type().Name())}
	if rv.Kind() == reflect.Struct {
		for i := 0; i < rv.NumField(); i++ {
			f, v := rv.Type().Field(i), rv.Field(i)
			if !f.IsExported() || v.IsZero() {
				continue
			}
			parts = append(parts, f.Name+"="+valueText(v))
		}
	}
	return strings.Join(parts, " ")
}

func valueText(v reflect.Value) string {
	if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
		return "0x" + hex.EncodeToString(v.Bytes())
	}
	if v.Kind() == reflect.Pointer && !v.IsNil() {
		return valueText(v.Elem())
	}
	return fmt.Sprint(v.Interface())
}

// grepForms is grep in lower case and, for a 32-bit hex value such as a
// mark (0x5fc0e9e5), also its bytes as the kernel compares them in host
// (little-endian) order.
func grepForms(grep string) []string {
	g := strings.ToLower(strings.TrimSpace(grep))
	if g == "" {
		return nil
	}
	out := []string{g}
	h := strings.TrimPrefix(g, "0x")
	if b, err := hex.DecodeString(h); err == nil && len(b) == 4 {
		out = append(out, "0x"+hex.EncodeToString([]byte{b[3], b[2], b[1], b[0]}))
	}
	return out
}

func hookName(f nftables.TableFamily, h uint32) string {
	if f == nftables.TableFamilyNetdev {
		return map[uint32]string{0: "ingress", 1: "egress"}[h]
	}
	if n, ok := map[uint32]string{0: "prerouting", 1: "input", 2: "forward", 3: "output", 4: "postrouting"}[h]; ok {
		return n
	}
	return fmt.Sprint(h)
}

func metaKey(k expr.MetaKey) string {
	names := map[expr.MetaKey]string{expr.MetaKeyLEN: "length", expr.MetaKeyPROTOCOL: "protocol", expr.MetaKeyPRIORITY: "priority", expr.MetaKeyMARK: "mark", expr.MetaKeyIIF: "iif", expr.MetaKeyOIF: "oif", expr.MetaKeyIIFNAME: "iifname", expr.MetaKeyOIFNAME: "oifname", expr.MetaKeyIIFTYPE: "iiftype", expr.MetaKeyOIFTYPE: "oiftype", expr.MetaKeySKUID: "skuid", expr.MetaKeySKGID: "skgid", expr.MetaKeyNFTRACE: "nftrace", expr.MetaKeyRTCLASSID: "rtclassid", expr.MetaKeyNFPROTO: "nfproto", expr.MetaKeyL4PROTO: "l4proto", expr.MetaKeyCGROUP: "cgroup"}
	if n, ok := names[k]; ok {
		return n
	}
	return fmt.Sprintf("key-%d", k)
}

// LegacyIptables says iptables-legacy (x_tables) tables are loaded in this
// namespace; nftables cannot show their rules.
func LegacyIptables() bool {
	for _, f := range []string{"/proc/net/ip_tables_names", "/proc/net/ip6_tables_names"} {
		if b, err := os.ReadFile(f); err == nil && len(strings.TrimSpace(string(b))) > 0 {
			return true
		}
	}
	return false
}
