// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/imagebuild"
)

func TestBuildJobStateSaysWhy(t *testing.T) {
	_, line := buildJobState(control.ImageBuildJobView{ID: "b", Node: "jay4", Phase: "queued", Waiting: "WAITING_FOR_BUDGET"})
	if !strings.Contains(line, "queued: waiting for quota") || !strings.Contains(line, "jay4") {
		t.Fatal(line)
	}
	_, line = buildJobState(control.ImageBuildJobView{ID: "b", Phase: "failed", Result: &imagebuild.JobResult{Code: "SOURCE_FETCH", Reason: "docker.io: dial tcp: i/o timeout"}})
	if line != "failed: SOURCE_FETCH (docker.io: dial tcp: i/o timeout)" {
		t.Fatal(line)
	}
}
