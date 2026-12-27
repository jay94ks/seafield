// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/tests/enginefake"
)

type plannedSteps []deployment.Step

func (p plannedSteps) Steps() []deployment.Step { return p }
func (plannedSteps) Stage(string) (deployment.StageRecord, bool) {
	return deployment.StageRecord{}, false
}
func (plannedSteps) TaskImageFor(string, string) (deployment.TaskImage, string, string) {
	return deployment.TaskImage{}, "", "not a tag test"
}

// The fetch-images step pulls only what the engine lacks, and fails, naming
// the image, when a pull is refused.
func TestFetchNodeImages(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	self, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tr, err := sfcp.NewTransport(self, [32]byte{4}, func(sfcp.Identity) (sfcp.Peer, bool) { return sfcp.Peer{}, false })
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil || tr.AllowEnginePeer(exe) != nil {
		t.Fatal("allow test engine", err)
	}
	r := &Runtime{Mesh: tr, ctx: ctx, owner: "node-a", moduleWake: make(chan struct{}, 1), engineImages: engine.NewImageTickets()}
	table, err := engine.NewOpsTable(r.engineImageEntries()...)
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(t.TempDir(), "sfcd.sock")
	if err = r.listenEngine(socket, table); err != nil {
		t.Fatal(err)
	}
	fake, err := enginefake.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()
	fake.ConnectSFCD(socket)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, ok := tr.Engine(); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no engine session")
		}
	}
	c, err := engine.Open(ctx, fake.Endpoint(), "node-a")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Images, c.Anonymous = r.engineImages, fake.Source
	r.docker = c

	ref := func(name, d string) string { return "docker.io/library/" + name + "@sha256:" + strings.Repeat(d, 64) }
	present, missing, refused := ref("present", "a"), ref("missing", "b"), ref("refused", "c")
	var cfg dockerspec.DockerOCIImage
	cfg.OS, cfg.Architecture = "linux", "amd64"
	fake.AddImage(cfg, present)
	fake.Publish(cfg, missing)
	task := func(node, image string) deployment.Step {
		goal, _ := json.Marshal(deployment.ComposeService{Image: image})
		return deployment.Step{Key: "workload/task/shop/web/" + node + image, Kind: "task", Node: node, Goal: goal}
	}
	fetch := func(images ...string) error {
		steps := plannedSteps{task("node-b", refused)} // another node's Task
		for _, image := range images {
			steps = append(steps, task("node-a", image))
		}
		return r.fetchNodeImages(ctx, control.Apps{}, control.AppView{}, steps, deployment.Step{Node: "node-a"})
	}

	if err = fetch(present); err != nil || len(fake.Pulls()) != 0 {
		t.Fatal("an image the engine holds", err, fake.Pulls())
	}
	if err = fetch(present, missing); err != nil || len(fake.Pulls()) != 1 {
		t.Fatal("one image is missing", err, fake.Pulls())
	}
	if err = fetch(refused); err == nil || !strings.Contains(err.Error(), refused) || len(fake.Pulls()) != 1 {
		t.Fatal("a refused pull", err, fake.Pulls())
	}
}
