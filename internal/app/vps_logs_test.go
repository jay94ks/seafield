// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// A log read runs only the two read-only commands and returns their output.
func TestVPSJournalReadsStateAndLog(t *testing.T) {
	sh := &fakeShell{out: map[string]string{"is-active": "activating\n", "journalctl": "line 1\nline 2\n", "pgrep": "123 sfcd --config /etc/sfc/node.yaml join\n", "sfc-join.log": "== t sfcd join\nError: join request: x\n"}}
	got := readVPSJournal(context.Background(), sh, control.VPSLogsQuery{Name: "iwtest1", Lines: 50}, control.VPSLogs{Name: "iwtest1"})
	if got.Error != "" || got.Active != "activating" || got.Journal != "line 1\nline 2\n" || got.Truncated ||
		got.Processes != "123 sfcd --config /etc/sfc/node.yaml join" || got.JoinLog != "== t sfcd join\nError: join request: x\n" {
		t.Fatalf("logs = %+v", got)
	}
	if len(sh.commands) != 4 || !strings.HasPrefix(sh.commands[0], "systemctl is-active sfcd") || !strings.Contains(sh.commands[1], "journalctl -u sfcd --no-pager -o short-iso -n 50") ||
		!strings.HasPrefix(sh.commands[2], "pgrep -a sfcd") || !strings.Contains(sh.commands[3], "tail -c 16384 /var/log/sfc-join.log") {
		t.Fatalf("commands = %q", sh.commands)
	}
	for _, c := range sh.commands {
		if vpsRemovesPackages(c) || vpsInstallsProtected(c) {
			t.Fatalf("%q changes packages", c)
		}
	}
}

// A long log keeps its end, from a whole line, within the byte bound.
func TestVPSJournalKeepsTheEnd(t *testing.T) {
	long := strings.Repeat("an older line of the journal\n", control.VPSLogsMaxBytes/28+10) + "the last line\n"
	sh := &fakeShell{out: map[string]string{"journalctl": long}}
	got := readVPSJournal(context.Background(), sh, control.VPSLogsQuery{Name: "a", Lines: 1000}, control.VPSLogs{Name: "a"})
	if !got.Truncated || len(got.Journal) > control.VPSLogsMaxBytes || !strings.HasSuffix(got.Journal, "the last line\n") || !strings.HasPrefix(got.Journal, "an older line") {
		t.Fatalf("truncated=%v len=%d head=%q", got.Truncated, len(got.Journal), got.Journal[:min(40, len(got.Journal))])
	}
}

// A failed command is the reason, with nothing else filled.
func TestVPSJournalSaysWhyItFailed(t *testing.T) {
	sh := &fakeShell{fail: "journalctl"}
	got := readVPSJournal(context.Background(), sh, control.VPSLogsQuery{Name: "a", Lines: 10}, control.VPSLogs{Name: "a"})
	if !strings.HasPrefix(got.Error, "journalctl: ") || got.Journal != "" {
		t.Fatalf("logs = %+v", got)
	}
}

// A log read of a managed server uses the setup key the leader placed and
// never makes or extends one.
func TestVPSLogLoginBorrowsThePlacedSetupKey(t *testing.T) {
	var r Runtime
	mem := newVPSSSHMemory()
	now := time.Now()
	key, _, err := mem.setupKey("a/1", "1", now)
	if err != nil {
		t.Fatal(err)
	}
	before := mem.setupKeys["a/1"]
	login, err := r.vpsLogLogin(context.Background(), control.VPSAccount{}, vpsTarget{Name: "a", PublicIP: "1", Managed: true}, mem, "a/1")
	if err != nil || !login.Key.Equal(key) || login.Setup != "" || login.Password != "" {
		t.Fatalf("login = %v %v", login.Key != nil, err)
	}
	if after := mem.setupKeys["a/1"]; !after.Key.Equal(before.Key) || after.Expiry != before.Expiry || len(mem.setupKeys) != 1 {
		t.Fatal("the setup key changed")
	}
	if _, err := r.vpsLogLogin(context.Background(), control.VPSAccount{}, vpsTarget{Name: "b", PublicIP: "2", Managed: true}, mem, "b/2"); err == nil {
		t.Fatal("a server without a setup key or account needs the vendor login")
	}
	if len(mem.setupKeys) != 1 {
		t.Fatal("made a setup key")
	}
}

// The first host key a log read sees is pinned for the setup loop too; a
// later one does not replace it.
func TestVPSSSHMemoryPinsTheFirstHostKey(t *testing.T) {
	mem := newVPSSSHMemory()
	mem.pinHostKey("a/1", []byte("first"))
	mem.pinHostKey("a/1", []byte("second"))
	mem.pinHostKey("a/1", nil)
	if string(mem.hostKey("a/1")) != "first" {
		t.Fatalf("host key = %q", mem.hostKey("a/1"))
	}
}

func TestVPSLogsQueryBounds(t *testing.T) {
	for _, q := range []control.VPSLogsQuery{{Name: "a", Lines: 0}, {Name: "a", Lines: control.VPSLogsMaxLines + 1}, {Name: "", Lines: 10}, {Name: "A b", Lines: 10}} {
		if q.Valid() {
			t.Errorf("%+v is valid", q)
		}
	}
	if !(control.VPSLogsQuery{Name: "iwtest1", Lines: control.VPSLogsDefaultLines}).Valid() {
		t.Error("default refused")
	}
}

// An SSH server that accepts the connection but never answers the
// handshake ends the dial with ctx; it held the VPS loop before (iwtest1
// 2026-12-05).
func TestVPSShellDialEndsWithContext(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err == nil {
			defer c.Close()
			time.Sleep(10 * time.Second)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err = dialVPSShell(ctx, l.Addr().String(), vpsLogin{Password: "x"}, nil)
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("dial = %v after %s", err, time.Since(start))
	}
}
