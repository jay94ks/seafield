// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/tests/enginefake"
	"github.com/jay94ks/seafield/tests/enginefixture"
)

// engine.Client.UpdateRunning over a real engine session, answered by the
// fake engine as sfed answers purpose 41: inspect shows the new
// healthcheck and log limits, the container is the same one, and what the
// engine cannot change in place is refused with nothing changed.
func TestEngineUpdateRunning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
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
	table, err := engine.NewOpsTable()
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{Mesh: tr, ctx: ctx, owner: "node-a", moduleWake: make(chan struct{}, 1)}
	socket := filepath.Join(t.TempDir(), "sfcd.sock")
	if err = r.listenEngine(socket, table); err != nil {
		t.Fatal(err)
	}
	fake, err := enginefake.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()
	fake.AddImage(dockerspec.DockerOCIImage{}, "registry.test/x:1")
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
	c.Session, c.BootID = tr.Engine, "boot-test"

	mk := func(name, driver string) string {
		t.Helper()
		created, err := c.API.ContainerCreate(ctx, client.ContainerCreateOptions{Name: name, Config: &container.Config{Image: "registry.test/x:1", Healthcheck: &container.HealthConfig{Test: []string{"CMD", "true"}, Interval: time.Second}}, HostConfig: &container.HostConfig{LogConfig: container.LogConfig{Type: driver, Config: map[string]string{"max-size": "10m", "max-file": "3", "compress": "true"}}}})
		if err != nil {
			t.Fatal(err)
		}
		if err = c.ContainerStart(ctx, created.ID); err != nil {
			t.Fatal(err)
		}
		return created.ID
	}
	id := mk("app", "local")
	health := &container.HealthConfig{Test: []string{"CMD-SHELL", "curl -f localhost"}, Interval: 5 * time.Second, Timeout: 2 * time.Second, Retries: 4}
	got, err := c.UpdateRunning(ctx, id, engine.RunningUpdate{Healthcheck: health, LogOpts: map[string]string{"max-size": "50m", "max-file": "5"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Healthcheck == nil || got.Healthcheck.Retries != 4 || got.LogConfig.Config["max-size"] != "50m" || got.LogConfig.Config["compress"] != "true" {
		t.Fatal(got)
	}
	in, err := c.ContainerInspect(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	h, lc := in.Container.Config.Healthcheck, in.Container.HostConfig.LogConfig
	if in.Container.ID != id || !in.Container.State.Running || h == nil || h.Test[1] != "curl -f localhost" || h.Interval != 5*time.Second || lc.Config["max-file"] != "5" || lc.Config["max-size"] != "50m" {
		t.Fatal(in.Container.Config.Healthcheck, lc)
	}
	if _, err = c.UpdateRunning(ctx, id, engine.RunningUpdate{Healthcheck: &container.HealthConfig{Test: []string{"NONE"}}}); err != nil {
		t.Fatal(err)
	}
	if in, _ = c.ContainerInspect(ctx, id); in.Container.State.Health != nil {
		t.Fatal("NONE turns checks off", in.Container.State.Health)
	}

	other := mk("other", "seafield-queue")
	if _, err = c.UpdateRunning(ctx, other, engine.RunningUpdate{LogOpts: map[string]string{"max-file": "2"}}); !errors.Is(err, engine.ErrRunningUpdateRefused) {
		t.Fatal("another driver needs a new container", err)
	}
	if _, err = c.UpdateRunning(ctx, "nope", engine.RunningUpdate{LogOpts: map[string]string{"max-file": "2"}}); !errors.Is(err, engine.ErrRunningUpdateRefused) {
		t.Fatal(err)
	}
	for _, bad := range []engine.RunningUpdate{{}, {LogOpts: map[string]string{"compress": "false"}}, {Healthcheck: &container.HealthConfig{}}} {
		if _, err = c.UpdateRunning(ctx, id, bad); err == nil || errors.Is(err, engine.ErrRunningUpdateRefused) {
			t.Fatal("checked before it is sent", bad, err)
		}
	}
	if _, err = (&engine.Client{}).UpdateRunning(ctx, id, engine.RunningUpdate{LogOpts: map[string]string{"max-file": "2"}}); !errors.Is(err, engine.ErrRunningUpdateUnsupported) {
		t.Fatal(err)
	}
}

// The same on the real Seafield engine: a running container's healthcheck
// and json-file rotation limits change in place. The new check runs (a
// failing one turns the container unhealthy), inspect shows the new
// values, and the container is the same one, still running.
func TestRealBoundarySfedUpdateRunning(t *testing.T) {
	owner, backend, sfed := os.Getenv("SFC_DOCKER_TEST_OWNER"), os.Getenv("SFC_DOCKER_TEST_BACKEND"), os.Getenv("SFC_SFED_TEST_BINARY")
	if owner == "" || backend == "" || sfed == "" || os.Geteuid() != 0 {
		t.Skip("requires root, SFC_SFED_TEST_BINARY, a prebuilt backend and an owner")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	_, mesh := startSfedMesh(t, sfed, owner)
	f := enginefixture.OpenPrepared(t, ctx, owner, owner, []string{`USER 10001:10001`}, backend)
	c := f.Client
	c.Session, c.BootID = mesh.Engine, "boot-test"
	created, err := c.API.ContainerCreate(ctx, client.ContainerCreateOptions{Name: owner + "-update", Config: &container.Config{Image: f.Image, Labels: map[string]string{"org.sfc.owner": owner}, Healthcheck: &container.HealthConfig{Test: []string{"CMD", "/backend", "--probe"}, Interval: 200 * time.Millisecond, Timeout: time.Second, Retries: 1}}, HostConfig: &container.HostConfig{NetworkMode: "none", SecurityOpt: []string{"no-new-privileges"}, LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "1k", "max-file": "3"}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = c.API.ContainerRemove(context.Background(), created.ID, client.ContainerRemoveOptions{Force: true})
	})
	if err = c.ContainerStart(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	health := func(want container.HealthStatus) container.InspectResponse {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			in, err := c.ContainerInspect(ctx, created.ID)
			if err == nil && in.Container.State.Health != nil && in.Container.State.Health.Status == want {
				return in.Container
			}
			if time.Now().After(deadline) {
				t.Fatal("health never became", want, err, in.Container.State.Health)
			}
		}
	}
	before := health(container.Healthy)
	got, err := c.UpdateRunning(ctx, created.ID, engine.RunningUpdate{Healthcheck: &container.HealthConfig{Test: []string{"CMD", "/backend", "--exit-code", "1"}, Interval: 200 * time.Millisecond, Timeout: time.Second, Retries: 2}, LogOpts: map[string]string{"max-size": "2k", "max-file": "2"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Healthcheck == nil || got.Healthcheck.Retries != 2 || got.LogConfig.Type != "json-file" || got.LogConfig.Config["max-file"] != "2" {
		t.Fatal(got)
	}
	after := health(container.Unhealthy)
	h, lc := after.Config.Healthcheck, after.HostConfig.LogConfig
	if after.ID != before.ID || after.State.StartedAt != before.State.StartedAt || !after.State.Running || h.Test[2] != "--exit-code" || lc.Config["max-size"] != "2k" || lc.Config["max-file"] != "2" {
		t.Fatal(after.State, h, lc)
	}
	if _, err = c.UpdateRunning(ctx, created.ID, engine.RunningUpdate{Healthcheck: &container.HealthConfig{Test: []string{"NONE"}}}); err != nil {
		t.Fatal(err)
	}
	if in, err := c.ContainerInspect(ctx, created.ID); err != nil || in.Container.State.Health != nil || !in.Container.State.Running {
		t.Fatal("NONE turns checks off", err, in.Container.State.Health)
	}
	if _, err = c.UpdateRunning(ctx, created.ID, engine.RunningUpdate{LogOpts: map[string]string{"compress": "true"}}); err == nil {
		t.Fatal("compress needs a new container")
	}
}
