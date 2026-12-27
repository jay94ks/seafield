// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/tests/enginefixture"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// The real Seafield engine tells over its session the numbers of a running
// container's log queue.
func TestRealBoundaryLogQueueStats(t *testing.T) {
	owner, backend, sfed := os.Getenv("SFC_DOCKER_TEST_OWNER"), os.Getenv("SFC_DOCKER_TEST_BACKEND"), os.Getenv("SFC_SFED_TEST_BINARY")
	if owner == "" || backend == "" || sfed == "" || os.Geteuid() != 0 {
		t.Skip("requires root, SFC_SFED_TEST_BINARY, a prebuilt backend and an owner")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	_, mesh := startSfedMesh(t, sfed, owner)
	docker, err := engine.Open(ctx, "unix:///var/run/docker.sock", owner)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	f := enginefixture.OpenPrepared(t, ctx, owner, owner, []string{`USER 10001:10001`}, backend)
	made, err := f.Client.API.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:     &container.Config{Image: f.Image, Entrypoint: []string{"/backend", "log"}, Labels: map[string]string{"org.sfc.owner": owner, "org.sfc.kind": "container"}},
		HostConfig: &container.HostConfig{NetworkMode: "none", SecurityOpt: []string{"no-new-privileges"}, LogConfig: container.LogConfig{Type: "seafield-queue"}},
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
	r := &Runtime{ctx: ctx, Mesh: mesh}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		since, rows, err := engineLogs{r: r}.Stats(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range rows {
			if q.Container == made.ID && q.Last >= 20 {
				if q.Limit <= 0 || q.Bytes <= 0 || since.IsZero() {
					t.Fatal(since, q)
				}
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("no queue with the lines", rows)
		}
	}
}
