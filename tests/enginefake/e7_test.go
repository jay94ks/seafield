// SPDX-License-Identifier: Apache-2.0

package enginefake

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/jay94ks/seafield/internal/engine"
	"net/netip"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/pkg/sfcp/enginemux"
	"github.com/jay94ks/seafield/pkg/sfcp/wire"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

func sha(b []byte) string { h := sha256.Sum256(b); return "sha256:" + hex.EncodeToString(h[:]) }

// serveImages answers the fake's purpose 37 requests as sfcd does, from
// blobs by digest, for repository repo only.
func serveImages(s *enginemux.Session, repo string, blobs map[string][]byte, asked chan<- string) {
	for {
		st, err := s.Accept()
		if err != nil {
			return
		}
		go func() {
			defer st.Close()
			f, err := engineCodec.ReadFrame(st, 8+64<<10)
			if err != nil || f.Purpose != sfcp.EngineImage {
				return
			}
			// sfcd reads only the canonical encoding (schema.Decode).
			q, err := schema.Decode[struct {
				engine.Request
				Repository, Digest string
				Offset             uint64
			}](f.Fields[0].Value)
			if err != nil {
				asked <- "invalid " + err.Error()
				return
			}
			asked <- q.Op + " " + q.Repository + "@" + q.Digest
			b, ok := blobs[q.Digest]
			r := map[string]any{"Schema": 1, "OpID": q.OpID, "Result": "applied", "Size": len(b), "ContentType": "application/octet-stream"}
			if !ok || q.Repository != repo {
				r = map[string]any{"Schema": 1, "OpID": q.OpID, "Result": "not-applied", "Reason": "not-found"}
			}
			raw, _ := json.Marshal(r)
			_ = engineCodec.WriteFrame(st, wire.Frame{Purpose: f.Purpose, Kind: 2, Request: st.ID(), Fields: []wire.Field{{Tag: 1, Required: true, Value: raw}}})
			if ok && q.Repository == repo {
				var o [8]byte
				binary.LittleEndian.PutUint64(o[:], 0)
				h := sha256.Sum256(f.Fields[0].Value)
				_ = engineCodec.WriteFrame(st, wire.Frame{Purpose: f.Purpose, Kind: 4, Request: st.ID(), Fields: []wire.Field{{Tag: 1, Required: true, Value: o[:]}, {Tag: 2, Required: true, Value: b}, {Tag: 3, Required: true, Value: h[:]}}})
			}
		}()
	}
}

// E7: a pull is by digest only and reads manifest and config from sfcd
// over purpose 37; a tag pull, or one sfcd cannot serve, fails.
func TestPullReadsFromSFCD(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	e, s := sfcdSession(t)
	cfg := dockerspec.DockerOCIImage{}
	cfg.Config.Env = []string{"FROM_SFCD=1"}
	cfgRaw, _ := json.Marshal(cfg)
	manifest, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": manifestMedia, "config": map[string]any{"mediaType": configMedia, "digest": sha(cfgRaw), "size": len(cfgRaw)}, "layers": []any{}})
	root := sha(manifest)
	asked := make(chan string, 8)
	go serveImages(s, "registry.test/web", map[string][]byte{root: manifest, sha(cfgRaw): cfgRaw}, asked)
	c, err := client.New(client.WithHost(e.Endpoint()), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	pull := func(ref string) error {
		st, err := c.ImagePull(ctx, ref, client.ImagePullOptions{})
		if err != nil {
			return err
		}
		defer st.Close()
		return st.Wait(ctx)
	}
	if err = pull("registry.test/web:1"); err == nil || !strings.Contains(err.Error(), "pull needs name@sha256") {
		t.Fatal("tag pull", err)
	}
	ref := "registry.test/web@" + root
	if err = pull(ref); err != nil {
		t.Fatal(err)
	}
	if got := []string{<-asked, <-asked}; got[0] != "manifest "+ref || got[1] != "blob registry.test/web@"+sha(cfgRaw) {
		t.Fatal(got)
	}
	got, err := c.ImageInspect(ctx, ref)
	if err != nil || fmt.Sprint(got.Config.Env) != "[FROM_SFCD=1]" {
		t.Fatal(got.Config, err)
	}
	if err = pull("registry.test/other@" + root); err == nil {
		t.Fatal("pulled what sfcd refused")
	}
}

// E7: trimmed records reach a subscriber as a Gap; memory and pressure are
// container events with the container's labels.
func TestFeedGapMemoryPressure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	e, s := sfcdSession(t)
	e.AddImage(dockerspec.DockerOCIImage{}, "registry.test/x:1")
	c, err := client.New(client.WithHost(e.Endpoint()))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	created, err := c.ContainerCreate(ctx, client.ContainerCreateOptions{Config: &container.Config{Image: "registry.test/x:1", Labels: map[string]string{"org.sfc.key": "t/a/w"}}, Name: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatal(err)
	}
	if e.Memory("x", []string{"max", "oom"}, map[string]uint64{"max": 3, "oom": 1}) != nil || e.Pressure("x", "cpu", map[string]string{"some.avg10": "13.90"}) != nil {
		t.Fatal("emit")
	}
	if e.Pressure("x", "disk", nil) == nil {
		t.Fatal("bad resource accepted")
	}
	e.mu.Lock()
	n := uint64(len(e.feed))
	mem, psi := e.feed[n-2], e.feed[n-1]
	e.mu.Unlock()
	if mem.Action != "seafield.memory" || mem.Actor.Attributes["changed"] != "max,oom" || mem.Actor.Attributes["memory.oom"] != "1" || mem.Actor.Attributes["org.sfc.key"] != "t/a/w" {
		t.Fatal(mem)
	}
	if psi.Action != "seafield.pressure" || psi.Actor.Attributes["resource"] != "cpu" || psi.Actor.Attributes["some.avg10"] != "13.90" {
		t.Fatal(psi)
	}

	e.DropEvents(2)
	st, err := s.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	raw, _ := json.Marshal(map[string]any{"Schema": 1, "Op": "subscribe", "OpID": "s1", "After": 0})
	if err = engineCodec.WriteFrame(st, wire.Frame{Purpose: sfcp.EngineEvents, Kind: 1, Request: st.ID(), Fields: []wire.Field{{Tag: 1, Required: true, Value: raw}}}); err != nil {
		t.Fatal(err)
	}
	if f, err := engineCodec.ReadFrame(st, 8+128<<10); err != nil || f.Kind != 2 {
		t.Fatal(f, err)
	}
	f, err := engineCodec.ReadFrame(st, 8+128<<10)
	if err != nil || f.Kind != 16 {
		t.Fatal(f, err)
	}
	var b engine.EventsBatch
	if err = json.Unmarshal(f.Fields[0].Value, &b); err != nil || b.Gap == nil || b.Gap.From != 1 || b.Gap.To != 2 || len(b.Records) != 0 {
		t.Fatal(b, err)
	}
	if f, err = engineCodec.ReadFrame(st, 8+128<<10); err != nil || json.Unmarshal(f.Fields[0].Value, &b) != nil || b.Records[0].Seq != 3 {
		t.Fatal(b, err)
	}
}

// E7: building is BuildKit only, and off means the routes are not served.
func TestBuildRefusals(t *testing.T) {
	e := start(t)
	c, err := client.New(client.WithHost(e.Endpoint()))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	if _, err = c.ImageBuild(ctx, strings.NewReader(""), client.ImageBuildOptions{}); err == nil || !strings.Contains(err.Error(), "only with BuildKit") {
		t.Fatal("classic build", err)
	}
	e.NoBuildKit = true
	if _, err = c.ImageBuild(ctx, strings.NewReader(""), client.ImageBuildOptions{Version: "2"}); err == nil || !strings.Contains(err.Error(), "page not found") {
		t.Fatal("build with buildkit off", err)
	}
	if u := e.Unknown(); len(u) != 0 {
		t.Fatal(u)
	}
}

// answerHooks answers purpose 36 as sfcd's EngineHooks would, recording
// each step; join is allowed unless the container is named "denied".
func answerHooks(s *enginemux.Session, steps chan<- string) {
	for {
		st, err := s.Accept()
		if err != nil {
			return
		}
		go func() {
			defer st.Close()
			f, err := engineCodec.ReadFrame(st, 8+64<<10)
			if err != nil || f.Purpose != sfcp.EngineNetwork {
				return
			}
			var env engine.Request
			_ = json.Unmarshal(f.Fields[0].Value, &env)
			reply := map[string]any{"Schema": 1, "OpID": env.OpID, "Result": "applied"}
			var bad error
			switch env.Op {
			case "create":
				q, err := schema.Decode[hookCreate](f.Fields[0].Value)
				bad = err
				steps <- fmt.Sprintf("create %s %v", q.Name, q.IPAM)
				reply["Bridge"], reply["MTU"] = "md"+q.Name, 1400
			case "created":
				q, err := schema.Decode[hookCreated](f.Fields[0].Value)
				bad = err
				steps <- fmt.Sprintf("created %s %s %d %v", q.Name, q.Bridge, q.MTU, q.Gateway)
			case "join":
				q, err := schema.Decode[hookJoin](f.Fields[0].Value)
				bad = err
				steps <- fmt.Sprintf("join %s %v %s", q.ContainerName, q.Addresses, q.ContainerLabels["org.sfc.owner"])
				reply["Allow"], reply["MTU"], reply["Routes"], reply["Sysctls"] = q.ContainerName != "denied", 1400, []any{}, map[string]string{}
			case "leave":
				q, err := schema.Decode[hookLeave](f.Fields[0].Value)
				bad = err
				steps <- fmt.Sprintf("leave %s", q.ContainerID[:4])
			case "delete":
				q, err := schema.Decode[hookDelete](f.Fields[0].Value)
				bad = err
				steps <- "delete " + q.Name
			}
			if bad != nil {
				steps <- "invalid " + bad.Error()
				reply = map[string]any{"Schema": 1, "OpID": env.OpID, "Result": "not-applied", "Reason": "invalid"}
			}
			raw, _ := json.Marshal(reply)
			_ = engineCodec.WriteFrame(st, wire.Frame{Purpose: f.Purpose, Kind: 2, Request: st.ID(), Fields: []wire.Field{{Tag: 1, Required: true, Value: raw}}})
		}()
	}
}

// E7: an sfc network asks sfcd create, created, join, leave and delete, in
// sfed's order, with the canonical request encoding; a join sfcd does not
// allow fails the start; without sfcd an sfc network cannot be made.
func TestSFCNetworkHooks(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	bare := start(t)
	cb, err := client.New(client.WithHost(bare.Endpoint()))
	if err != nil {
		t.Fatal(err)
	}
	defer cb.Close()
	if _, err = cb.NetworkCreate(ctx, "lan", client.NetworkCreateOptions{Driver: "sfc"}); err == nil {
		t.Fatal("sfc network made with no sfcd")
	}

	e, s := sfcdSession(t)
	steps := make(chan string, 32)
	go answerHooks(s, steps)
	e.AddImage(dockerspec.DockerOCIImage{}, "registry.test/x:1")
	c, err := client.New(client.WithHost(e.Endpoint()))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	subnet := netip.MustParsePrefix("10.199.0.0/24")
	if _, err = c.NetworkCreate(ctx, "lan", client.NetworkCreateOptions{Driver: "sfc", IPAM: &network.IPAM{Config: []network.IPAMConfig{{Subnet: subnet, Gateway: netip.MustParseAddr("10.199.0.1")}}}, Labels: map[string]string{"org.sfc.owner": "o1"}}); err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{"org.sfc.owner": "o1"}
	for _, name := range []string{"ok", "denied"} {
		if _, err = c.ContainerCreate(ctx, client.ContainerCreateOptions{Config: &container.Config{Image: "registry.test/x:1", Labels: labels}, HostConfig: &container.HostConfig{NetworkMode: "lan"}, Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = c.ContainerStart(ctx, "ok", client.ContainerStartOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err = c.ContainerStart(ctx, "denied", client.ContainerStartOptions{}); err == nil {
		t.Fatal("started what sfcd did not allow")
	}
	if err = e.Exit("ok", 0); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ok", "denied"} {
		if _, err = c.ContainerRemove(ctx, name, client.ContainerRemoveOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = c.NetworkRemove(ctx, "lan", client.NetworkRemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	want := []string{"create lan [{10.199.0.0/24 10.199.0.1}]", "created lan mdlan 1400 [10.199.0.1]", "join ok [10.199.0.2/24] o1", "join denied [10.199.0.3/24] o1", "leave ", "delete lan"}
	for i, w := range want {
		got := <-steps
		if !strings.HasPrefix(got, w) || w == "leave " && got == "leave " {
			t.Fatal(i, got, "want", w)
		}
	}
}

// answerVolumes answers purpose 35 as sfcd does for the one volume it
// made, "data" (backed by dir): create and remove are accepted for it, a
// mount from a container named "foreign" is not-owner, others get dir's
// descriptor with its dev and ino. Each step is recorded.
func answerVolumes(s *enginemux.Session, dir string, steps chan<- string) {
	for {
		st, err := s.Accept()
		if err != nil {
			return
		}
		go func() {
			defer st.Close()
			f, err := engineCodec.ReadFrame(st, 8+64<<10)
			if err != nil || f.Purpose != sfcp.EngineVolume {
				return
			}
			var env engine.Request
			_ = json.Unmarshal(f.Fields[0].Value, &env)
			reply := map[string]any{"Schema": 1, "OpID": env.OpID, "Result": "applied"}
			refuse := func(reason string) {
				reply = map[string]any{"Schema": 1, "OpID": env.OpID, "Result": "not-applied", "Reason": reason}
			}
			var bad error
			switch env.Op {
			case "create":
				q, err := schema.Decode[volCreateQ](f.Fields[0].Value)
				bad = err
				steps <- "create " + q.Name
				if reply["Name"] = q.Name; q.Name != "data" {
					refuse("not-owner")
				}
			case "mount":
				q, err := schema.Decode[volMountQ](f.Fields[0].Value)
				bad = err
				steps <- fmt.Sprintf("mount %s %t", q.Name, q.MountID != "" && q.ContainerID != "")
				if strings.HasPrefix(q.ContainerID, foreignID) {
					refuse("not-owner")
					break
				}
				fd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
				if err != nil {
					refuse("not-ready")
					break
				}
				var sb syscall.Stat_t
				_ = syscall.Fstat(fd, &sb)
				reply["ReadOnly"], reply["Dev"], reply["Ino"] = false, uint64(sb.Dev), sb.Ino
				_ = st.Attach(fd)
			case "unmount":
				q, err := schema.Decode[volUnmountQ](f.Fields[0].Value)
				bad = err
				steps <- "unmount " + q.Name
			case "remove":
				q, err := schema.Decode[volRemoveQ](f.Fields[0].Value)
				bad = err
				steps <- "remove " + q.Name
			}
			if bad != nil {
				steps <- "invalid " + bad.Error()
				refuse("invalid")
			}
			raw, _ := json.Marshal(reply)
			_ = engineCodec.WriteFrame(st, wire.Frame{Purpose: f.Purpose, Kind: 2, Request: st.ID(), Fields: []wire.Field{{Tag: 1, Required: true, Value: raw}}})
		}()
	}
}

// foreignID is the ID the test's "foreign" container gets; answerVolumes
// refuses its mounts.
var foreignID string

// E7: an sfc volume asks sfcd create, mount (with the container's ID; the
// answer is a directory descriptor the fake checks against dev and ino),
// unmount and remove; a mount sfcd refuses fails the start, a volume sfcd
// did not make cannot be created, and without sfcd none can be.
func TestSFCVolumes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sfcMnt := func(name string) []mount.Mount {
		return []mount.Mount{{Type: mount.TypeVolume, Source: name, Target: "/data", VolumeOptions: &mount.VolumeOptions{NoCopy: true, DriverConfig: &mount.Driver{Name: "sfc"}}}}
	}
	bare := start(t)
	bare.AddImage(dockerspec.DockerOCIImage{}, "registry.test/x:1")
	cb, err := client.New(client.WithHost(bare.Endpoint()))
	if err != nil {
		t.Fatal(err)
	}
	defer cb.Close()
	if _, err = cb.ContainerCreate(ctx, client.ContainerCreateOptions{Config: &container.Config{Image: "registry.test/x:1"}, HostConfig: &container.HostConfig{Mounts: sfcMnt("data")}}); err == nil {
		t.Fatal("sfc volume made with no sfcd")
	}

	e, s := sfcdSession(t)
	dir := t.TempDir()
	steps := make(chan string, 32)
	go answerVolumes(s, dir, steps)
	e.AddImage(dockerspec.DockerOCIImage{}, "registry.test/x:1")
	c, err := client.New(client.WithHost(e.Endpoint()))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.VolumeCreate(ctx, client.VolumeCreateOptions{Name: "other", Driver: "sfc"}); err == nil {
		t.Fatal("made a volume sfcd did not")
	}
	for _, name := range []string{"app", "foreign"} {
		r, err := c.ContainerCreate(ctx, client.ContainerCreateOptions{Config: &container.Config{Image: "registry.test/x:1"}, HostConfig: &container.HostConfig{Mounts: sfcMnt("data")}, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if name == "foreign" {
			foreignID = r.ID
		}
	}
	if _, err = c.ContainerStart(ctx, "app", client.ContainerStartOptions{}); err != nil {
		t.Fatal(err)
	}
	got, err := c.ContainerInspect(ctx, "app", client.ContainerInspectOptions{})
	if err != nil || len(got.Container.Mounts) != 1 || got.Container.Mounts[0].Driver != "sfc" || got.Container.Mounts[0].Source != dir {
		t.Fatal(err, got.Container.Mounts)
	}
	if _, err = c.ContainerStart(ctx, "foreign", client.ContainerStartOptions{}); err == nil {
		t.Fatal("started with a mount sfcd refused")
	}
	if err = e.Exit("app", 0); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app", "foreign"} {
		if _, err = c.ContainerRemove(ctx, name, client.ContainerRemoveOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = c.VolumeRemove(ctx, "data", client.VolumeRemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	want := []string{"create other", "create data", "mount data true", "mount data true", "unmount data", "remove data"}
	for i, w := range want {
		if got := <-steps; got != w {
			t.Fatal(i, got, "want", w)
		}
	}
}
