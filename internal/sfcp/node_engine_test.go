// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
)

func TestNodeEngineNeedsTheFeatureBothEndsAnnounce(t *testing.T) {
	need := needsOf(NodeEngine, KindRequest)
	if len(need) != 1 {
		t.Fatalf("needs = %v", need)
	}
	f := Frame{Purpose: NodeEngine, Kind: KindRequest, Request: 1, Fields: []Field{{Tag: 1, Required: true, Value: []byte("{}")}, {Tag: 2, Required: true, Value: make([]byte, 32)}}}
	key := Identity{7}
	feature := buildinfo.MustFeatures(buildinfo.MemberNodeEngineV1)
	for _, c := range []struct {
		peer, own buildinfo.Features
		ok        bool
	}{
		{buildinfo.Features{}, feature, false}, // the peer cannot answer: not asked
		{feature, buildinfo.Features{}, false},
		{feature, feature, true},
	} {
		g := &Gate{cluster: [32]byte{1}, challenge: [32]byte{2}, key: key, authenticated: true, own: c.own}
		g.setPeerFeatures(c.peer)
		err := g.Admit(f, Policy{Key: key, Member: true}, false, false)
		if (err == nil) != c.ok {
			t.Fatalf("peer=%v own=%v: %v", c.peer, c.own, err)
		}
	}
}

func TestNodeEngineRefusesANonMember(t *testing.T) {
	feature := buildinfo.MustFeatures(buildinfo.MemberNodeEngineV1)
	f := Frame{Purpose: NodeEngine, Kind: KindRequest, Request: 1, Fields: []Field{{Tag: 1, Required: true, Value: []byte("{}")}, {Tag: 2, Required: true, Value: make([]byte, 32)}}}
	key := Identity{7}
	g := &Gate{cluster: [32]byte{1}, challenge: [32]byte{2}, key: key, authenticated: true, own: feature}
	g.setPeerFeatures(feature)
	if err := g.Admit(f, Policy{Key: key}, false, false); err == nil {
		t.Fatal("a peer that is not a member was admitted")
	}
}
