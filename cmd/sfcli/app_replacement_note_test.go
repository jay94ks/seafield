// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/cluster/control"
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

func TestNoteWaitingService(t *testing.T) {
	file := filepath.Join(t.TempDir(), "compose.yaml")
	doc := "name: shop\nservices:\n  shell:\n    image: docker.io/library/nginx@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n    x-sfc: {node: n1, ready: {http: /, port: 80}}\n  data:\n    image: docker.io/library/nginx@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n    x-sfc: {node: n1, ready: {http: /, port: 80}}\n  server:\n    image: docker.io/library/nginx@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n    x-sfc: {node: n1, ready: {http: /, port: 80}}\n    depends_on:\n      shell: {condition: service_healthy}\n      data: {condition: service_healthy}\n"
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	c := &cli.Context{Err: &errOut}
	task := func(service string) string { return "workload/task/t/shop/" + service + "/node/r1" }
	d := control.AppDiff{
		Replacement: &deployment.ReplacementPlan{Required: true, BlockedCode: "ROLLING_DEPENDENCY_CONFLICT", Blocker: task("data")},
		Changes:     []deployment.Change{{Key: task("shell"), Action: "Replace"}, {Key: task("data"), Action: "Replace"}, {Key: task("server"), Action: "Create"}},
	}
	noteWaitingService(c, file, d)
	want := "note: server (new) waits for data, which this file also changes. Deploy the file with only shell corrected"
	if !strings.HasPrefix(errOut.String(), want) {
		t.Fatal(errOut.String())
	}
	errOut.Reset()
	d.Changes[2].Action = "Keep"
	noteWaitingService(c, file, d)
	if errOut.Len() != 0 {
		t.Fatal("a service that is not new", errOut.String())
	}
}
