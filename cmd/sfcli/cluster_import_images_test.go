// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

type imageSender struct {
	adoptSender
	missing     string
	unreachable string
	asked       []api.AdoptCheckQuery
}

func (s *imageSender) Images(_ context.Context, q api.AdoptCheckQuery) ([]api.ImageHeld, error) {
	s.asked = append(s.asked, q)
	if q.Node == s.unreachable {
		return nil, context.DeadlineExceeded
	}
	var out []api.ImageHeld
	for _, w := range q.Images {
		out = append(out, api.ImageHeld{Present: w.Ref != s.missing, ID: "sha256:1"})
	}
	return out, nil
}

// Each node is asked once for every image of the running apps it will start;
// a missing one is named with its node and app, and fails the check.
func TestImportDryRunChecksImages(t *testing.T) {
	db := "docker.io/library/mysql@sha256:" + strings.Repeat("a", 64)
	front := "docker.io/library/nginx@sha256:" + strings.Repeat("b", 64)
	app := func(name string, down bool, document string) exportbundle.Item {
		data, _ := json.Marshal(control.AppAdoptionData{Tenant: "shop", App: name, Down: down, Document: document, DefaultNode: "jay1", Images: []deployment.AdoptedImage{{Task: "front", Ref: "docker.io/library/nginx:1", Digest: front}}})
		return exportbundle.Item{Kind: "apps", OldID: "shop/" + name, Data: data}
	}
	b := exportbundle.Bundle{Items: []exportbundle.Item{
		app("web", false, "services:\n  db: {image: \""+db+"\", x-sfc: {node: jay2}}\n  front: {image: \"docker.io/library/nginx:1\"}\n"),
		app("off", true, "services:\n  x: {image: \"docker.io/library/gone:1\"}\n"),
	}}
	send := &imageSender{}
	var out bytes.Buffer
	if err := (importTarget{send: send}).ImageQuestions(context.Background(), &out, b); err != nil {
		t.Fatal(err, out.String())
	}
	if len(send.asked) != 2 || send.asked[0].Node != "jay1" || send.asked[1].Node != "jay2" || send.asked[0].Images[0] != (api.ImageWanted{Ref: front}) || !strings.Contains(out.String(), "images checked on jay1: 1 of 1") || strings.Contains(out.String(), "gone") {
		t.Fatal(send.asked, out.String())
	}
	if !strings.HasSuffix(out.String(), "\nimage check: OK\n") {
		t.Fatal(out.String())
	}
	// A node that cannot be asked does not stop the others.
	silent := &imageSender{unreachable: "jay1"}
	out.Reset()
	if err := (importTarget{send: silent}).ImageQuestions(context.Background(), &out, b); err == nil || len(silent.asked) != 2 ||
		!strings.HasSuffix(out.String(), "image check: FAILED (0 missing, 0 unreadable, 1 nodes not asked, 0 tasks without digest)\n") {
		t.Fatal(err, out.String())
	}
	send = &imageSender{missing: db}
	out.Reset()
	err := (importTarget{send: send}).ImageQuestions(context.Background(), &out, b)
	if err == nil || !strings.Contains(out.String(), "MISSING image on jay2: "+db+" (app shop/web)") {
		t.Fatal(err, out.String())
	}
}

// A service on several nodes is asked about on each; an app that cannot be
// read fails the check after the others are asked about.
func TestImportDryRunImagePlacementAndUnreadableApp(t *testing.T) {
	app := func(name, document string) exportbundle.Item {
		data, _ := json.Marshal(control.AppAdoptionData{Tenant: "shop", App: name, Document: document})
		return exportbundle.Item{Kind: "apps", OldID: "shop/" + name, Data: data}
	}
	b := exportbundle.Bundle{Items: []exportbundle.Item{
		app("broken", "nonsense"),
		app("web", "services:\n  front: {image: nginx, x-sfc: {nodes: [jay1, jay2], per_node: 2}}\n"),
	}}
	send := &imageSender{}
	var out bytes.Buffer
	err := (importTarget{send: send}).ImageQuestions(context.Background(), &out, b)
	if err == nil || !strings.Contains(out.String(), "UNREADABLE app shop/broken") {
		t.Fatal(err, out.String())
	}
	want := api.ImageWanted{Ref: "docker.io/library/nginx:latest", Task: "shop/web/front"}
	if len(send.asked) != 2 || send.asked[0].Node != "jay1" || send.asked[1].Node != "jay2" || len(send.asked[1].Images) != 1 || send.asked[1].Images[0] != want {
		t.Fatal(send.asked, out.String())
	}
}
