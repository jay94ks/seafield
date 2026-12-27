// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"
)

type fakeShell struct {
	commands []string
	stdin    []string
	out      map[string]string
	fail     string
}

func (f *fakeShell) Run(_ context.Context, command string, stdin io.Reader) ([]byte, error) {
	f.commands = append(f.commands, command)
	in := ""
	if stdin != nil {
		b, _ := io.ReadAll(stdin)
		in = string(b)
	}
	f.stdin = append(f.stdin, in)
	if f.fail != "" && strings.Contains(command, f.fail) {
		return nil, errors.New("exit 1")
	}
	for k, v := range f.out {
		if strings.Contains(command, k) {
			return []byte(v), nil
		}
	}
	return nil, nil
}
func (f *fakeShell) Close() error { return nil }

func TestVPSSSHInstallAndJoin(t *testing.T) {
	key := strings.Repeat("ab", 32)
	build := control.VPSBuild{OS: "linux", Arch: "amd64", SHA256: [32]byte{0xaa}}
	sh := &fakeShell{out: map[string]string{"identity": key + "\n"}}
	got, err := vpsSSHInstall(context.Background(), sh, strings.NewReader("BINARY"), build)
	if err != nil || got != key || sh.stdin[0] != "BINARY" || !strings.Contains(sh.commands[0], "aa00000000") || !strings.Contains(sh.commands[0], "sha256sum -c") {
		t.Fatalf("install = %q %v %q", got, err, sh.commands)
	}
	if !strings.Contains(sh.commands[1], "identity show") || !strings.Contains(sh.commands[1], "identity create") {
		t.Fatal("identity must be reused on retry", sh.commands[1])
	}
	if _, err := vpsSSHInstall(context.Background(), &fakeShell{out: map[string]string{"identity": "garbage"}}, strings.NewReader(""), build); err == nil {
		t.Fatal("bad identity output accepted")
	}
	if _, err := vpsSSHInstall(context.Background(), &fakeShell{fail: "sha256sum"}, strings.NewReader(""), build); err == nil {
		t.Fatal("checksum failure ignored")
	}

	sourceKey := ed25519.NewKeyFromSeed(make([]byte, 32))
	sourceHex := hex.EncodeToString(sourceKey.Public().(ed25519.PublicKey))
	genesis := config.Peer{ID: "node-a", Key: sourceHex, Endpoint: "192.0.2.1:7443", Voter: true}
	inv := &membership.Invitation{Schema: 1, Cluster: [32]byte{1}, Admin: [32]byte{2}, Genesis: genesis, Source: genesis, Target: config.Peer{ID: "edge-1", Key: key, Endpoint: "203.0.113.9:7443"},
		JoinID: "vps-x", ApprovalRevision: 2, MinimumIndex: 1}
	inv.Signature = ed25519.Sign(sourceKey, membership.InvitationBytes(*inv))
	sh = &fakeShell{}
	if _, err := vpsSSHJoin(context.Background(), sh, "edge-1", inv); err != nil {
		t.Fatal(err)
	}
	// node.yaml is written, and the engine started, before the join.
	setup, joined := -1, -1
	for i, c := range sh.commands {
		if strings.Contains(c, "systemctl start sfed") {
			setup = i
		}
		if strings.Contains(c, "join --cluster") {
			joined = i
		}
	}
	if setup < 0 || setup > joined {
		t.Fatal("order", setup, joined)
	}
	why, err := vpsSSHJoin(context.Background(), &fakeShell{out: map[string]string{"systemctl start sfed": "sfc-no-engine=runc is missing\n"}}, "edge-1", inv)
	if err != nil || why != "the engine did not start on the server: runc is missing" {
		t.Fatal(why, err)
	}
	all := strings.Join(append(sh.stdin, sh.commands...), "\n")
	if !strings.Contains(all, "dial: false") || !strings.Contains(all, `listen: "203.0.113.9:7443"`) || !strings.Contains(all, `bind: "0.0.0.0:7443"`) || !strings.Contains(all, "ExecStart=/usr/local/bin/sfcd") {
		t.Fatal("files", all)
	}
	// Only failing to start the service fails the step; it carries the
	// server's input firewall rules (read only).
	failing := &fakeShell{fail: "join --cluster", out: map[string]string{"nft list": "-P INPUT ACCEPT\n-A INPUT -p udp --dport 7443 -j DROP\n"}}
	if _, err := vpsSSHJoin(context.Background(), failing, "edge-1", inv); err == nil || !strings.Contains(err.Error(), "server input firewall: -P INPUT ACCEPT | -A INPUT -p udp --dport 7443 -j DROP") {
		t.Fatal("firewall note", err)
	}
	// A join that did not finish is not a failure: sfcd was started and
	// resumes it with no deadline (vps1 2026-12-10).
	if _, err := vpsSSHJoin(context.Background(), &fakeShell{out: map[string]string{"join --cluster": "sfc-join-exit=4\n== join exit 4\n"}}, "edge-1", inv); err != nil {
		t.Fatal("unfinished join failed the step", err)
	}
	last := ""
	for _, c := range sh.commands {
		if strings.Contains(c, "join --cluster") {
			last = c
		}
	}
	if !strings.Contains(last, "join --cluster 0100") || !strings.Contains(last, "--source-public-key "+sourceHex) || !strings.Contains(last, "--timeout 1m ") {
		t.Fatal("join", last)
	}
	// The service is enabled and started whatever the join said: the join
	// command never ends the script.
	join, after, ok := strings.Cut(last, "|| rc=$?;")
	if !ok || strings.Contains(join, "exit") || !strings.Contains(after, vpsEnable+"; echo sfc-join-exit=$rc;") || strings.Contains(after, "; exit") {
		t.Fatal("sfcd must start regardless of the join", last)
	}
	// Its output stays on the server for 'sfcli vps logs'.
	if !strings.Contains(last, "chmod 600 /var/log/sfc-join.log;") || !strings.Contains(last, ">> /var/log/sfc-join.log 2>&1 || rc=$?;") || !strings.HasSuffix(last, "tail -n 3 /var/log/sfc-join.log") {
		t.Fatal("join output file", last)
	}
	if !strings.Contains(all, "Restart=on-failure\nRestartSec=10\n") {
		t.Fatal("unit restarts calmly", all)
	}
	if vpsJoinExitCode([]byte("x\nsfc-join-exit=0\n")) != "0" || vpsJoinExitCode([]byte("nothing")) != "?" {
		t.Fatal("exit code line")
	}
	if !vpsServiceActive(context.Background(), &fakeShell{out: map[string]string{"is-active": "active\n"}}) || vpsServiceActive(context.Background(), &fakeShell{out: map[string]string{"is-active": "inactive\n"}}) {
		t.Fatal("service active")
	}
}

func TestVPSSSHPending(t *testing.T) {
	s := control.VPSServer{Phase: control.VPSInstalling}
	if !vpsSSHPending(s, membership.Entry{}, false) {
		t.Fatal("not enrolled yet")
	}
	if vpsSSHPending(s, membership.Entry{Phase: membership.Invited}, true) {
		t.Fatal("waits for the invitation")
	}
	s.Invitation = &membership.Invitation{}
	if !vpsSSHPending(s, membership.Entry{Phase: membership.Invited}, true) || vpsSSHPending(s, membership.Entry{Phase: membership.Learner}, true) {
		t.Fatal("join once invited, stop once joined")
	}
	s.Script = "S1"
	if vpsSSHPending(s, membership.Entry{}, false) {
		t.Fatal("a scripted server enrolls itself")
	}
}

func TestVPSHostKeyPinnedAfterFirstContact(t *testing.T) {
	a, _ := ssh.NewPublicKey(ed25519.NewKeyFromSeed(make([]byte, 32)).Public())
	b, _ := ssh.NewPublicKey(ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, 32)).Public())
	var seen []byte
	if err := vpsHostKeyCheck(nil, &seen)("", nil, a); err != nil || !bytes.Equal(seen, a.Marshal()) {
		t.Fatal("first contact", err)
	}
	if err := vpsHostKeyCheck(seen, new([]byte))("", nil, a); err != nil {
		t.Fatal("same key refused", err)
	}
	if err := vpsHostKeyCheck(seen, new([]byte))("", nil, b); !errors.Is(err, errVPSHostKey) {
		t.Fatal("changed key accepted", err)
	}
}

// iwinv's Ubuntu images must keep their network packages as they are: the
// SSH installer refuses every package removal and any install of a
// protected package, and the commands it does send do neither.
func TestVPSSSHNeverRemovesPackages(t *testing.T) {
	for _, c := range []string{"apt-get autoremove -y", "set -e; apt autoremove", "apt-get -y remove docker.io", "apt purge iproute2", "apt-get remove --purge isc-dhcp-client", "dpkg -r initscripts", "dpkg --purge systemd-resolved", "true && apt-get autopurge"} {
		if !vpsRemovesPackages(c) {
			t.Fatal("removal not refused", c)
		}
	}
	for _, c := range []string{"apt-get install -y isc-dhcp-client", "apt install dhcpcd-base", "apt-get -y --reinstall install systemd-networkd"} {
		if !vpsInstallsProtected(c) {
			t.Fatal("protected install not refused", c)
		}
	}
	if vpsInstallsProtected("apt-get install -y curl") || vpsRemovesPackages("apt-get install -y curl") {
		t.Fatal("ordinary install refused")
	}
	key := strings.Repeat("ab", 32)
	sh := &fakeShell{out: map[string]string{"identity": key + "\n"}}
	if _, err := vpsSSHInstall(context.Background(), sh, strings.NewReader("BINARY"), control.VPSBuild{OS: "linux", Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range sh.commands {
		if vpsRemovesPackages(c) || vpsInstallsProtected(c) {
			t.Fatal("installer command changes packages", c)
		}
	}
	// The guard sits in the real shell, before any SSH session opens.
	if _, err := (sshShell{}).Run(context.Background(), "apt-get autoremove -y", nil); err == nil {
		t.Fatal("real shell sent a removal")
	}
}

func TestVPSSetupKeyOneLineOneNameSevenDays(t *testing.T) {
	mem := newVPSSSHMemory()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	if _, ok := mem.placedSetupKey("a/1", now); ok {
		t.Fatal("placed before any key")
	}
	key, line, err := mem.setupKey("a/1", "192.0.2.1", now)
	if err != nil {
		t.Fatal(err)
	}
	// The line is the key and the name only: the expiry is kept by sfcd.
	if !strings.HasPrefix(line, "ssh-ed25519 ") || !strings.HasSuffix(line, " "+vpsSetupKeyName) || strings.Contains(line, "expiry") {
		t.Fatalf("line = %q", line)
	}
	if _, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(line)); err != nil || comment != vpsSetupKeyName {
		t.Fatal(comment, err)
	}
	// Each setup connection extends the same key.
	again, _, _ := mem.setupKey("a/1", "192.0.2.1", now.Add(time.Hour))
	if !again.Equal(key) || !mem.setupKeys["a/1"].Expiry.Until.Equal(now.Add(time.Hour+vpsSetupKeyLife)) {
		t.Fatal("not extended", mem.setupKeys["a/1"].Expiry)
	}
	end := now.Add(time.Hour + vpsSetupKeyLife)
	if _, ok := mem.placedSetupKey("a/1", end); ok {
		t.Fatal("expired key still placed")
	}
	if got := mem.expiredSetupKeys(end); len(got) != 1 || got[0] != "a/1" {
		t.Fatal("expired", got)
	}
	// An expired key is never extended: a new one replaces it.
	if fresh, _, _ := mem.setupKey("a/1", "192.0.2.1", end); fresh.Equal(key) {
		t.Fatal("expired key reused")
	}
}

func TestVPSExpiredSetupKeyIsRemovedThenForgotten(t *testing.T) {
	mem := newVPSSSHMemory()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	key, _, _ := mem.setupKey("a/1", "192.0.2.1", now)
	mem.setupKey("b/2", "192.0.2.2", now)
	tried := map[string]time.Time{}
	sh := &fakeShell{}
	var dialed []string
	dial := func(_ context.Context, address string, login vpsLogin, _ []byte) (vpsShell, []byte, error) {
		dialed = append(dialed, address)
		if address == "192.0.2.2:22" {
			return nil, nil, errors.New("no route")
		}
		if !login.Key.Equal(key) || login.Password != "" {
			t.Fatal("sweep did not log in with the setup key itself")
		}
		return sh, nil, nil
	}
	sweepSetupKeys(context.Background(), mem, tried, now.Add(vpsSetupKeyLife-time.Second), dial)
	if len(dialed) != 0 {
		t.Fatal("swept before expiry", dialed)
	}
	end := now.Add(vpsSetupKeyLife)
	sweepSetupKeys(context.Background(), mem, tried, end, dial)
	if len(sh.commands) != 1 || !strings.Contains(sh.commands[0], "grep -v ' "+vpsSetupKeyName+"$'") {
		t.Fatal("not removed", sh.commands)
	}
	if _, ok := mem.setupKeys["a/1"]; ok {
		t.Fatal("removed key not forgotten")
	}
	if _, ok := mem.setupKeys["b/2"]; !ok {
		t.Fatal("unreachable server's key forgotten at once")
	}
	sweepSetupKeys(context.Background(), mem, tried, end.Add(vpsSetupSweepGrace+time.Second), dial)
	if _, ok := mem.setupKeys["b/2"]; ok {
		t.Fatal("unreachable server's key kept past the grace")
	}
}

func TestVPSSetupKeyGoesOnStdinAndOnlyItsLineIsTouched(t *testing.T) {
	sh := &fakeShell{}
	line := `expiry-time="20261209120000Z" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIexample ` + vpsSetupKeyName
	if err := vpsPutSetupKey(context.Background(), sh, line); err != nil {
		t.Fatal(err)
	}
	if err := vpsDropSetupKey(context.Background(), sh); err != nil {
		t.Fatal(err)
	}
	if len(sh.commands) != 2 || strings.Contains(sh.commands[0], "AAAA") || sh.stdin[0] != line {
		t.Fatalf("commands = %q stdin = %q", sh.commands, sh.stdin)
	}
	for _, c := range sh.commands {
		if !strings.Contains(c, vpsSetupKeyFile) || !strings.Contains(c, "grep -v ' "+vpsSetupKeyName+"$'") {
			t.Fatalf("command does not keep other lines: %q", c)
		}
	}
}

func TestVPSStderrTail(t *testing.T) {
	got := vpsStderrTail([]byte("one\ntwo\n\nthree\x1b[0m\nfour: join: context deadline exceeded\n"), 3, 512)
	if got != "two | three [0m | four: join: context deadline exceeded" {
		t.Fatalf("%q", got)
	}
	if vpsStderrTail(nil, 3, 512) != "" || len([]rune(vpsStderrTail(bytes.Repeat([]byte("가"), 2000), 3, 512))) != 512 {
		t.Fatal("empty or long")
	}
	// The stderr buffer keeps the end, where the cause is.
	var b bytes.Buffer
	w := &tailBuffer{b: &b, n: 8}
	_, _ = w.Write([]byte("0123456789"))
	_, _ = w.Write([]byte("ab"))
	if b.String() != "456789ab" {
		t.Fatalf("tail %q", b.String())
	}
}

// The state root must be private (sfcd join refuses a 0755 one: lab
// 2026-12-03 "invalid, missing or conflicting explicit node installation").
func TestVPSSSHInstallMakesStateRootPrivate(t *testing.T) {
	sh := &fakeShell{out: map[string]string{"identity": strings.Repeat("ab", 32) + "\n"}}
	if _, err := vpsSSHInstall(context.Background(), sh, strings.NewReader(""), control.VPSBuild{}); err != nil || !strings.Contains(sh.commands[0], "chmod 700 /var/lib/sfc") {
		t.Fatal(err, sh.commands)
	}
}

// The UDP probe passes when the packet arrives or sfcd already holds the
// port, goes on without a tool, and fails when nothing arrives.
func TestVPSProbeUDP(t *testing.T) {
	ctx := context.Background()
	for out, ok := range map[string]bool{"BUSY\n": true, "NOTOOL\n": true, "": false} {
		if err := vpsProbeUDP(ctx, &fakeShell{out: map[string]string{"socket": out}}, "127.0.0.1:7443"); (err == nil) != ok {
			t.Fatalf("%q: %v", out, err)
		}
	}
	if err := vpsProbeUDP(ctx, &fakeShell{fail: "socket"}, "127.0.0.1:7443"); err == nil {
		t.Fatal("probe command failure ignored")
	}
}

type goneMembers map[string]bool // name → gone

func (g goneMembers) Entry(id string) (membership.Entry, bool) {
	_, ok := g[id]
	return membership.Entry{Phase: membership.Ready}, ok
}
func (g goneMembers) Gone(id string) bool { return g[id] }

// lab 2026-12-03: a new VPS under a removed node's name (iwtest1) sat in
// installing; the removed node's ready entry counted as joined, so the
// SSH install never started.
func TestVPSMemberSkipsARemovedNode(t *testing.T) {
	members := goneMembers{"old": true, "live": false}
	if _, ok := vpsMember(members, "old"); ok {
		t.Fatal("a removed node's entry counts as the VPS server's")
	}
	if _, ok := vpsMember(members, "live"); !ok {
		t.Fatal("a current member is not found")
	}
	s := control.VPSServer{Name: "old", Phase: control.VPSInstalling}
	if e, ok := vpsMember(members, "old"); !vpsSSHPending(s, e, ok) {
		t.Fatal("no SSH install for a new server under a removed name")
	}
}

// The vps-enroll peer names the server and leaves the id to the cluster
// (control refuses a report whose peer carries an id or another name):
// every SSH install was refused after the node id change because this
// path still sent the name as the id (lab iwtest1 2026-12-03).
func TestVPSEnrollPeerNamesTheServerWithoutAnID(t *testing.T) {
	p := vpsEnrollPeer("iwtest1", strings.Repeat("ab", 32), "49.247.190.64:7443")
	if p.ID != "" || p.Name != "iwtest1" || p.Key != strings.Repeat("ab", 32) || p.Endpoint != "49.247.190.64:7443" || p.Voter {
		t.Fatalf("%+v", p)
	}
}
