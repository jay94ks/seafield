// SPDX-License-Identifier: Apache-2.0

package ingress

import "testing"

// A kept backend stays listed while its own check fails, so it answers again
// when it recovers, and leaves only for a healthy new one.
func TestStandingBackendsStayWhileTheirCheckFails(t *testing.T) {
	old := BackendSpec{ID: "old", Task: "workload/task/a", Generation: 1}
	next := BackendSpec{ID: "new", Task: "workload/task/a", Generation: 2}
	i := &instance{record: instanceRecord{Spec: Spec{Services: []Service{{ID: "web", Backends: []BackendSpec{old}}}}}}
	desired := Spec{Services: []Service{{ID: "web", Backends: []BackendSpec{next}}}}
	got, standing := i.standingBackends(desired, 1)
	if len(standing) != 1 || len(got.Services[0].Backends) != 2 {
		t.Fatal("the old backend is dropped while nothing new is healthy", got.Services[0].Backends)
	}
	old.Suspended = true
	i.record.Spec.Services[0].Backends = []BackendSpec{old}
	if _, standing := i.standingBackends(desired, 1); len(standing) != 0 {
		t.Fatal("a suspended backend is kept")
	}
}
