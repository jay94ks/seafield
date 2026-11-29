// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"strconv"
	"strings"
)

// Kind is a Routable implementation name `module/kind:vN`. Tag 0 means no
// tag was written: the record follows the module/kind's latest, resolved by
// the writer into the record's Resolved tag (never by Compile).
type Kind struct {
	Module, Name string
	Tag          uint16
}

// ParseKind reads `module/kind` or `module/kind:vN`. module and kind are
// lower-case letters, digits and '-'; the tag is `v` and a positive integer
// (no X10 postfix: a postfixed feature never reaches Raft).
func ParseKind(s string) (Kind, bool) {
	name, tag, tagged := strings.Cut(s, ":")
	module, kind, ok := strings.Cut(name, "/")
	if !ok || !kindWord(module) || !kindWord(kind) {
		return Kind{}, false
	}
	k := Kind{Module: module, Name: kind}
	if tagged {
		n, ok := strings.CutPrefix(tag, "v")
		v, err := strconv.ParseUint(n, 10, 16)
		if !ok || err != nil || v == 0 || strconv.FormatUint(v, 10) != n {
			return Kind{}, false
		}
		k.Tag = uint16(v)
	}
	return k, true
}

func kindWord(s string) bool {
	if s == "" || len(s) > 32 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for _, c := range s {
		if c != '-' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// Family is `module/kind` without its tag.
func (k Kind) Family() string { return k.Module + "/" + k.Name }

// Exact reports whether a tag was written.
func (k Kind) Exact() bool { return k.Tag != 0 }

// With is k at tag v.
func (k Kind) With(v uint16) Kind { k.Tag = v; return k }

func (k Kind) String() string {
	if k.Tag == 0 {
		return k.Family()
	}
	return k.Family() + ":v" + strconv.FormatUint(uint64(k.Tag), 10)
}

// Feature is the X10 feature name of a tagged kind: group `ingress`, one
// set per module/kind, version = tag (`registry/forward:v1` is
// `ingress-registry-forward-v1`).
func (k Kind) Feature() string {
	return "ingress-" + k.Module + "-" + k.Name + "-v" + strconv.FormatUint(uint64(k.Tag), 10)
}

// The 0.1.0 kinds are the baseline: no feature names them (X10).
var (
	KindHost     = Kind{Module: "ingress", Name: "host", Tag: 1}
	KindPath     = Kind{Module: "ingress", Name: "path", Tag: 1}
	KindRegistry = Kind{Module: "registry", Name: "forward", Tag: 1}
	KindACME     = Kind{Module: "acme", Name: "challenge", Tag: 1}
)

// Baseline reports whether k is one of the 0.1.0 kinds.
func Baseline(k Kind) bool {
	switch k {
	case KindHost, KindPath, KindRegistry, KindACME:
		return true
	}
	return false
}
