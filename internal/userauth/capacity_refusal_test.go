// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

// The numbers of a capacity refusal cross the plan boundary beside the symbolic
// code and come out in the error the person reads; a refusal without them is
// the one it always was, and free text never becomes an input code or a
// resource name.
func TestCapacityRefusalCarriesTheNumbers(t *testing.T) {
	mem := deployment.Shortage{Resource: deployment.CapacityMemory, Needed: 256 << 20, Free: 100 << 20}
	code, input, ok, got := cutCapacityRefusal(refuseCapacity("invalid", "NODE_CAPACITY", mem))
	if !ok || code != "invalid" || input != "NODE_CAPACITY" || got != mem {
		t.Fatal("numbers lost", code, input, got)
	}
	if c, in, _, s := cutCapacityRefusal(refuse("invalid", "NODE_CAPACITY")); c != "invalid" || in != "NODE_CAPACITY" || s != (deployment.Shortage{}) {
		t.Fatal("a plain refusal grew numbers", c, in, s)
	}
	for _, bad := range []string{"invalid not symbolic memory 1 2", "invalid NODE_CAPACITY disk 1 2", "invalid NODE_CAPACITY memory x 2"} {
		if _, in, _, s := cutCapacityRefusal(bad); s != (deployment.Shortage{}) || bad[8] == 'N' && in != "NODE_CAPACITY" {
			t.Fatal("free text crossed", bad, in, s)
		}
	}
	for _, s := range []deployment.Shortage{mem, {Resource: deployment.CapacitySwap, Needed: 64 << 20, Free: 16 << 20}, {Resource: deployment.CapacityCPU, Needed: 2e9, Free: 5e8}} {
		reply := appPlanErrorReply(&deployment.InputError{Code: "NODE_CAPACITY", Path: "web", Resource: s.Resource, Needed: s.Needed, Free: s.Free})
		if reply.Resource != s.Resource || reply.Needed != s.Needed || reply.Free != s.Free {
			t.Fatal("the reply lost the numbers", reply)
		}
		var in *deployment.InputError
		if cause := appPlanInputCause(reply); !errors.As(cause, &in) || in.Shortage() != s {
			t.Fatal("the client lost the numbers", cause)
		}
		msg := (&Error{Code: "invalid", Cause: appPlanInputCause(reply)}).Error()
		if !strings.Contains(msg, "NODE_CAPACITY") || !strings.Contains(msg, s.Text()) {
			t.Fatal("the person does not read the sentence:", msg)
		}
	}
}
