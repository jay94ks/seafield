// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/deployment"
)

func TestNoteReplacement(t *testing.T) {
	var errOut bytes.Buffer
	c := &cli.Context{Err: &errOut}
	noteReplacement(c, nil, false)
	noteReplacement(c, &deployment.ReplacementPlan{}, false)
	if errOut.Len() != 0 {
		t.Fatal("no replacement printed a note", errOut.String())
	}
	noteReplacement(c, &deployment.ReplacementPlan{Required: true, BlockedCode: "ROLLING_DEPENDENCY_CONFLICT", Blocker: "workload/task/hsim/hsim-compute/worker-jay2"}, false)
	got := errOut.String()
	if !strings.Contains(got, "cannot be rolled one node at a time") || !strings.Contains(got, "ROLLING_DEPENDENCY_CONFLICT") || !strings.Contains(got, "worker-jay2") || !strings.Contains(got, "refuses it") {
		t.Fatal(got)
	}
	errOut.Reset()
	noteReplacement(c, &deployment.ReplacementPlan{Required: true, Waves: []deployment.ReplacementWave{{Node: "jay1"}, {Node: "jay2"}}}, true)
	if got := errOut.String(); !strings.Contains(got, "2 waves: jay1, jay2") || !strings.Contains(got, "planned as a rolling update") {
		t.Fatal(got)
	}
	errOut.Reset()
	noteReplacement(c, &deployment.ReplacementPlan{Required: true, All: true, Waves: []deployment.ReplacementWave{{Tasks: []string{"db", "web"}}}}, true)
	if got := errOut.String(); !strings.Contains(got, "db, web stop together") || !strings.Contains(got, "503") {
		t.Fatal(got)
	}
	errOut.Reset()
	noteReplacement(c, &deployment.ReplacementPlan{Required: true, BlockedCode: "ROLLING_DEPENDENCY_CONFLICT"}, false)
	if got := errOut.String(); !strings.Contains(got, "app deploy --replace-all") {
		t.Fatal(got)
	}
}

func TestReplaceAllFlagRules(t *testing.T) {
	for _, m := range [][]string{{"up", "--operation", "x", "-f", "f.yaml"}, {"plan", "-f", "f.yaml"}, {"diff", "-f", "f.yaml"}} {
		o, err := parseComposeDefaults(append(m, "--replace-all"), io.Discard, cliprofile.Selection{})
		if err != nil || !o.replaceAll {
			t.Fatal(m[0], err)
		}
	}
	if o, err := parseComposeDefaults([]string{"diff"}, io.Discard, cliprofile.Selection{}); err != nil || o.replaceAll {
		t.Fatal("replace-all is off unless asked", err)
	}
	if _, err := parseComposeDefaults([]string{"down", "--replace-all"}, io.Discard, cliprofile.Selection{}); err == nil {
		t.Fatal("down takes no --replace-all")
	}
	if _, err := parseComposeDefaults([]string{"up", "--operation", "x", "--replace-all", "--plan", "p"}, io.Discard, cliprofile.Selection{}); err == nil {
		t.Fatal("a saved plan was frozen without it")
	}
}
