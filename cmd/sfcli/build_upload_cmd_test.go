// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// A send that stops before its version is published is finished by
// 'sfcli op resume' with the same ID and file.
func TestContextUploadResumesAfterACutBeforePublish(t *testing.T) {
	n := newGroup9Node(t)
	path := n.file("my context.zip", "zip")
	var sends []string
	var published []change
	cut := true
	g := &globals{session: n.s}
	g.zip = &zipSteps{
		context: func(tenant, name string) (*control.ImageBuildContextView, error) {
			v := &control.ImageBuildContextView{}
			v.Spec.Tenant, v.Spec.ID = tenant, name
			return v, nil
		},
		send: func(id, file string) (change, error) {
			sends = append(sends, id+" "+file)
			if cut {
				return change{}, errors.New("connection cut")
			}
			return change{Action: "publish-build-zip"}, nil
		},
		publish: func(ch change) error {
			published = append(published, ch)
			g.settle(ch.ID, cli.Done, "applied")
			return nil
		},
	}
	run := func(args ...string) (int, string) {
		t.Helper()
		var out, why bytes.Buffer
		code := cli.Execute(newRoot(g), append([]string{"-y", "--tenant", "shop"}, args...), cli.Env{Context: context.Background(), In: strings.NewReader(""), Out: &out, Err: &why})
		return code, out.String() + why.String()
	}
	web := &control.ImageBuildContextView{}
	web.Spec.ID = "web"
	// The command reads the context from the server before uploading, so the
	// first run is its upload step.
	err := g.uploadZIP(&cli.Context{Ctx: context.Background(), Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}, n.s, "shop", web, path, "cut-one", false)
	if err == nil || !strings.Contains(err.Error(), "op resume cut-one") {
		t.Fatal("the cut upload", err)
	}
	if st := n.opState("cut-one").State; st != cli.Accepted || len(published) != 0 {
		t.Fatal("after the cut", st, len(published))
	}
	if code, text := run("op", "show", "cut-one"); !strings.Contains(text, "not published") {
		t.Fatal("show", code, text)
	}
	cut = false
	if code, text := run("op", "resume", "cut-one"); code != 0 {
		t.Fatal("resume", code, text)
	}
	if len(sends) != 2 || sends[1] != "cut-one "+path {
		t.Fatal("sends", sends)
	}
	if len(published) != 1 || published[0].ID != "cut-one" || published[0].Kind != "build-upload" {
		t.Fatal("published", published)
	}
	if st := n.opState("cut-one").State; st != cli.Done {
		t.Fatal("after resume", st)
	}
}
