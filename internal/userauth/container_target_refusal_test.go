// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func TestContainerTargetRefusalNamesWhyNothingRuns(t *testing.T) {
	sel := containerops.Selection{Standalone: "builder"}
	r := containerTargetRefusal(containerops.ErrNotRunning, "build", sel)
	if r == nil || r.Code != api.RefuseNotRunning || !r.Valid() || r.Target.Kind != "standalone" || r.Target.Name != "builder" {
		t.Fatal(r)
	}
	r = containerTargetRefusal(containerops.ErrNoContainer, "build", containerops.Selection{App: "web", Service: "api"})
	if r == nil || r.Code != api.RefuseNotFound || r.Target.Kind != "app" || r.Target.Name != "web" {
		t.Fatal(r)
	}
	missing := containerTargetRefusal(containerops.ErrNoService, "build", containerops.Selection{App: "web", Service: "nosuch"})
	if missing == nil || missing.Code != api.RefuseNotFound || !missing.Valid() || strings.Contains(missing.Reason, "yet") || missing.Reason == r.Reason {
		t.Fatal("a service the app does not define reads as not placed yet", missing)
	}
	for _, err := range []error{nil, containerops.ErrTarget, access.ErrDenied, errors.New("other")} {
		if r := containerTargetRefusal(err, "build", sel); r != nil {
			t.Fatal(err, r)
		}
	}
	e := &Error{Code: "unavailable", Refusal: containerTargetRefusal(containerops.ErrNotRunning, "build", sel)}
	if !strings.Contains(e.Error(), "NOT_RUNNING") || !strings.Contains(e.Error(), "standalone builder") {
		t.Fatal(e.Error())
	}
}

func TestContainerSessionReplyCarriesARefusalOnlyWhenRefusing(t *testing.T) {
	why := containerTargetRefusal(containerops.ErrNotRunning, "build", containerops.Selection{Standalone: "builder"})
	if !(ContainerSessionReply{Schema: 1, Code: "unavailable", Refusal: why}).valid() {
		t.Fatal("refusal on unavailable")
	}
	if (ContainerSessionReply{Schema: 1, Code: "ok", Supported: true, Refusal: why}).valid() {
		t.Fatal("refusal on ok")
	}
	if (ContainerSessionReply{Schema: 1, Code: "denied", Refusal: &api.Refusal{Code: "bad code"}}).valid() {
		t.Fatal("malformed refusal")
	}
}

// An open whose container's server left is explained, on a denied reply,
// and shows in sfcli's error line.
func TestContainerOwnerRefusal(t *testing.T) {
	why := containerOwnerRefusal("build", "jay3")
	if !(ContainerSessionReply{Schema: 1, Code: "denied", Refusal: why}).valid() {
		t.Fatal("refusal on denied")
	}
	e := &Error{Code: "denied", Refusal: why}
	if !strings.Contains(e.Error(), "NOT_RUNNING") || !strings.Contains(e.Error(), "build node jay3") {
		t.Fatal(e.Error())
	}
}

// A restart that could not be planned says which check refused it.
func TestTaskControlRefusalNamesTheCheck(t *testing.T) {
	sel := containerops.Selection{App: "x8app", Service: "w4"}
	cases := []struct {
		err  error
		code string
		wait bool
	}{
		{&control.TaskControlRefusal{Check: control.TaskControlBusy, Reason: "an earlier restart has not finished", Operation: "op-1"}, control.TaskControlBusy, true},
		{&control.TaskControlRefusal{Check: control.TaskControlNotObserved, Reason: "not reported"}, control.TaskControlNotObserved, false},
		{containerops.ErrNoContainer, api.RefuseNotFound, false},
		{errors.New("book unreadable"), api.RefuseTaskControl, false},
	}
	for _, c := range cases {
		ctx, why := withRefusals(context.Background())
		taskControlRefusal(ctx, c.err, "t", sel, "restart-task", "alice")
		if why.r == nil || why.r.Code != c.code || !why.r.Valid() || (why.r.Wait != nil) != c.wait {
			t.Fatal(c.err, why.r)
		}
		e := &Error{Code: "unavailable", Refusal: why.r}
		if !strings.Contains(e.Error(), c.code) {
			t.Fatal(e.Error())
		}
	}
}
