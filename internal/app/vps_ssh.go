// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/expiry"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/vps"
)

// Installing over SSH (devel/design/vps-nodes.md §4) for servers created
// without a user script: the leader logs in as root with the account SSH
// key the vendor put on the server and does what the enrollment script
// would. The host key of a brand-new server cannot be known in advance, so
// the first connection trusts whatever key answers (see the design's
// remaining risks); what it could gain is a non-voter join, never a key.

const (
	vpsSSHUser  = "root"
	vpsSSHRetry = 2 * time.Minute
	// vpsSSHRetryReached paces the SSH steps of a server this leader has
	// logged in to once (Jay 2026-12-10 00:23 KST: every 10s is fine after
	// the first connection). A step on a server whose sfcd already runs only
	// checks that and ends.
	vpsSSHRetryReached = 10 * time.Second
	vpsSSHTimeout      = 8 * time.Minute
	// vpsJoinTimeout bounds only the 'sfcd join' run inside the SSH step:
	// it records the join on the server and starts it. Whatever is left
	// (the leader's commit, replaying the log) goes on in the sfcd service,
	// which resumes the join with no deadline (sfcd run, ResumeInstallation).
	// A cluster-created server waits for its peers without limit; an
	// administrator who wants it gone deletes it (Jay 2026-12-10 00:19 KST).
	vpsJoinTimeout = "1m"
	// vpsSettle is how long a new server is left alone after its public
	// address is first seen before any SSH (Jay 2026-12-03 01:54 KST: asked
	// 01:45:45, address read 01:46:41, port 22 refused just after boot).
	vpsSettle = time.Minute
)

// vpsSettlingError: the server's address is new; SSH starts at At.
type vpsSettlingError struct{ At time.Time }

func (e *vpsSettlingError) Error() string {
	return "new server address; first SSH at " + e.At.UTC().Format(time.RFC3339)
}

// vpsLogin is how the leader logs in: a private key first, then the login
// the vendor returned for the new server (memory only, never logged).
// Setup is the public line of the setup key to put on the server once in.
type vpsLogin struct {
	Key            ed25519.PrivateKey
	Setup          string
	User, Password string
}

// The setup key of a Managed server (Jay 2026-12-02 21:16–21:27 KST): one
// key, under one name, in one place. It is made in this leader's memory,
// put on the server as the line of root's authorized_keys that ends in
// vpsSetupKeyName (replacing any line of that name), used for the setup
// connections, and dropped from the server and from memory before sfcd
// joins. Nothing else on the server's SSH is touched.
//
// The key lives at most vpsSetupKeyLife (Jay 2026-12-02 21:27–21:29 KST)
// under the common expiry contract, kept by sfcd and not by sshd (whose
// expiry support differs by version): each setup connection extends it,
// and once it expires the leader removes the line from the server and
// forgets the key (sweepSetupKeys).
const (
	vpsSetupKeyName = "seafield-setup"
	vpsSetupKeyFile = "/root/.ssh/authorized_keys"
	vpsSetupKeyLife = 7 * 24 * time.Hour
)

// vpsSSHMemory is what one leader keeps about SSH to servers it sets up:
// the host key seen on first contact and the setup key, both by
// name/address. Neither is replicated; a new leader starts empty.
type vpsSSHMemory struct {
	// mu guards the maps: the vps loop sets servers up while a log read
	// (vpsServerLogs) borrows a login.
	mu        sync.Mutex
	hostKeys  map[string][]byte
	setupKeys map[string]vpsSetupKey
	// seen is when this leader first saw each pin (name/address).
	seen map[string]time.Time
}

// vpsSetupKey is a setup key, its server's address and its expiry.
type vpsSetupKey struct {
	Key     ed25519.PrivateKey
	Address string
	Expiry  expiry.Expiry
}

// kind names the login for a log line, never its secret.
func (l vpsLogin) kind() string {
	var ways []string
	if l.Key != nil {
		ways = append(ways, "key")
	}
	if l.Password != "" {
		ways = append(ways, "vendor password")
	}
	if len(ways) == 0 {
		return "none"
	}
	return strings.Join(ways, "+")
}

func newVPSSSHMemory() *vpsSSHMemory {
	return &vpsSSHMemory{hostKeys: map[string][]byte{}, setupKeys: map[string]vpsSetupKey{}, seen: map[string]time.Time{}}
}

// placedSetupKey returns the setup key this leader put on pin's server
// while it has not expired.
func (m *vpsSSHMemory) placedSetupKey(pin string, now time.Time) (ed25519.PrivateKey, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.setupKeys[pin]
	if !ok || k.Expiry.Expired(now) {
		return nil, false
	}
	return k.Key, true
}

// setupKey returns the setup key for pin's server at address, extended to
// now plus its life, or a new one when there is none or it expired (an
// expired key still waiting for its sweep is replaced on the server by
// the new line, which has the same name).
func (m *vpsSSHMemory) setupKey(pin, address string, now time.Time) (ed25519.PrivateKey, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.setupKeys[pin]
	if e, extended := k.Expiry.Extend(now); ok && extended {
		k.Expiry = e
	} else {
		_, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			return nil, "", err
		}
		k = vpsSetupKey{Key: key, Expiry: expiry.New(now, vpsSetupKeyLife)}
	}
	k.Address = address
	line, err := vpsSetupLine(k.Key)
	if err != nil {
		return nil, "", err
	}
	m.setupKeys[pin] = k
	return k.Key, line, nil
}

// expiredSetupKeys returns the pins whose setup keys have expired.
func (m *vpsSSHMemory) expiredSetupKeys(now time.Time) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var pins []string
	for pin, k := range m.setupKeys {
		if k.Expiry.Expired(now) {
			pins = append(pins, pin)
		}
	}
	slices.Sort(pins)
	return pins
}

// firstSeen is when this leader first saw pin, now if it had not.
func (m *vpsSSHMemory) firstSeen(pin string, now time.Time) time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	first, ok := m.seen[pin]
	if !ok {
		first = now
		m.seen[pin] = first
	}
	return first
}

// hostKey is the host key pinned for pin, nil before first contact.
func (m *vpsSSHMemory) hostKey(pin string) []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hostKeys[pin]
}

// reached reports a pin this leader has logged in to (its host key is
// pinned).
func (m *vpsSSHMemory) reached(pin string) bool { return m.hostKey(pin) != nil }

// pinHostKey keeps key as pin's host key; the first one seen stays.
func (m *vpsSSHMemory) pinHostKey(pin string, key []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.hostKeys[pin]; !ok && len(key) != 0 {
		m.hostKeys[pin] = key
	}
}

// setupKeyOf is pin's setup key entry, expired or not.
func (m *vpsSSHMemory) setupKeyOf(pin string) vpsSetupKey {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.setupKeys[pin]
}

// forgetSetupKey drops pin's setup key.
func (m *vpsSSHMemory) forgetSetupKey(pin string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.setupKeys, pin)
}

// vpsSetupSweepGrace is how long after expiry the leader keeps trying to
// remove a setup key from a server it cannot reach (a deleted instance)
// before it forgets the key.
const vpsSetupSweepGrace = 24 * time.Hour

// sweepSetupKeys destroys expired setup keys: it logs in with the key
// itself, removes the setup line, and forgets the key. A server that does
// not answer is tried again every vpsSSHRetry until vpsSetupSweepGrace has
// passed.
func sweepSetupKeys(ctx context.Context, mem *vpsSSHMemory, tried map[string]time.Time, now time.Time, dial func(context.Context, string, vpsLogin, []byte) (vpsShell, []byte, error)) {
	for _, pin := range mem.expiredSetupKeys(now) {
		k := mem.setupKeyOf(pin)
		if now.Sub(k.Expiry.Until) > vpsSetupSweepGrace {
			mem.forgetSetupKey(pin)
			logsub.Warnf(logsub.Members, "vps: setup ssh key for %s expired and its server did not answer; forgotten", pin)
			continue
		}
		if now.Before(tried["setup:"+pin]) {
			continue
		}
		tried["setup:"+pin] = now.Add(vpsSSHRetry)
		err := func() error {
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			sh, _, err := dial(ctx, net.JoinHostPort(k.Address, "22"), vpsLogin{Key: k.Key}, mem.hostKey(pin))
			if err != nil {
				return err
			}
			defer sh.Close()
			return vpsDropSetupKey(ctx, sh)
		}()
		if err != nil {
			logsub.Warnf(logsub.Members, "vps: remove expired setup ssh key for %s: %s", pin, vpsLogCause(err))
			continue
		}
		mem.forgetSetupKey(pin)
		delete(tried, "setup:"+pin)
	}
}

// vpsSetupLine is key's authorized_keys line under vpsSetupKeyName.
func vpsSetupLine(key ed25519.PrivateKey) (string, error) {
	pub, err := ssh.NewPublicKey(key.Public())
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))) + " " + vpsSetupKeyName, nil
}

// vpsPutSetupKey makes line the one setup key line of root's
// authorized_keys; the line goes on stdin, never into the command line.
func vpsPutSetupKey(ctx context.Context, sh vpsShell, line string) error {
	_, err := sh.Run(ctx, `set -e; umask 077; f=`+vpsSetupKeyFile+`; mkdir -p /root/.ssh; touch "$f"; k=$(cat); `+
		`{ grep -v ' `+vpsSetupKeyName+`$' "$f" || [ $? -eq 1 ]; printf '%s\n' "$k"; } > "$f.sfc"; mv "$f.sfc" "$f"`, strings.NewReader(line))
	return err
}

// vpsDropSetupKey removes the setup key line from root's authorized_keys,
// leaving every other line as it was.
func vpsDropSetupKey(ctx context.Context, sh vpsShell) error {
	_, err := sh.Run(ctx, `set -e; umask 077; f=`+vpsSetupKeyFile+`; [ -f "$f" ] || exit 0; grep -q ' `+vpsSetupKeyName+`$' "$f" || exit 0; `+
		`{ grep -v ' `+vpsSetupKeyName+`$' "$f" || [ $? -eq 1 ]; } > "$f.sfc"; mv "$f.sfc" "$f"`, nil)
	return err
}

// vpsShell runs one command on the server, feeding stdin.
type vpsShell interface {
	Run(ctx context.Context, command string, stdin io.Reader) ([]byte, error)
	Close() error
}

// sshShell runs commands on a server; out caps each command's stdout
// (vpsShellOut when 0).
type sshShell struct {
	c   *ssh.Client
	out int
}

const vpsShellOut = 4 << 10

// withOutputLimit lets sh's commands return up to n bytes of stdout.
func withOutputLimit(sh vpsShell, n int) vpsShell {
	if s, ok := sh.(sshShell); ok {
		s.out = n
		return s
	}
	return sh
}

// dialVPSShell connects as root. With pinned set (the host key this leader
// saw on its first contact) any other host key is refused; otherwise the
// key that answers is trusted and returned for later connections.
func dialVPSShell(ctx context.Context, address string, login vpsLogin, pinned []byte) (vpsShell, []byte, error) {
	user, auth := vpsSSHUser, []ssh.AuthMethod(nil)
	if login.Key != nil {
		signer, err := ssh.NewSignerFromKey(login.Key)
		if err != nil {
			return nil, nil, err
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if login.Password != "" {
		if login.User != "" {
			user = login.User
		}
		auth = append(auth, ssh.Password(login.Password))
	}
	if len(auth) == 0 {
		return nil, nil, fmt.Errorf("no ssh login")
	}
	var seen []byte
	config := &ssh.ClientConfig{User: user, Auth: auth, Timeout: 20 * time.Second,
		HostKeyCallback: vpsHostKeyCheck(pinned, &seen)}
	d := net.Dialer{Timeout: 20 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, nil, err
	}
	// Everything on the connection ends with ctx: the SSH handshake and
	// opening a session have no deadline of their own, and a step stuck in
	// one held the whole VPS loop with no log line (iwtest1 2026-12-05:
	// nothing after "first SSH at", for minutes).
	context.AfterFunc(ctx, func() { _ = conn.Close() })
	c, chans, reqs, err := ssh.NewClientConn(conn, address, config)
	if err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	return sshShell{c: ssh.NewClient(c, chans, reqs)}, seen, nil
}

var errVPSHostKey = errors.New("vps: ssh host key changed since first contact")

func vpsHostKeyCheck(pinned []byte, seen *[]byte) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		raw := key.Marshal()
		if pinned != nil && !bytes.Equal(pinned, raw) {
			return errVPSHostKey
		}
		*seen = raw
		return nil
	}
}

// vpsProtectedPackages are what iwinv's Ubuntu images need to keep their
// network and DNS (the vendor's warning, plus dhcpcd-base and
// systemd-networkd that do DHCP on 26.04; plan X23): removing any of them,
// or a package they depend on, cuts the server off. One that is not on the
// image is left absent, never installed (Jay 2026-11-28).
var vpsProtectedPackages = []string{"iproute2", "isc-dhcp", "initscripts", "systemd-resolved", "dhcpcd-base", "systemd-networkd"}

// vpsRemovesPackages reports whether command would remove packages. The SSH
// installer never removes any: a removal (autoremove above all) can take a
// protected package or one it depends on with it, so every command is
// refused before it reaches the server. Removing Docker by package name,
// should it ever be needed, must first prove with a simulated run that no
// protected package goes with it.
func vpsRemovesPackages(command string) bool {
	fields := strings.FieldsFunc(command, func(r rune) bool { return r == ' ' || r == '\t' || r == ';' || r == '&' || r == '|' || r == '\n' })
	for i, f := range fields {
		switch f {
		case "autoremove", "autopurge":
			return true
		case "remove", "purge":
			if i > 0 && (strings.HasSuffix(fields[i-1], "apt") || strings.HasSuffix(fields[i-1], "apt-get") || strings.HasPrefix(fields[i-1], "-")) {
				return true
			}
		case "-r", "-P", "--remove", "--purge":
			if i > 0 && strings.HasSuffix(fields[i-1], "dpkg") {
				return true
			}
		}
	}
	return false
}

// vpsInstallsProtected reports whether command installs a protected package
// (isc-dhcp-client and the like included), which must stay as the image has it.
func vpsInstallsProtected(command string) bool {
	fields := strings.FieldsFunc(command, func(r rune) bool { return r == ' ' || r == '\t' || r == ';' || r == '&' || r == '|' || r == '\n' })
	install := false
	for _, f := range fields {
		switch {
		case f == "install" || f == "reinstall":
			install = true
		case strings.HasSuffix(f, "apt") || strings.HasSuffix(f, "apt-get") || strings.HasSuffix(f, "dpkg"):
			install = false
		case install:
			for _, p := range vpsProtectedPackages {
				if strings.HasPrefix(f, p) {
					return true
				}
			}
		}
	}
	return false
}

func (s sshShell) Run(ctx context.Context, command string, stdin io.Reader) ([]byte, error) {
	if vpsRemovesPackages(command) || vpsInstallsProtected(command) {
		return nil, fmt.Errorf("refusing to change packages on a VPS: %v stay as the image has them", vpsProtectedPackages)
	}
	session, err := s.c.NewSession()
	if err != nil {
		return nil, err
	}
	defer session.Close()
	var out, diag bytes.Buffer
	session.Stdin, session.Stdout, session.Stderr = stdin, &limitedBuffer{b: &out, n: cmp.Or(s.out, vpsShellOut)}, &tailBuffer{b: &diag, n: 4 << 10}
	done := make(chan error, 1)
	go func() { done <- session.Run(command) }()
	select {
	case err = <-done:
		if err != nil {
			if tail := vpsStderrTail(diag.Bytes(), 3, 512); tail != "" {
				err = fmt.Errorf("%w: %s", err, tail)
			}
		}
		return out.Bytes(), err
	case <-ctx.Done():
		_ = session.Close()
		return nil, ctx.Err()
	}
}

func (s sshShell) Close() error { return s.c.Close() }

// vpsStderrTail is the last lines of a failed remote command's stderr as
// one short log line (lab 2026-12-02: "join: Process exited with status 4"
// said nothing of why). The commands are sfcd's own; their stderr carries
// no secrets (the setup key's private half never leaves the leader).
func vpsStderrTail(raw []byte, keep, limit int) string {
	var lines []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(strings.Map(func(r rune) rune {
			if r < ' ' || r == 0x7f {
				return ' '
			}
			return r
		}, l)); l != "" {
			lines = append(lines, l)
		}
	}
	tail := []rune(strings.Join(lines[max(0, len(lines)-keep):], " | "))
	if len(tail) > limit {
		tail = append([]rune("…"), tail[len(tail)-limit+1:]...)
	}
	return string(tail)
}

// tailBuffer keeps the last n bytes written (a failed command's cause is at
// the end of its stderr).
type tailBuffer struct {
	b *bytes.Buffer
	n int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b.Write(p)
	if over := t.b.Len() - t.n; over > 0 {
		t.b.Next(over)
	}
	return len(p), nil
}

type limitedBuffer struct {
	b *bytes.Buffer
	n int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.n - l.b.Len(); room > 0 {
		l.b.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// vpsSSHSetUp puts the engine and sfcd on the server, or sfcd alone when the
// leader cannot send a checked engine, and returns the server's public key.
func (r *Runtime) vpsSSHSetUp(ctx context.Context, sh vpsShell, name string, build control.VPSBuild) (string, error) {
	source, err := leaderEngineSource(r.stateDir)
	if err != nil {
		err = noEngine(err.Error())
	} else {
		err = vpsSSHEngine(ctx, sh, source)
	}
	switch {
	case err == nil:
		r.noteEngine(name, "")
		return vpsSSHIdentity(ctx, sh)
	case !errors.Is(err, errVPSNoEngine):
		return "", err
	}
	r.noteEngine(name, strings.TrimPrefix(err.Error(), errVPSNoEngine.Error()+": "))
	f, err := openOwnBinary()
	if err != nil {
		return "", err
	}
	defer f.Close()
	return vpsSSHInstall(ctx, sh, f, build)
}

// vpsSSHInstall puts the leader's sfcd on the server and returns the
// public key of the identity there (made once, read again on a retry).
func vpsSSHInstall(ctx context.Context, sh vpsShell, binary io.Reader, build control.VPSBuild) (string, error) {
	sum := hex.EncodeToString(build.SHA256[:])
	install := "set -e; umask 022; mkdir -p /usr/local/bin /etc/sfc /var/lib/sfc; chmod 700 /var/lib/sfc; cat > /usr/local/bin/sfcd.new; " +
		"echo '" + sum + "  /usr/local/bin/sfcd.new' | sha256sum -c - >/dev/null; chmod 755 /usr/local/bin/sfcd.new; mv /usr/local/bin/sfcd.new /usr/local/bin/sfcd"
	if _, err := sh.Run(ctx, install, binary); err != nil {
		return "", fmt.Errorf("install sfcd: %w", err)
	}
	return vpsSSHIdentity(ctx, sh)
}

// vpsSSHIdentity makes the server's identity once and reads its public key.
func vpsSSHIdentity(ctx context.Context, sh vpsShell) (string, error) {
	out, err := sh.Run(ctx, "set -e; umask 077; if [ -d /var/lib/sfc/identity ]; then sfcd identity show /var/lib/sfc/identity; else sfcd identity create /var/lib/sfc/identity; fi", nil)
	if err != nil {
		return "", fmt.Errorf("identity: %w", err)
	}
	key := strings.TrimSpace(string(out))
	if k, err := identity.ParseKey(key); err != nil || hex.EncodeToString(k[:]) != key {
		return "", fmt.Errorf("identity: unexpected output")
	}
	return key, nil
}

// vpsNodeYAML is the node.yaml of a VPS server: inbound only (dial: false),
// listening on its public endpoint; its identity is /var/lib/sfc/identity.
// With the container engine it runs containers and ingress, which opens no
// port until the cluster names gateways for it (A716). Both ways of
// installing take the text from here; the enrollment script in
// docs/reference/vps-enroll.md writes the same file.
func vpsNodeYAML(name, endpoint, port string, engine bool) string {
	// A VPS's public address is often NAT'd to a private one on the server
	// (lab 2026-12-03, iwinv): bind every address on the port so sfcd does
	// not wait 30s at each start for listen to appear (reviewer, #1575).
	bind := ""
	if port != "" {
		bind = "bind: \"0.0.0.0:" + port + "\"\n"
	}
	modules := ""
	if engine {
		modules = "containers:\n  enabled: true\ningress:\n  enabled: true\n"
	}
	return "version: 1\nname: " + name + "\ndata: /var/lib/sfc\nlisten: \"" + endpoint + "\"\n" + bind + "dial: false\n" + modules
}

// vpsEngineStartWait bounds the wait for the engine to come up.
const vpsEngineStartWait = "120"

// vpsNodeSetup is the shell that writes node.yaml under root and, where the
// engine was set up, starts it before the server joins: with containers on,
// 'sfcd join' needs it. An engine that does not start leaves a server
// without containers, never outside the cluster; "why" then says why. The
// file is written only when there is none or it is one of the two written
// here and sfcd does not run yet: an admin's changes stay. quote is the
// heredoc word ('YAML' for literal text, YAML for one with variables).
func vpsNodeSetup(root, quote, name, endpoint, port string) string {
	f, unit := root+"/etc/sfc/node.yaml", root+vpsEngineUnit
	body := "why=; ours=; t=$(mktemp -d); mkdir -p " + root + "/etc/sfc\n"
	for _, v := range []struct {
		file   string
		engine bool
	}{{"engine", true}, {"plain", false}} {
		body += "cat > $t/" + v.file + " <<" + quote + "\n" + vpsNodeYAML(name, endpoint, port, v.engine) + "YAML\n"
	}
	// An earlier enrollment script wrote the older key "id" for "name".
	read := "sed 's/^id: /name: /' " + f + " | cmp -s - $t/"
	return body + `if ! systemctl is-active -q sfcd; then
  if [ ! -f ` + f + ` ] || ` + read + `engine || ` + read + `plain; then ours=yes; fi
fi
if [ -f ` + unit + ` ]; then
  [ -z "$ours" ] || cp $t/engine ` + f + `
  systemctl daemon-reload
  systemctl enable sfed
  if ! timeout ` + vpsEngineStartWait + ` systemctl start sfed || ! systemctl is-active -q sfed; then
    why=$( (journalctl -u sfed -n 3 --no-pager -o cat 2>/dev/null || true) | tr '\n' ' ' | cut -c1-300 )
    why=${why:-systemctl start sfed failed}
    systemctl stop sfed || true
    [ -z "$ours" ] || cp $t/plain ` + f + `
  fi
elif [ -n "$ours" ]; then
  cp $t/plain ` + f + `
fi
rm -rf $t
`
}

// vpsNoEngineLine prefixes why the engine did not start in a step's output.
const vpsNoEngineLine = "sfc-no-engine="

// vpsEndpointPort is the port of a server's endpoint ("" without one).
func vpsEndpointPort(endpoint string) string {
	_, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return ""
	}
	return port
}

const vpsServiceUnit = `[Unit]
Description=Seafield Cluster node daemon
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/sfcd --config /etc/sfc/node.yaml run
Restart=on-failure
RestartSec=10

[Install]
WantedBy=multi-user.target
`

// vpsJoinLog is where the server keeps the output of each SSH join.
const vpsJoinLog = "/var/log/sfc-join.log"

// vpsEngineUnit is there once the engine was set up.
const vpsEngineUnit = "/usr/lib/systemd/system/sfed.service"

// vpsEnable starts sfcd. vpsNodeSetup has started the engine before the
// join; an engine that did not start must not keep sfcd from starting.
const vpsEnable = "systemctl daemon-reload; systemctl enable --now sfcd"

// vpsSSHJoin writes the invitation and node.yaml, starts the engine where
// there is one (engineWhy says why it did not), records the join with
// 'sfcd join' and always ends with the sfcd service enabled and running,
// whatever the join command said. A join that did not finish within
// vpsJoinTimeout is not a failure: the service resumes it with no deadline.
// Before, a join that timed out after the leader had put the server in the
// Raft configuration left a learner whose sfcd was never started, and every
// retry hit the same timeout (vps1 2026-12-10).
func vpsSSHJoin(ctx context.Context, sh vpsShell, name string, inv *membership.Invitation) (engineWhy string, _ error) {
	raw, err := inv.Encode()
	if err != nil {
		return "", err
	}
	source, err := identity.ParseKey(inv.Source.Key)
	if err != nil {
		return "", err
	}
	for path, body := range map[string]string{"/etc/sfc/invitation.json": string(raw), "/etc/systemd/system/sfcd.service": vpsServiceUnit} {
		write := "cat > " + path
		if strings.HasSuffix(path, ".service") {
			// With the engine, the package layout's unit is already there.
			write = "if [ -f " + vpsEngineUnit + " ]; then cat >/dev/null; else " + write + "; fi"
		}
		if _, err := sh.Run(ctx, "set -e; umask 022; "+write, strings.NewReader(body)); err != nil {
			return "", fmt.Errorf("write %s: %w", path, err)
		}
	}
	setup := "set -e; umask 022\n" + vpsNodeSetup("", "'YAML'", name, inv.Target.Endpoint, vpsEndpointPort(inv.Target.Endpoint)) + `[ -z "$why" ] || echo "` + vpsNoEngineLine + `$why"` + "\n"
	prepared, err := sh.Run(ctx, setup, nil)
	if err != nil {
		return "", fmt.Errorf("write node.yaml and start the engine: %w", err)
	}
	for _, line := range strings.Split(string(prepared), "\n") {
		if why, ok := strings.CutPrefix(strings.TrimSpace(line), vpsNoEngineLine); ok {
			engineWhy = "the engine did not start on the server: " + why
		}
	}
	// The join's own output stays on the server in vpsJoinLog ('sfcli vps
	// logs' shows it): it runs over SSH, not as the unit, so the journal
	// never has it, and a leader that loses the SSH connection loses its
	// output (iwtest1 2026-12-05). Its exit code goes to the log and to the
	// step's output; the service is enabled and started either way.
	join := "set -e; touch " + vpsJoinLog + "; chmod 600 " + vpsJoinLog + "; echo \"== $(date -u +%Y-%m-%dT%H:%M:%SZ) sfcd join\" >> " + vpsJoinLog + "; rc=0; sfcd --config /etc/sfc/node.yaml join --cluster " + hex.EncodeToString(inv.Cluster[:]) + " --source-public-key " + hex.EncodeToString(source[:]) +
		" --invitation /etc/sfc/invitation.json --timeout " + vpsJoinTimeout + " >> " + vpsJoinLog + " 2>&1 || rc=$?; echo \"== join exit $rc; sfcd service continues the join\" >> " + vpsJoinLog + "; " + vpsEnable + "; " + vpsJoinExit + "$rc; tail -n 3 " + vpsJoinLog
	logsub.Infof(logsub.Members, "vps: %s: joining over SSH (join id %s; the sfcd service goes on with it after %s)", name, inv.JoinID, vpsJoinTimeout)
	out, err := sh.Run(ctx, join, nil)
	if err != nil {
		// Only enabling or starting the service failed here.
		return engineWhy, fmt.Errorf("join: start sfcd: %w%s", err, vpsFirewallNote(ctx, sh))
	}
	if rc := vpsJoinExitCode(out); rc != "0" {
		// sfcd runs and keeps joining; the rules help when it never ends.
		logsub.Infof(logsub.Members, "vps: %s: 'sfcd join' ended with %s; sfcd was started and continues the join with no deadline (delete the server to give up)%s: %s", name, rc, vpsFirewallNote(ctx, sh), vpsStderrTail(out, 3, 512))
		return engineWhy, nil
	}
	// A join that ends well says so too: the lab could not tell whether a
	// join that left no error ran at all (iwtest1 2026-12-03).
	logsub.Infof(logsub.Members, "vps: %s: join ran over SSH and sfcd was started: %s", name, vpsStderrTail(out, 3, 512))
	return engineWhy, nil
}

// vpsJoinExit prefixes the join command's exit code in the step's output.
const vpsJoinExit = "echo sfc-join-exit="

// vpsJoinExitCode is the join's exit code from a step's output ("?" when
// the line is missing).
func vpsJoinExitCode(out []byte) string {
	for _, line := range strings.Split(string(out), "\n") {
		if rc, ok := strings.CutPrefix(strings.TrimSpace(line), "sfc-join-exit="); ok {
			return rc
		}
	}
	return "?"
}

// vpsServiceActive reports a server whose sfcd service runs: it already
// carries the join (or its node), so an SSH step only says so. Probing the
// port or running 'sfcd join' beside it would fail on the held port and data.
func vpsServiceActive(ctx context.Context, sh vpsShell) bool {
	out, err := sh.Run(ctx, "systemctl is-active sfcd 2>/dev/null || true", nil)
	return err == nil && strings.TrimSpace(string(out)) == "active"
}

// vpsFirewallCommand prints the server's input firewall rules, read only.
// SFCP is QUIC over UDP: members must reach the server's listen port for it
// to join (it never dials, dial: false), so a join that times out is most
// often a firewall (Jay 2026-12-03 01:36 KST).
const vpsFirewallCommand = `{ nft list chain ip filter INPUT 2>/dev/null || iptables -S INPUT 2>/dev/null; nft list ruleset 2>/dev/null | grep -E 'hook input|policy|udp|7443|drop|reject'; } | head -n 40`

// vpsFirewallNote is the server's input rules for a failed join's error,
// or nothing when they cannot be read.
func vpsFirewallNote(ctx context.Context, sh vpsShell) string {
	// Its own short deadline: the join may have failed because ctx ended.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	out, err := sh.Run(ctx, vpsFirewallCommand, nil)
	if err != nil {
		return ""
	}
	rules := vpsStderrTail(out, 12, 1024)
	if rules == "" {
		return "; server input firewall: no rules"
	}
	return "; server input firewall: " + rules
}

// vpsSSHPending reports SSH work the leader still owes a server.
func vpsSSHPending(server control.VPSServer, entry membership.Entry, entered bool) bool {
	if server.Phase != control.VPSInstalling || server.Script != "" {
		return false
	}
	return !entered || server.Invitation != nil && entry.Phase == membership.Invited
}

func openOwnBinary() (*os.File, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}

// vpsLoginFor picks the login for server: the account SSH key for Owned
// servers; for Managed servers the setup key this leader put there, if
// any, and the login the vendor returns with the instance (iwinv
// default_account, Jay 2026-12-02 20:17 KST), with the setup key to put on
// the server once in. The password is read fresh for each attempt and
// only held for it.
func (r *Runtime) vpsLoginFor(ctx context.Context, account control.VPSAccount, server vpsTarget, mem *vpsSSHMemory, pin string) (vpsLogin, error) {
	cred, err := r.vpsCredential(account)
	if err != nil {
		return vpsLogin{}, fmt.Errorf("open account key")
	}
	if !server.Managed {
		key, ok := cred.SSHSigner()
		if !ok {
			return vpsLogin{}, fmt.Errorf("account has no ssh key")
		}
		return vpsLogin{Key: key}, nil
	}
	vendor, ok := vps.LookupManaged(account.Vendor)
	if !ok || server.InstanceID == "" {
		return vpsLogin{}, fmt.Errorf("no managed vendor or instance ID")
	}
	now := time.Now()
	_, placed := mem.placedSetupKey(pin, now)
	setup, line, err := mem.setupKey(pin, server.PublicIP, now)
	if err != nil {
		return vpsLogin{}, err
	}
	in, err := vendor.New(cred, r.vps.env).Instance(ctx, server.InstanceID)
	if err != nil {
		if placed {
			return vpsLogin{Key: setup, Setup: line}, nil
		}
		return vpsLogin{}, fmt.Errorf("read instance %s for its login: %s", server.InstanceID, vpsReadCause(err))
	}
	login, err := vpsLoginFromInstance(in)
	if err != nil && !placed {
		return vpsLogin{}, err
	}
	if placed {
		login.Key = setup
	}
	login.Setup = line
	return login, nil
}

// vpsLoginFromInstance is the vendor's login for a new server, or why
// there is none.
func vpsLoginFromInstance(in vps.Instance) (vpsLogin, error) {
	if in.DefaultPassword == "" {
		return vpsLogin{}, fmt.Errorf("instance %s: the vendor returned no default_account password", in.ID)
	}
	return vpsLogin{User: in.DefaultUser, Password: in.DefaultPassword}, nil
}

// vpsSSHStep does the next SSH step for server: install and enroll, or,
// once the invitation is signed, join and start.
func (r *Runtime) vpsSSHStep(ctx context.Context, v cluster.View, account control.VPSAccount, server vpsTarget, entered bool, mem *vpsSSHMemory) error {
	if account.Name != server.Account || server.Build == nil {
		return fmt.Errorf("no account or build")
	}
	ctx, cancel := context.WithTimeout(ctx, vpsSSHTimeout)
	defer cancel()
	// Pinned by name and address: a new instance at another address starts over.
	pin := server.Name + "/" + server.PublicIP
	first := mem.firstSeen(pin, time.Now())
	if at := first.Add(vpsSettle); time.Now().Before(at) {
		return &vpsSettlingError{At: at}
	}
	login, err := r.vpsLoginFor(ctx, account, server, mem, pin)
	if err != nil {
		return err
	}
	// Each step says what it is about to do: a step that hung or lost its
	// connection left no line at all (iwtest1 2026-12-05).
	step := "install"
	if entered {
		step = "join"
	}
	logsub.Infof(logsub.Members, "vps: %s: SSH %s step to %s (login: %s)", server.Name, step, server.PublicIP, login.kind())
	sh, seen, err := dialVPSShell(ctx, net.JoinHostPort(server.PublicIP, "22"), login, mem.hostKey(pin))
	if err != nil {
		return err
	}
	defer sh.Close()
	mem.pinHostKey(pin, seen)
	if entered {
		if vpsServiceActive(ctx, sh) {
			if r.vps.noteChanged("running/"+server.Name, server.PublicIP) {
				logsub.Infof(logsub.Members, "vps: %s: sfcd runs on the server and continues the join; waiting for it without limit (delete the server to give up)", server.Name)
			}
			return nil
		}
		// The last setup connection: the setup key leaves the server
		// before sfcd joins, and a join is only tried once it is gone.
		if server.Managed {
			if err := vpsDropSetupKey(ctx, sh); err != nil {
				return fmt.Errorf("remove the setup ssh key: %w", err)
			}
			mem.forgetSetupKey(pin)
		}
		if err := vpsProbeUDP(ctx, sh, server.Endpoint); err != nil {
			return err
		}
		why, err := vpsSSHJoin(ctx, sh, server.Name, server.Invitation)
		if why != "" {
			r.noteEngine(server.Name, why)
		}
		return err
	}
	if err := vpsProbeUDP(ctx, sh, server.Endpoint); err != nil {
		return err
	}
	if login.Setup != "" {
		if err := vpsPutSetupKey(ctx, sh, login.Setup); err != nil {
			return fmt.Errorf("put the setup ssh key: %w", err)
		}
	}
	own, err := selfBuild()
	if err != nil || own != *server.Build {
		return fmt.Errorf("this leader does not run the recorded build")
	}
	public, err := r.vpsSSHSetUp(ctx, sh, server.Name, *server.Build)
	if err != nil {
		return err
	}
	members, err := r.memberPolicy().Members(v.State)
	if err != nil {
		return err
	}
	// The leader itself reached the key over SSH at the server's address.
	if err = r.memberReport(ctx, v, control.MemberReport{Action: "vps-enroll", Node: server.Name, Expected: members.Revision, Source: server.PublicIP,
		Peer: vpsEnrollPeer(server.Name, public, server.Endpoint)}); err != nil {
		return err
	}
	logsub.Infof(logsub.Members, "vps: %s: sfcd installed over SSH; server key %s enrolled", server.Name, public)
	return nil
}

// vpsEnrollPeer is the peer a vps-enroll report carries, from the SSH
// install and the ingress enroll alike: the server's name and key, no id
// (the cluster derives it from the server's join id; a report that names
// an id is refused, as every SSH install was after the node id change:
// lab iwtest1 2026-12-03, "member report rejected: 4").
func vpsEnrollPeer(name, key, endpoint string) config.Peer {
	return config.Peer{Name: nodeid.Name(name), Key: key, Endpoint: endpoint}
}

// vpsProbeCommand listens on UDP port PORT on the server for up to 20
// seconds and prints the first datagram carrying a probe token (members'
// QUIC packets can reach the port first: lab iwtest1 2026-12-05); BUSY when the port is taken (sfcd is
// already there), NOTOOL when neither python3 nor a usable nc is there (an
// nc that ends at once with nothing, such as netcat-traditional without
// -p, counts as none: reviewer, #1572).
const vpsProbeCommand = `p=PORT; if command -v python3 >/dev/null; then python3 -c 'import socket,sys,time
s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM)
try: s.bind(("0.0.0.0",int(sys.argv[1])))
except OSError: print("BUSY"); sys.exit(0)
end=time.time()+20
while True:
 left=end-time.time()
 if left<=0: break
 s.settimeout(left)
 try: d=s.recv(256)
 except socket.timeout: break
 if b"sfc-probe-" in d: print(d.decode("ascii","replace")); break' "$p"; elif command -v nc >/dev/null; then f=$(mktemp); timeout 20 nc -u -l "$p" >"$f" 2>/dev/null; rc=$?; head -c 256 "$f"; [ "$rc" = 124 ] || [ -s "$f" ] || echo NOTOOL; rm -f "$f"; else echo NOTOOL; fi`

// vpsProbeUDP checks, before installing or joining, that a packet from
// this leader reaches the server's SFCP port (QUIC, UDP): the members dial
// a VPS, it never dials (Jay 2026-12-03 01:54 KST: check the connection
// with a listener first). Without a tool on the server it says so once in
// the log and goes on.
func vpsProbeUDP(ctx context.Context, sh vpsShell, endpoint string) error {
	_, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return fmt.Errorf("probe: endpoint %q: %w", endpoint, err)
	}
	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	token := "sfc-probe-" + hex.EncodeToString(nonce[:])
	type answer struct {
		out []byte
		err error
	}
	done := make(chan answer, 1)
	go func() {
		out, err := sh.Run(ctx, strings.Replace(vpsProbeCommand, "PORT", port, 1), nil)
		done <- answer{out, err}
	}()
	conn, err := net.Dial("udp", endpoint)
	if err != nil {
		return fmt.Errorf("probe: %w", err)
	}
	defer conn.Close()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		_, _ = conn.Write([]byte(token))
		select {
		case a := <-done:
			out := strings.TrimSpace(string(a.out))
			switch {
			case a.err != nil:
				return fmt.Errorf("probe udp %s: %w", endpoint, a.err)
			case strings.Contains(out, token), out == "BUSY":
				return nil
			case out == "NOTOOL":
				logsub.Infof(logsub.Members, "vps: probe of udp %s skipped: no python3 or nc on the server", endpoint)
				return nil
			}
			return fmt.Errorf("probe: udp %s from this leader did not reach the server in 20s (firewall or network between them)", endpoint)
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
