// SPDX-License-Identifier: Apache-2.0

package enginefake

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/pkg/sfcp/enginemux"
	"github.com/jay94ks/seafield/pkg/sfcp/wire"
)

// sfcdSession starts a fake engine dialed into a listener the test holds,
// as sfcd's engine socket.
func sfcdSession(t *testing.T) (*Engine, *enginemux.Session) {
	t.Helper()
	e := start(t)
	sock := filepath.Join(e.Root(), "sfcd-engine.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	e.ConnectSFCD(sock)
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	s := enginemux.Server(conn)
	t.Cleanup(func() { _ = s.Close() })
	return e, s
}

// callOver sends one unary engine request and returns its answer.
func callOver(t *testing.T, s *enginemux.Session, p wire.Purpose, body map[string]any) map[string]any {
	t.Helper()
	st, err := s.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	body["Schema"] = 1
	raw, _ := json.Marshal(body)
	if err := engineCodec.WriteFrame(st, wire.Frame{Purpose: p, Kind: 1, Request: st.ID(), Fields: []wire.Field{{Tag: 1, Required: true, Value: raw}}}); err != nil {
		t.Fatal(err)
	}
	f, err := engineCodec.ReadFrame(st, 8+128<<10)
	if err != nil || f.Kind != 2 || len(f.Fields) != 1 {
		t.Fatal("answer", f, err)
	}
	var a map[string]any
	if err := json.Unmarshal(f.Fields[0].Value, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestDNSUpstreamsAndEvents(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	e, s := sfcdSession(t)
	e.AddImage(dockerspec.DockerOCIImage{}, "registry.test/x:1")
	c, err := client.New(client.WithHost(e.Endpoint()))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	created, err := c.ContainerCreate(ctx, client.ContainerCreateOptions{Config: &container.Config{Image: "registry.test/x:1"}, Name: "x"})
	if err != nil {
		t.Fatal(err)
	}

	if mode, _, _ := e.Upstreams("x"); mode != "default" {
		t.Fatal(mode)
	}
	a := callOver(t, s, sfcp.EngineDNS, map[string]any{"Op": "set-upstreams", "OpID": "d1", "Container": "x", "Mode": "servers", "Servers": []string{"10.254.0.53", "::ffff:1.1.1.1", "[2606:4700:4700::1111]:5353"}})
	if a["Result"] != "applied" || a["Mode"] != "servers" || fmt.Sprint(a["Servers"]) != "[10.254.0.53:53 1.1.1.1:53 [2606:4700:4700::1111]:5353]" {
		t.Fatal(a)
	}
	if mode, got, _ := e.Upstreams(created.ID); mode != "servers" || len(got) != 3 || got[2] != "[2606:4700:4700::1111]:5353" {
		t.Fatal(mode, got)
	}
	for _, bad := range []map[string]any{
		{"Op": "set-upstreams", "OpID": "d2", "Container": "x", "Mode": "servers", "Servers": []string{"dns.example"}},
		{"Op": "set-upstreams", "OpID": "d3", "Container": "x", "Mode": "default", "Servers": nil},
		{"Op": "set-upstreams", "OpID": "d4", "Container": "x", "Mode": "default", "Servers": []string{}, "Extra": 1},
		{"Op": "set-upstreams", "OpID": "d7", "Container": "x", "Mode": "servers", "Servers": []string{}},
		{"Op": "set-upstreams", "OpID": "d8", "Container": "x", "Mode": "none", "Servers": []string{"1.1.1.1"}},
		{"Op": "set-upstreams", "OpID": "d9", "Container": "x", "Mode": "", "Servers": []string{}},
		{"Op": "set-upstreams", "OpID": "d10", "Container": "x", "Mode": "servers", "Servers": []string{"1.1.1.1:0"}},
		{"Op": "set-upstreams", "OpID": "d11", "Container": "x", "Mode": "servers", "Servers": []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}},
	} {
		if a := callOver(t, s, sfcp.EngineDNS, bad); a["Result"] != "not-applied" || a["Reason"] != "invalid" {
			t.Fatal(bad, a)
		}
	}
	if a := callOver(t, s, sfcp.EngineDNS, map[string]any{"Op": "set-upstreams", "OpID": "d5", "Container": "nope", "Mode": "none", "Servers": []string{}}); a["Reason"] != "not-found" {
		t.Fatal(a)
	}
	if a := callOver(t, s, sfcp.EngineDNS, map[string]any{"Op": "set-upstreams", "OpID": "d6", "Container": "x", "Mode": "none", "Servers": []string{}}); a["Result"] != "applied" || a["Mode"] != "none" {
		t.Fatal(a)
	} else if mode, got, _ := e.Upstreams("x"); mode != "none" || len(got) != 0 {
		t.Fatal("none resolves no outside name", mode, got)
	}

	if !e.DNS("x", engine.DNSResult{Upstream: "10.254.0.53", Result: engine.DNSTimeout, RTTms: 2000, Count: 3}) {
		t.Fatal("no container")
	}
	e.mu.Lock()
	last := e.feed[len(e.feed)-1]
	e.mu.Unlock()
	r, ok := engine.DNSParse(last)
	if !ok || r.Container != created.ID || r.Result != "timeout" || r.Count != 3 || r.RTTms != 2000 || last.Actor.Attributes["name"] != "x" {
		t.Fatal(r, ok, last)
	}
}

func TestDebugLogLevelAndRing(t *testing.T) {
	e, s := sfcdSession(t)
	e.EngineLog("debug", "hidden at info")
	e.EngineLog("info", "first")
	if e.LogLevel() != "info" {
		t.Fatal(e.LogLevel())
	}
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	a := callOver(t, s, sfcp.EngineDebug, map[string]any{"Op": "log-level", "OpID": "l1", "Level": "debug", "Until": until})
	if a["Result"] != "applied" || a["Level"] != "debug" || a["Configured"] != "info" || a["Until"] != until {
		t.Fatal(a)
	}
	e.EngineLog("debug", "shown at debug")
	for _, bad := range []map[string]any{
		{"Op": "log-level", "OpID": "l2", "Level": "trace", "Until": until},
		{"Op": "log-level", "OpID": "l3", "Level": "debug", "Until": time.Now().Add(25 * time.Hour).UTC().Format(time.RFC3339)},
		{"Op": "log-level", "OpID": "l4", "Level": "", "Until": until},
		{"Op": "logs", "OpID": "l5", "After": 0, "MaxBytes": 1 << 20},
		{"Op": "other", "OpID": "l6"},
	} {
		if a := callOver(t, s, sfcp.EngineDebug, bad); a["Result"] != "not-applied" || a["Reason"] != "invalid" {
			t.Fatal(bad, a)
		}
	}

	a = callOver(t, s, sfcp.EngineDebug, map[string]any{"Op": "logs", "OpID": "r1", "After": 0, "MaxBytes": 0})
	lines := a["Lines"].([]any)
	if a["Result"] != "applied" || a["Boot"] == "" || len(lines) != 3 || a["Gap"] != nil {
		t.Fatal(a)
	}
	if lines[0].(map[string]any)["Msg"] != "first" || lines[2].(map[string]any)["Msg"] != "shown at debug" {
		t.Fatal(lines)
	}
	a = callOver(t, s, sfcp.EngineDebug, map[string]any{"Op": "logs", "OpID": "r2", "After": 1, "MaxBytes": 1})
	if l := a["Lines"].([]any); len(l) != 1 || a["First"] != float64(2) || a["Last"] != float64(2) {
		t.Fatal("at least one line even over MaxBytes", a)
	}

	// The raised level ends by itself.
	e.mu.Lock()
	e.debug.until = time.Now().Add(-time.Second)
	e.mu.Unlock()
	if e.LogLevel() != "info" {
		t.Fatal(e.LogLevel())
	}
	// From node.yaml: held until the next change.
	if a := callOver(t, s, sfcp.EngineDebug, map[string]any{"Op": "log-level", "OpID": "l9", "Level": "debug", "Until": ""}); a["Level"] != "debug" || a["Until"] != "" {
		t.Fatal(a)
	}
	// Reset now.
	callOver(t, s, sfcp.EngineDebug, map[string]any{"Op": "log-level", "OpID": "l7", "Level": "warn", "Until": until})
	if a := callOver(t, s, sfcp.EngineDebug, map[string]any{"Op": "log-level", "OpID": "l8", "Level": "", "Until": ""}); a["Level"] != "info" || a["Until"] != "" {
		t.Fatal(a)
	}

	// Overflow drops the oldest lines and the reader sees the gap.
	for i := 0; i < ringLines+10; i++ {
		e.EngineLog("info", "x")
	}
	a = callOver(t, s, sfcp.EngineDebug, map[string]any{"Op": "logs", "OpID": "r3", "After": 0, "MaxBytes": 0})
	if g, ok := a["Gap"].(map[string]any); !ok || g["From"] != float64(1) {
		t.Fatal(a["Gap"])
	}
}

// EN1 and EN4 (devel/design/event-wait.md 8): "head" reports the feed's
// boot and newest seq; network connect and disconnect carry the container's
// org.sfc.* labels, around start and after die.
func TestEventsHeadAndNetworkLabels(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	e, s := sfcdSession(t)
	e.AddImage(dockerspec.DockerOCIImage{}, "registry.test/x:1")
	c, err := client.New(client.WithHost(e.Endpoint()))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.NetworkCreate(ctx, "app", client.NetworkCreateOptions{Driver: "bridge"}); err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{"org.sfc.owner": "o1", "org.sfc.key": "t1/app1/web", "other": "x"}
	created, err := c.ContainerCreate(ctx, client.ContainerCreateOptions{Config: &container.Config{Image: "registry.test/x:1", Labels: labels}, HostConfig: &container.HostConfig{NetworkMode: "app"}, Name: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = e.Exit("x", 0); err != nil {
		t.Fatal(err)
	}

	e.mu.Lock()
	feed, boot := append([]events.Message(nil), e.feed...), e.boot
	e.mu.Unlock()
	var order []string
	for _, m := range feed {
		if m.Type == "network" && (m.Action == "connect" || m.Action == "disconnect") {
			a := m.Actor.Attributes
			if a["container"] != created.ID || a["name"] != "app" || a["org.sfc.owner"] != "o1" || a["org.sfc.key"] != "t1/app1/web" || a["other"] != "" {
				t.Fatal(m.Action, a)
			}
		}
		if m.Type == "network" || m.Action == "start" || m.Action == "die" {
			order = append(order, string(m.Action))
		}
	}
	if fmt.Sprint(order) != "[create connect start die disconnect]" {
		t.Fatal(order)
	}
	a := callOver(t, s, sfcp.EngineEvents, map[string]any{"Op": "head", "OpID": "h1"})
	if a["Result"] != "applied" || a["Boot"] != boot || a["Last"] != float64(len(feed)) {
		t.Fatal(a, boot, len(feed))
	}
}
