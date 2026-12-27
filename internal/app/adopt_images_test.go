// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/moby/moby/client"
)

// The image question says what the engine holds; a tag that the engine has
// under a digest only is answered by the old container's image; an engine that
// does not answer is an error, never "present".
func TestHeldImages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch {
		case strings.HasSuffix(q.URL.Path, "/containers/json"):
			_, _ = w.Write([]byte(`[{"ImageID":"sha256:old","Labels":{"org.sfc.owner":"c/old","org.sfc.key":"workload/task/shop/web/front/jay1/r1"}}]`))
		case strings.Contains(q.URL.Path, "/here"):
			_, _ = w.Write([]byte(`{"Id":"sha256:1","RepoDigests":["repo@sha256:2"]}`))
		case strings.Contains(q.URL.Path, "/broken"):
			http.Error(w, `{"message":"disk"}`, http.StatusInternalServerError)
		default:
			http.Error(w, `{"message":"no such image"}`, http.StatusNotFound)
		}
	}))
	defer server.Close()
	dc, err := client.New(client.WithHost("tcp://"+server.Listener.Addr().String()), client.WithAPIVersion("1.51"))
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{owner: "c/new", docker: &engine.Client{API: dc}}
	held, err := r.heldImages(context.Background(), []api.ImageWanted{
		{Ref: "docker.io/library/here:1"}, {Ref: "docker.io/library/gone:1"},
		{Ref: "docker.io/library/gone:1", Task: "shop/web/front"}, {Ref: "docker.io/library/gone:1", Task: "shop/web/fro"},
	})
	want := []api.ImageHeld{{Present: true, ID: "sha256:2"}, {}, {Present: true, ID: "sha256:old", Old: true}, {}}
	if err != nil || len(held) != len(want) {
		t.Fatal(held, err)
	}
	for i := range want {
		if held[i] != want[i] {
			t.Fatal(i, held[i])
		}
	}
	if _, err = r.heldImages(context.Background(), []api.ImageWanted{{Ref: "docker.io/library/broken:1"}}); err == nil {
		t.Fatal("an engine that fails counts as an answer")
	}
}

// The largest question and its answer fit the adopt-check frame.
func TestLargestImageQuestionFitsItsFrame(t *testing.T) {
	long := "registry.example.com/" + strings.Repeat("a", 400) + "@sha256:" + strings.Repeat("b", 64)
	var wanted []api.ImageWanted
	for len(wanted) < 256 {
		next := append(wanted, api.ImageWanted{Ref: long})
		if !api.ImageQuestionFits(next) {
			break
		}
		wanted = next
	}
	// And as many short ones as one question holds.
	short := make([]api.ImageWanted, api.MaxImageQuestion)
	for i := range short {
		short[i] = api.ImageWanted{Ref: "docker.io/library/nginx:1.27", Task: "tenant-name/app-name/service-name"}
	}
	for _, q := range [][]api.ImageWanted{wanted, short} {
		request, _ := json.Marshal(adoptCheckRequest{Schema: 1, Cluster: [32]byte{255}, Images: q})
		held := make([]api.ImageHeld, len(q))
		for i := range held {
			held[i] = api.ImageHeld{Present: true, ID: "sha256:" + strings.Repeat("c", 64), Old: true}
		}
		reply, _ := json.Marshal(adoptCheckReply{Schema: 1, Images: held})
		for kind, body := range map[uint8][]byte{sfcp.KindRequest: request, sfcp.KindResponse: reply} {
			digest := sha256.Sum256(body)
			frame := sfcp.Frame{Purpose: sfcp.AdoptCheck, Kind: kind, Request: 1, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: body}, {Tag: 2, Required: true, Value: digest[:]}}}
			if err := sfcp.WriteFrame(&bytes.Buffer{}, frame); err != nil || len(body) > 16<<10-64 {
				t.Fatal(kind, len(body), err)
			}
		}
	}
}
