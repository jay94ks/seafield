// SPDX-License-Identifier: Apache-2.0

package app

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/clusterapp"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/releaselist"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/packaging"
)

// The container engine on a new VPS (devel/design/vps-nodes.md 4): the
// leader sends the files of its own installation in the layout of the deb,
// each checked against the release's signed list. A leader without that
// list sends sfcd alone and says why.

// engineBinaries are the files of the sfcd package's lib/sfc/bin
// (packaging/layout.sh).
var engineBinaries = []string{"sfcd", "sfed", "sfe-runc", "sfe-init", "containerd", "containerd-shim-runc-v2", "runc"}

const (
	engineLibDir  = "usr/lib/sfc"
	engineUnitDir = "usr/lib/systemd/system"
	// engineSums lists the digests of the sent files, checked on the server.
	engineSums = "SHA256SUMS"
)

// engineSource is where a leader takes the bundle from.
type engineSource struct {
	// bin holds the leader's own binaries.
	bin           string
	version, arch string
	list          releaselist.Source
	trust         releaselist.Trust
}

func leaderEngineSource(stateDir string) (engineSource, error) {
	exe, err := os.Executable()
	if err != nil {
		return engineSource{}, err
	}
	trust, err := clusterapp.LoadTrust(clusterapp.KeyDir)
	if err != nil {
		return engineSource{}, err
	}
	bin := filepath.Dir(exe)
	list := releaselist.Source{Installed: filepath.Join(filepath.Dir(bin), "release"), Cache: filepath.Join(stateDir, "release-lists")}
	if buildinfo.Release() {
		list.Base = releaselist.PublicBase
	}
	return engineSource{bin: bin, version: buildinfo.Version(), arch: runtime.GOARCH, list: list, trust: trust}, nil
}

// engineBundle is the checked, open files. It sends the bytes it hashed:
// each file is opened once.
type engineBundle struct {
	name  []string
	files []*os.File
	sums  []string
	raw   releaselist.Raw
	list  string
}

func (b *engineBundle) Close() {
	for _, f := range b.files {
		_ = f.Close()
	}
}

// open checks the leader's files against the signed list.
func (s engineSource) open(ctx context.Context) (*engineBundle, error) {
	list, raw, err := s.list.Load(ctx, s.trust, s.version, s.arch)
	if err != nil {
		return nil, err
	}
	b := &engineBundle{raw: raw, list: releaselist.Name(s.version, s.arch)}
	for _, name := range engineBinaries {
		f, err := os.Open(filepath.Join(s.bin, name))
		if err != nil {
			b.Close()
			return nil, fmt.Errorf("this leader has no %s in %s", name, s.bin)
		}
		b.name, b.files = append(b.name, name), append(b.files, f)
		h := sha256.New()
		if _, err = io.Copy(h, f); err == nil {
			_, err = f.Seek(0, io.SeekStart)
		}
		sum := hex.EncodeToString(h.Sum(nil))
		if err != nil {
			b.Close()
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		if list.Digest(name) != "sha256:"+sum {
			b.Close()
			return nil, fmt.Errorf("%s on this leader is not the file the release list names", name)
		}
		b.sums = append(b.sums, sum)
	}
	return b, nil
}

// writeTo writes the bundle as a gzipped tar rooted at /, once.
func (b *engineBundle) writeTo(w io.Writer) error {
	z, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return err
	}
	t := tar.NewWriter(z)
	now := time.Now()
	var sums strings.Builder
	dirs := map[string]bool{}
	var mkdir func(string) error
	mkdir = func(dir string) error {
		if dir == "." || dirs[dir] {
			return nil
		}
		if err := mkdir(path.Dir(dir)); err != nil {
			return err
		}
		dirs[dir] = true
		return t.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: dir + "/", Mode: 0o755, ModTime: now})
	}
	file := func(name string, mode int64, size int64, r io.Reader, sum string) error {
		if err := mkdir(path.Dir(name)); err != nil {
			return err
		}
		if err := t.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: mode, Size: size, ModTime: now}); err != nil {
			return err
		}
		h := sha256.New()
		if _, err := io.CopyN(io.MultiWriter(t, h), r, size); err != nil {
			return err
		}
		if sum == "" {
			sum = hex.EncodeToString(h.Sum(nil))
		}
		fmt.Fprintf(&sums, "%s  %s\n", sum, name)
		return nil
	}
	data := func(name string, body []byte) error {
		return file(name, 0o644, int64(len(body)), strings.NewReader(string(body)), "")
	}
	for i, f := range b.files {
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if err := file(engineLibDir+"/bin/"+b.name[i], 0o755, info.Size(), f, b.sums[i]); err != nil {
			return fmt.Errorf("send %s: %w", b.name[i], err)
		}
	}
	for _, p := range []struct{ from, to string }{
		{"systemd/sfcd.service.in", engineUnitDir + "/sfcd.service"},
		{"systemd/sfed.service.in", engineUnitDir + "/sfed.service"},
		{"systemd/sfc-daemons.slice", engineUnitDir + "/sfc-daemons.slice"},
		{"deb/sfcd.needrestart.conf", "etc/needrestart/conf.d/sfc.conf"},
	} {
		body, err := packaging.Files.ReadFile(p.from)
		if err != nil {
			return err
		}
		if err := data(p.to, []byte(strings.ReplaceAll(string(body), "@LIBDIR@", "/"+engineLibDir))); err != nil {
			return err
		}
	}
	// The new server may lead one day and set up the next VPS.
	for name, body := range map[string][]byte{b.list: b.raw.List, b.list + ".sig": b.raw.Sig} {
		if err := data(engineLibDir+"/release/"+name, body); err != nil {
			return err
		}
	}
	if err := mkdir("usr/bin"); err != nil {
		return err
	}
	if err := t.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "usr/bin/sfcd", Linkname: "../lib/sfc/bin/sfcd", ModTime: now}); err != nil {
		return err
	}
	list := []byte(sums.String())
	if err := t.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: engineSums, Mode: 0o644, Size: int64(len(list)), ModTime: now}); err != nil {
		return err
	}
	if _, err := t.Write(list); err != nil {
		return err
	}
	if err := t.Close(); err != nil {
		return err
	}
	return z.Close()
}

// vpsEngineUnpack is the shell that takes the bundle from stdin ("$1" is a
// file when set) and puts it under root, only after every digest matched. A
// server's own /usr/local/bin/sfcd and sfcd unit, left by an earlier setup
// without the engine, give way to the package layout.
func vpsEngineUnpack(root, from string) string {
	return "set -e; umask 022; r=" + root + "; d=$r/var/lib/sfc-engine.new; rm -rf $d; mkdir -p $d; tar -xzf " + from + " -C $d; " +
		"(cd $d && sha256sum -c --quiet " + engineSums + " >&2); rm $d/" + engineSums + "; " +
		"(cd $d && tar -cf - .) | tar -xf - -C ${r:-/} --no-overwrite-dir; rm -rf $d; " +
		"rm -f $r/usr/local/bin/sfcd $r/etc/systemd/system/sfcd.service; " +
		"mkdir -p $r/etc/sfc $r/var/lib/sfc; chmod 700 $r/var/lib/sfc"
}

// vpsEngineUnpackScript is the unpacking of the file the install script took.
var vpsEngineUnpackScript = vpsEngineUnpack("", "/var/lib/sfc-engine.tgz")

// vpsPackagedCommand says whether the server has the sfcd package, whose
// files the leader must not replace.
const vpsPackagedCommand = `dpkg-query -W -f='${Status}' sfcd 2>/dev/null || true`

const vpsHasPackage = "the server already has the sfcd package"

// vpsSSHEngine puts the bundle on the server over SSH. An error that is not
// errVPSNoEngine is retried; errVPSNoEngine carries why sfcd alone is sent.
var errVPSNoEngine = errors.New("no container engine")

func noEngine(why string) error { return fmt.Errorf("%w: %s", errVPSNoEngine, why) }

func vpsSSHEngine(ctx context.Context, sh vpsShell, source engineSource) error {
	out, err := sh.Run(ctx, vpsPackagedCommand, nil)
	if err != nil {
		return err
	}
	if strings.Contains(string(out), "install ok installed") {
		return noEngine(vpsHasPackage)
	}
	out, err = sh.Run(ctx, "uname -m", nil)
	if err != nil {
		return err
	}
	if arch := map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[strings.TrimSpace(string(out))]; arch != source.arch {
		return noEngine("the server's architecture " + strings.TrimSpace(string(out)) + " is not this leader's " + source.arch)
	}
	bundle, err := source.open(ctx)
	if err != nil {
		return noEngine(err.Error())
	}
	defer bundle.Close()
	r, w := io.Pipe()
	sent := make(chan error, 1)
	go func() {
		err := bundle.writeTo(w)
		_ = w.CloseWithError(err)
		sent <- err
	}()
	_, err = sh.Run(ctx, vpsEngineUnpack("", "-"), r)
	_ = r.CloseWithError(errors.New("closed"))
	if werr := <-sent; err == nil {
		err = werr
	}
	if err != nil {
		return fmt.Errorf("send the engine: %w", err)
	}
	return nil
}

// noteEngine keeps, on this leader only, why a server got sfcd without the
// engine ("" clears it); sfcli vps status shows it.
func (r *Runtime) noteEngine(server, why string) {
	r.vps.engineMu.Lock()
	defer r.vps.engineMu.Unlock()
	if why == "" {
		delete(r.vps.engineNotes, server)
		return
	}
	if r.vps.engineNotes == nil {
		r.vps.engineNotes = map[string]string{}
	}
	if r.vps.engineNotes[server] != why {
		logsub.Warnf(logsub.Members, "vps: %s: only sfcd is set up, without the container engine: %s", server, why)
	}
	r.vps.engineNotes[server] = why
}

func (r *Runtime) engineNotes() map[string]string {
	r.vps.engineMu.Lock()
	defer r.vps.engineMu.Unlock()
	if len(r.vps.engineNotes) == 0 {
		return nil
	}
	out := make(map[string]string, len(r.vps.engineNotes))
	for k, v := range r.vps.engineNotes {
		out[k] = v
	}
	return out
}

// engineNoteInput is "vps-engine-note": the server that answered a new VPS
// tells the leader, which keeps the note.
type engineNoteInput struct {
	Server string `json:"server"`
	Why    string `json:"why"`
}

const maxEngineNote = 512

func (r *Runtime) reportEngineNote(ctx context.Context, server, why string) {
	why = why[:min(len(why), maxEngineNote)]
	raw, err := json.Marshal(engineNoteInput{Server: server, Why: why})
	if err == nil {
		var reply cluster.ManagementReply
		if reply, err = r.appCall(ctx, "vps-engine-note", raw); err == nil && reply.Code != "ok" {
			err = errors.New(reply.Code)
		}
	}
	if err != nil && why != "" {
		logsub.Warnf(logsub.Members, "vps: %s: only sfcd is set up, without the container engine: %s (the leader was not told: %v)", server, why, err)
	}
}

// nodeReadVPSEngineNote keeps a member's note in this leader's memory, for
// a server it is setting up.
func (r *Runtime) nodeReadVPSEngineNote(_ context.Context, _, _ string, input []byte, v cluster.View) (json.RawMessage, error) {
	if !r.Engine().IsLeader() {
		return nil, sfcp.ErrAdmission
	}
	var q engineNoteInput
	if err := json.Unmarshal(input, &q); err != nil || len(q.Why) > maxEngineNote || !r.installingVPS(v, q.Server) {
		return nil, errors.New("invalid engine note")
	}
	r.noteEngine(q.Server, q.Why)
	return json.RawMessage("{}"), nil
}

func (r *Runtime) installingVPS(v cluster.View, name string) bool {
	if catalog, err := r.controlPolicy.VPS(v.State); err == nil {
		if s, ok := catalog.Server(nodeid.Name(name)); ok && s.Phase == control.VPSInstalling {
			return true
		}
	}
	owned, err := r.controlPolicy.OwnedVPS(v.State)
	if err != nil {
		return false
	}
	s, ok := owned.Server(nodeid.Name(name))
	return ok && s.Phase == control.OwnedInstalling
}
