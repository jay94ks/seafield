// SPDX-License-Identifier: Apache-2.0

package state

import "testing"

// A user's ingress tree change may carry a root read before another
// write to the store; the reducer checks its own record. A root from the
// future and node reports keep the exact root CAS.
func TestIngressTreeUserOperationRootCAS(t *testing.T) {
	user := Command{Kind: Module, Key: "control/ingress-tree", Actor: "user/alice"}
	if !ingressTreeUserOperation(user) {
		t.Fatal("user ingress tree change")
	}
	for _, c := range []Command{
		{Kind: Module, Key: "control/apps", Actor: "user/alice"},
		{Kind: Module, Key: "control/ingress-tree", Actor: "node/abc"},
		{Kind: ModuleReport, Key: "control/ingress-tree", Actor: "node/abc"},
	} {
		if ingressTreeUserOperation(c) {
			t.Fatal("not a user ingress tree change", c)
		}
	}
	s, err := New("admin")
	if err != nil {
		t.Fatal(err)
	}
	reduce := func(State, Command) (map[string][]byte, Code) {
		return map[string][]byte{"control/ingress-tree": []byte("next")}, Applied
	}
	s.putObject("control/ingress-tree", Object{Revision: 5, Generation: 1, Value: "root", Present: true})
	for _, tc := range []struct {
		expected uint64
		want     Code
	}{{3, Applied}, {5, Applied}, {6, ConditionFailed}} {
		c := user
		c.Expected = tc.expected
		candidate := clone(s)
		candidate.index = s.index + 1
		if _, r := applyModule(s, candidate, candidate.index, c, nil, reduce, nil); r.Code != tc.want {
			t.Fatal(tc.expected, r.Code)
		}
	}
}

// A node's ingress-applied report writes only its own row, so it carries no
// root; user changes and other books keep their rules.
func TestIngressAppliedReportHasNoRootCAS(t *testing.T) {
	if !ingressAppliedReport(Command{Kind: ModuleReport, Key: "control/ingress-applied", Actor: "node/abc"}) {
		t.Fatal("node report")
	}
	for _, c := range []Command{
		{Kind: Module, Key: "control/ingress-applied", Actor: "user/alice"},
		{Kind: ModuleReport, Key: "control/ingress-tree", Actor: "node/abc"},
		{Kind: ModuleReport, Key: "control/apps", Actor: "node/abc"},
	} {
		if ingressAppliedReport(c) {
			t.Fatal("not an ingress-applied report", c)
		}
	}
}
