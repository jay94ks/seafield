// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/tests/enginefixture"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// A restart of the real Seafield engine, set up as node.yaml would set it,
// keeps a running container and its exec counts as a session before it.
func TestRealBoundarySfedRestartKeepsContainers(t *testing.T) {
	owner, backend, sfed := os.Getenv("SFC_DOCKER_TEST_OWNER"), os.Getenv("SFC_DOCKER_TEST_BACKEND"), os.Getenv("SFC_SFED_TEST_BINARY")
	if owner == "" || backend == "" || sfed == "" || os.Geteuid() != 0 {
		t.Skip("requires root, SFC_SFED_TEST_BINARY, a prebuilt backend and an owner")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("", "sfed-")
	if err != nil {
		t.Fatal(err)
	}
	no := false
	rendered, err := config.RenderEngineDaemon(config.Engine{Build: &no}, false)
	if err != nil {
		t.Fatal(err)
	}
	daemon := map[string]any{}
	if err = json.Unmarshal(rendered, &daemon); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]any{"data-root": filepath.Join(root, "data"), "exec-root": filepath.Join(root, "exec"), "hosts": []string{"unix:///var/run/docker.sock"}, "bridge": "none", "iptables": false, "ip6tables": false, "userland-proxy": false, "pidfile": filepath.Join(root, "sfed.pid")} {
		daemon[k] = v
	}
	if daemon["live-restore"] != true {
		t.Fatal("the engine settings lost live-restore")
	}
	raw, _ := json.Marshal(daemon)
	if err = os.WriteFile(filepath.Join(root, "daemon.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(root, "sfed.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Log("sfed log:", log.Name())
	// The engine takes API calls only from the programs named to it.
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		t.Fatal(err)
	}
	var cmd *exec.Cmd
	start := func() {
		cmd = exec.Command(sfed, "--config-file", filepath.Join(root, "daemon.json"))
		cmd.Env = append(os.Environ(), "SEAFIELD_ALLOWED_PEERS="+exe)
		cmd.Stdout, cmd.Stderr = log, log
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			c, err := client.New(client.WithHost("unix:///var/run/docker.sock"))
			if err == nil {
				_, err = c.Ping(ctx, client.PingOptions{})
				_ = c.Close()
			}
			if err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("sfed did not come up", err)
			}
		}
	}
	stop := func() {
		_ = cmd.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}
	start()
	t.Cleanup(func() {
		stop()
		_ = log.Close()
		if exec.Command("umount", "-R", filepath.Join(root, "exec")).Run() == nil || !t.Failed() {
			_ = os.RemoveAll(root)
		}
	})
	f := enginefixture.OpenPrepared(t, ctx, owner, owner, []string{`USER 10001:10001`}, backend)
	made, err := f.Client.API.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:     &container.Config{Image: f.Image, Entrypoint: []string{"/backend", "sleep"}, Labels: map[string]string{"org.sfc.owner": owner, "org.sfc.kind": "container"}},
		HostConfig: &container.HostConfig{NetworkMode: "none", SecurityOpt: []string{"no-new-privileges"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.Client.API.ContainerRemove(context.Background(), made.ID, client.ContainerRemoveOptions{Force: true})
	})
	if _, err = f.Client.API.ContainerStart(ctx, made.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatal(err)
	}
	pid := func() int {
		got, err := f.Client.API.ContainerInspect(ctx, made.ID, client.ContainerInspectOptions{})
		if err != nil || got.Container.State == nil || !got.Container.State.Running {
			t.Fatal("container is not running", err)
		}
		return got.Container.State.Pid
	}
	before := pid()
	r := &Runtime{ctx: ctx, docker: f.Client}
	if _, sessions, err := r.engineWork(ctx); err != nil || sessions != 0 {
		t.Fatal(sessions, err)
	}
	execution, err := f.Client.API.ExecCreate(ctx, made.ID, client.ExecCreateOptions{Cmd: []string{"/backend", "sleep"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Client.API.ExecStart(ctx, execution.ID, client.ExecStartOptions{Detach: true}); err != nil {
		t.Fatal(err)
	}
	if _, sessions, err := r.engineWork(ctx); err != nil || sessions != 1 {
		t.Fatal("exec sessions", sessions, err)
	}
	r.engineRestarts.run = func(context.Context) error { stop(); start(); return nil }
	if code, reason := r.restartEngine("admin"); code != "" {
		t.Fatal(code, reason)
	}
	r.wg.Wait()
	if after := pid(); after != before {
		t.Fatal("the container was restarted", before, after)
	}
}
