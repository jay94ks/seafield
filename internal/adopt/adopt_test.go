// SPDX-License-Identifier: Apache-2.0

package adopt

import (
	"crypto/ed25519"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type fakeProbe struct {
	exists, locked bool
	lockMissing    bool
	rootErr        error
	live           map[string]bool
	sockErr        error
}

func (f fakeProbe) RootState(string) (RootInfo, error) {
	i := RootInfo{Exists: f.exists, LockMissing: f.lockMissing}
	if f.locked {
		i.Held = "node.lock"
	}
	return i, f.rootErr
}
func (f fakeProbe) SocketLive(p string) (bool, error) { return f.live[p], f.sockErr }

var self = Self{Root: "/var/lib/sfc", Sockets: []string{"/run/sfcdp.sock"}}
var bind = Binding{Cluster: [32]byte{7}, ExportDigest: [32]byte{8}}

func key(t *testing.T) (ed25519.PrivateKey, [32]byte) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var n [32]byte
	copy(n[:], pub)
	return priv, n
}

func TestStoppedProofTable(t *testing.T) {
	priv, node := key(t)
	socks := []string{"/run/a.sock", "/run/b.sock"}
	cases := []struct {
		name    string
		p       fakeProbe
		verdict string
		reason  string
	}{
		{"stopped", fakeProbe{exists: true}, VerdictOK, ""},
		{"root locked", fakeProbe{exists: true, locked: true}, VerdictRefused, ReasonRunning},
		{"socket answers", fakeProbe{exists: true, live: map[string]bool{"/run/b.sock": true}}, VerdictRefused, ReasonRunning},
		{"lock file unlinked: no proof", fakeProbe{exists: true, lockMissing: true}, VerdictRefused, ReasonUnreadable},
		{"no root", fakeProbe{}, VerdictRefused, ReasonAbsent},
		{"root unreadable", fakeProbe{exists: true, rootErr: errors.New("denied")}, VerdictRefused, ReasonUnreadable},
		{"socket unreadable", fakeProbe{exists: true, sockErr: errors.New("denied")}, VerdictRefused, ReasonUnreadable},
	}
	for _, c := range cases {
		got := ProveOldClusterStopped(c.p, Old{"/var/lib/old", socks}, self, bind, time.Unix(100, 0), priv, node)
		if got.Verdict != c.verdict || c.reason != "" && !strings.HasPrefix(got.Reason, c.reason) {
			t.Errorf("%s: %+v", c.name, got)
		}
		if err := Verify(got); err != nil {
			t.Errorf("%s: a proof does not verify: %v", c.name, err)
		}
		if again := ProveOldClusterStopped(c.p, Old{"/var/lib/old", socks}, self, bind, time.Unix(100, 0), priv, node); again.Digest() != got.Digest() {
			t.Errorf("%s: not idempotent", c.name)
		}
	}
	if got := ProveOldClusterStopped(fakeProbe{exists: true}, Old{"relative/path", nil}, self, bind, time.Now(), priv, node); got.Verdict != VerdictRefused || !strings.HasPrefix(got.Reason, ReasonUnsupported) {
		t.Fatalf("a relative root was accepted: %+v", got)
	}
}

func TestVerifyRefusesATamperedOrForgedCheck(t *testing.T) {
	priv, node := key(t)
	good := ProveOldClusterStopped(fakeProbe{exists: true}, Old{"/var/lib/old", nil}, self, bind, time.Unix(1, 0), priv, node)
	if err := Verify(good); err != nil {
		t.Fatal(err)
	}
	tamper := []func(*Check){
		func(c *Check) { c.Subject = "/other" },
		func(c *Check) { c.Observed[0] ^= 1 },
		func(c *Check) { c.At++ },
		func(c *Check) { c.Node[0] ^= 1 },
		func(c *Check) { c.Cluster[0] ^= 1 },      // replayed into another cluster
		func(c *Check) { c.ExportDigest[0] ^= 1 }, // replayed into another bundle
		func(c *Check) { c.Verdict, c.Reason = VerdictRefused, "running: x" },
	}
	for n, f := range tamper {
		c := good
		f(&c)
		if Verify(c) == nil {
			t.Errorf("tamper %d verified", n)
		}
	}
	// An ok that does not match its own value never verifies, whoever signs it.
	bad := Check{Kind: KindVolumeManaged, Subject: "v", Expect: [32]byte{1}, Observed: [32]byte{2}, Verdict: VerdictOK, At: 1}
	bad = Sign(bad, priv, node)
	if Verify(bad) == nil {
		t.Fatal("ok with different values verified")
	}
	unknown := Sign(Check{Kind: "nothing", Subject: "x", Expect: [32]byte{1}, Observed: [32]byte{1}, At: 1}, priv, node)
	if Verify(unknown) == nil {
		t.Fatal("an unknown kind verified")
	}
	// Sign decides the verdict from Expect and Observed.
	for _, c := range []struct {
		exp, obs [32]byte
		want     string
	}{{[32]byte{1}, [32]byte{1}, VerdictOK}, {[32]byte{1}, [32]byte{}, VerdictRefused}, {[32]byte{1}, [32]byte{2}, VerdictRefused}, {[32]byte{}, [32]byte{}, VerdictRefused}} {
		got := Sign(Check{Kind: KindCertificate, Subject: "c", Expect: c.exp, Observed: c.obs, At: 1}, priv, node)
		if got.Verdict != c.want || Verify(got) != nil {
			t.Errorf("%v %v: %+v", c.exp[0], c.obs[0], got)
		}
	}
}

// The real probe against a real root and socket: a held node.lock and a
// listening socket each mean running; a stale socket file does not.
func TestOSProbeSeesALockAndASocket(t *testing.T) {
	root := t.TempDir()
	if i, err := (OSProbe{}).RootState(root); err != nil || !i.Exists || i.Held != "" || !i.LockMissing {
		t.Fatalf("a root with no lock file: %+v %v", i, err)
	}
	if i, _ := (OSProbe{}).RootState(filepath.Join(root, "missing")); i.Exists {
		t.Fatal("a missing root exists")
	}
	f, err := os.OpenFile(filepath.Join(root, "node.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if i, err := (OSProbe{}).RootState(root); err != nil || i.Held != "" || i.LockMissing {
		t.Fatalf("a free lock reported held: %+v %v", i, err)
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if i, err := (OSProbe{}).RootState(root); err != nil || i.Held != "node.lock" {
		t.Fatalf("a held lock reported free: %+v %v", i, err)
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(root, "s.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	if live, err := (OSProbe{}).SocketLive(sock); err != nil || !live {
		t.Fatalf("a listening socket: %v %v", live, err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = l.Close() // the file stays, nobody listens: a stale socket
	if live, err := (OSProbe{}).SocketLive(sock); err != nil || live {
		t.Fatalf("a stale socket file reported live: %v %v", live, err)
	}
	if live, err := (OSProbe{}).SocketLive(filepath.Join(root, "none.sock")); err != nil || live {
		t.Fatalf("a missing socket: %v %v", live, err)
	}
}

// The cutover layout: the new daemon runs on the node with its own root,
// lock and socket; the old cluster's root was moved aside. The new daemon's
// own lock and socket never make the proof refuse, and the old root's lock
// does.
func TestTheNewDaemonOnTheSameNodeDoesNotCountAsTheOldCluster(t *testing.T) {
	priv, node := key(t)
	newRoot, oldRoot := t.TempDir(), t.TempDir()
	newLock, err := os.OpenFile(filepath.Join(newRoot, "node.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer newLock.Close()
	if err = unix.Flock(int(newLock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	newSock := filepath.Join(newRoot, "new.sock")
	l, err := net.Listen("unix", newSock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err = os.WriteFile(filepath.Join(oldRoot, "node.lock"), nil, 0o600); err != nil { // the old daemon ran and stopped
		t.Fatal(err)
	}
	me := Self{Root: newRoot, Sockets: []string{newSock}}
	// The old root is aside and free; the old socket path is the new daemon's
	// own, so a live answer there is not the old cluster.
	got := ProveOldClusterStopped(OSProbe{}, Old{oldRoot, []string{newSock}}, me, bind, time.Unix(1, 0), priv, node)
	if got.Verdict != VerdictOK {
		t.Fatalf("the new daemon's own lock and socket refused the proof: %+v", got)
	}
	// The same live socket named as the old cluster's, not as this daemon's own, refuses.
	got = ProveOldClusterStopped(OSProbe{}, Old{oldRoot, []string{newSock}}, Self{Root: newRoot}, bind, time.Unix(1, 0), priv, node)
	if got.Verdict != VerdictRefused || !strings.HasPrefix(got.Reason, ReasonRunning) {
		t.Fatalf("a live old socket did not refuse: %+v", got)
	}
	// The old root still locked by the old daemon refuses, whatever the new one does.
	oldLock, err := os.OpenFile(filepath.Join(oldRoot, "node.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer oldLock.Close()
	if err = unix.Flock(int(oldLock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if got = ProveOldClusterStopped(OSProbe{}, Old{oldRoot, nil}, me, bind, time.Unix(1, 0), priv, node); got.Verdict != VerdictRefused || !strings.HasPrefix(got.Reason, ReasonRunning) {
		t.Fatalf("the old root's lock did not refuse: %+v", got)
	}
	// Naming the new daemon's own root as the old one is a layout mistake, never a pass.
	if got = ProveOldClusterStopped(OSProbe{}, Old{newRoot, nil}, me, bind, time.Unix(1, 0), priv, node); got.Verdict != VerdictRefused || !strings.HasPrefix(got.Reason, ReasonUnsupported) {
		t.Fatalf("the old root equal to the new one passed: %+v", got)
	}
}

// A daemon's node.lock unlinked while it runs does not make the proof pass:
// the lock file is gone, and the bbolt database it still holds says running.
func TestLockHeldThenUnlinkedTheProofDoesNotPass(t *testing.T) {
	priv, node := key(t)
	old := t.TempDir()
	if err := os.MkdirAll(filepath.Join(old, "control"), 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(old, "node.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	db, err := os.OpenFile(filepath.Join(old, "control", "fsm.db"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = unix.Flock(int(db.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(old, "node.lock")); err != nil {
		t.Fatal(err)
	}
	got := ProveOldClusterStopped(OSProbe{}, Old{old, nil}, Self{Root: t.TempDir()}, bind, time.Unix(1, 0), priv, node)
	if got.Verdict != VerdictRefused || !strings.HasPrefix(got.Reason, ReasonRunning) || !strings.Contains(got.Reason, "fsm.db") {
		t.Fatalf("a running daemon with its lock file unlinked passed: %+v", got)
	}
	// Even with the database closed, a missing lock file is no proof.
	_ = unix.Flock(int(db.Fd()), unix.LOCK_UN)
	got = ProveOldClusterStopped(OSProbe{}, Old{old, nil}, Self{Root: t.TempDir()}, bind, time.Unix(1, 0), priv, node)
	if got.Verdict != VerdictRefused || !strings.HasPrefix(got.Reason, ReasonUnreadable) {
		t.Fatalf("a missing node.lock passed: %+v", got)
	}
}

// A symlink to the new daemon's root is the new root.
func TestAnOldRootThatIsASymlinkToTheNewRootIsRefused(t *testing.T) {
	priv, node := key(t)
	newRoot := t.TempDir()
	link := filepath.Join(t.TempDir(), "old")
	if err := os.Symlink(newRoot, link); err != nil {
		t.Fatal(err)
	}
	got := ProveOldClusterStopped(OSProbe{}, Old{link, nil}, Self{Root: newRoot}, bind, time.Unix(1, 0), priv, node)
	if got.Verdict != VerdictRefused || !strings.HasPrefix(got.Reason, ReasonUnsupported) {
		t.Fatalf("a symlinked root passed: %+v", got)
	}
}

// A stop proof carries the sockets it asked about, sorted and without
// duplicates, signed with the verdict and bound into what it expects, so a
// proof for one list is not a proof for another and the list cannot be swapped.
func TestStopProofSignsTheSocketsItAskedAbout(t *testing.T) {
	priv, node := key(t)
	prove := func(socks ...string) Check {
		return ProveOldClusterStopped(fakeProbe{exists: true}, Old{"/var/lib/old", socks}, self, bind, time.Unix(100, 0), priv, node)
	}
	got := prove("/run/b.sock", "/run/a.sock", "/run/b.sock")
	if got.Verdict != VerdictOK || Verify(got) != nil {
		t.Fatalf("%+v", got)
	}
	if want := []string{"/run/a.sock", "/run/b.sock"}; !slices.Equal(got.Sockets, want) {
		t.Fatalf("sockets %v, want %v", got.Sockets, want)
	}
	if got.Expect != StoppedValue("/var/lib/old", "/run/b.sock", "/run/a.sock") || got.Expect == StoppedValue("/var/lib/old") {
		t.Fatal("the expectation does not follow the sockets asked about")
	}
	// Swapping the list after signing breaks the signature.
	swapped := got
	swapped.Sockets = []string{"/run/other.sock"}
	if Verify(swapped) == nil {
		t.Fatal("a proof with swapped sockets verifies")
	}
	// A proof asked about no sockets is a different statement.
	none := prove()
	if none.Expect == got.Expect || len(none.Sockets) != 0 {
		t.Fatal("a proof for no sockets equals one for two")
	}
	// A socket that answers refuses it, whatever else was asked.
	live := ProveOldClusterStopped(fakeProbe{exists: true, live: map[string]bool{"/run/a.sock": true}}, Old{"/var/lib/old", []string{"/run/a.sock"}}, self, bind, time.Unix(100, 0), priv, node)
	if live.Verdict != VerdictRefused || !strings.HasPrefix(live.Reason, ReasonRunning) {
		t.Fatalf("%+v", live)
	}
}
