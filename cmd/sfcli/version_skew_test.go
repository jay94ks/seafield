// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/deployment"
)

// A feature this build cannot know (a higher version of a known set stands for
// "a newer cluster"): the client is older.
func newerThanThisBuild(t *testing.T) buildinfo.Features {
	t.Helper()
	list := buildinfo.Own.List()
	if len(list) == 0 {
		t.Fatal("this build has no features")
	}
	last := list[len(list)-1]
	last.Version += 40
	f, ok := buildinfo.NewFeatures(append(list[:len(list):len(list)], last)...)
	if !ok {
		t.Fatal("cannot build the newer feature set")
	}
	return f
}

func TestSkewNamesAnOlderClient(t *testing.T) {
	_, plan := deployment.DecodeBlueprint([]byte("{}"))
	err := skewFrom("0.1.0", "0.1.2.28", newerThanThisBuild(t), plan)
	if err == nil || !strings.Contains(err.Error(), "this sfcli (0.1.0) is older than the cluster's sfcd (0.1.2.28)") || !strings.Contains(err.Error(), "update sfcli") {
		t.Fatal("older client not named", err)
	}
	if !errors.Is(err, deployment.ErrInputs) {
		t.Fatal("the original refusal was lost", err)
	}
	if reason, ok := deployment.InputsRefusalCode(err); !ok || reason != "INPUTS_DECODE_HEADER" {
		t.Fatal("the refusal's reason was lost", reason)
	}
}

func TestSkewLeavesARefusalAboutTheInputAlone(t *testing.T) {
	// The node announces nothing this build lacks: the plan itself is wrong.
	err := skewFrom("0.1.2.28", "0.1.2.28", buildinfo.Own, deployment.ErrInputs)
	if err != deployment.ErrInputs {
		t.Fatal("a same-build refusal was relabelled as client skew", err)
	}
}
