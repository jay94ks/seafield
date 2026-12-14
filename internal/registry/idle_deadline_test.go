// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func slowBody(chunks int, gap time.Duration) io.Reader {
	r, w := io.Pipe()
	go func() {
		for i := 0; i < chunks; i++ {
			if i > 0 {
				time.Sleep(gap)
			}
			if _, err := w.Write([]byte("0123456789")); err != nil {
				return
			}
		}
		_ = w.Close()
	}()
	return r
}

func TestRegistryBlobTransferDeadlineIsIdleBasedOthersAreFixed(t *testing.T) {
	spec, certificate, client := serverFixture(t)
	spec.RequestTimeoutMS = 800
	client.Timeout = 20 * time.Second
	content := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("X-Bytes", time.Duration(n).String())
		w.WriteHeader(204)
	})
	auth := Authorization{Check: func(context.Context, string, Permission) error { return nil }, Token: serverAuthFixture().Token}
	server, err := OpenServer(context.Background(), [32]byte{1}, spec, certificate, content, auth, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close(context.Background()) })
	do := func(path string) (int, error) {
		// 4 chunks, 500ms apart: 1.5s in all (over 800ms), but never silent
		// for 800ms.
		q, _ := http.NewRequest("PATCH", "https://"+spec.Authority+path, slowBody(4, 500*time.Millisecond))
		q.Header.Set("Authorization", "Bearer x")
		resp, err := client.Do(q)
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		return resp.StatusCode, nil
	}
	if code, err := do("/v2/team/app/blobs/uploads/00112233445566778899aabbccddeeff"); err != nil || code != 204 {
		t.Fatal("slow but live blob upload cut off", code, err)
	}
	if code, err := do("/v2/team/app/manifests/latest"); err == nil && code == 204 {
		t.Fatal("manifest request kept past its fixed deadline")
	}
}

func TestRegistryBlobTransfersLeaveRoomForOtherRequests(t *testing.T) {
	spec, certificate, client := serverFixture(t)
	spec.MaxRequests = 4
	release := make(chan struct{})
	var held sync.WaitGroup
	content := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/blobs/") {
			held.Done()
			<-release
		}
		w.WriteHeader(204)
	})
	auth := Authorization{Check: func(context.Context, string, Permission) error { return nil }, Token: serverAuthFixture().Token}
	server, err := OpenServer(context.Background(), [32]byte{1}, spec, certificate, content, auth, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close(context.Background()) })
	get := func(path string) int {
		q, _ := http.NewRequest("GET", "https://"+spec.Authority+path, nil)
		q.Header.Set("Authorization", "Bearer x")
		resp, err := client.Do(q)
		if err != nil {
			t.Error(err)
			return 0
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	blob := "/v2/team/app/blobs/sha256:" + strings.Repeat("a", 64)
	held.Add(3)
	var running sync.WaitGroup
	for i := 0; i < 3; i++ {
		running.Add(1)
		go func() { defer running.Done(); get(blob) }()
	}
	held.Wait()
	if code := get(blob); code != 429 {
		t.Fatal("fourth blob transfer admitted", code)
	}
	if code := get("/v2/team/app/manifests/latest"); code != 204 {
		t.Fatal("manifest request starved by blob transfers", code)
	}
	close(release)
	running.Wait()
}
