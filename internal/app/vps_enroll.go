// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/logsub"
)

// VPS enrollment over the cluster's own ingress (devel/design/vps-nodes.md
// §4, docs/reference/vps-enroll.md). Every request is judged by the TLS
// connection's source address alone: it must be the public IPv4 of a VPS
// server in the installing phase. Nothing here is secret: the binary is the
// published sfcd and the invitation is useless without the key's private
// half, which never leaves the VPS.

const (
	vpsEnrollBinary = ingress.NodeEnrollPath + "sfcd"
	vpsEnrollPost   = ingress.NodeEnrollPath + "enroll"
	vpsEnrollScript = ingress.NodeEnrollPath + "install.sh"
	vpsEnrollEngine = ingress.NodeEnrollPath + "engine"
)

// vpsInstallScript is the manual install command's script (an owned VPS,
// or a managed one without a provider script), the same steps as
// docs/reference/vps-enroll.md. It holds no secret: the binary is the
// published sfcd and the invitation needs the key that never leaves the VPS.
var vpsInstallScript = `#!/bin/sh
set -eu
CLUSTER_HOST=%s
NAME=%s
BASE=https://$CLUSTER_HOST/.well-known/sfc/node
umask 077
mkdir -p /etc/sfc /var/lib/sfc /usr/local/bin
engine=
skip=
dpkg-query -W -f='${Status}' sfcd 2>/dev/null | grep -q 'install ok installed' && skip='&skip=packaged'
while :; do
  code=$(curl -sS -o /var/lib/sfc-engine.tgz -D /tmp/engine.h -w '%%{http_code}' "$BASE/engine?name=$NAME$skip") || code=000
  [ "$code" = 200 ] && { engine=yes; break; }
  # Only the cluster's own "there is no engine" ends the wait; any other
  # answer, a 404 included, is tried again.
  [ "$code" = 404 ] && grep -qi '^` + vpsNoEngineHeader + `:' /tmp/engine.h && break
  sleep 10
done
if [ -n "$engine" ]; then
( ` + vpsEngineUnpackScript + ` )
else
until curl -fsS -o /usr/local/bin/sfcd.new -D /tmp/sfcd.h "$BASE/sfcd?name=$NAME"; do sleep 10; done
want=$(sed -n 's/^[Xx]-[Ss]fc-[Ss]ha256: *\([0-9a-f]*\).*/\1/p' /tmp/sfcd.h)
echo "$want  /usr/local/bin/sfcd.new" | sha256sum -c -
chmod 755 /usr/local/bin/sfcd.new && mv /usr/local/bin/sfcd.new /usr/local/bin/sfcd
fi
rm -f /var/lib/sfc-engine.tgz
KEY=$(sfcd identity show /var/lib/sfc/identity 2>/dev/null || sfcd identity create /var/lib/sfc/identity)
while :; do
  code=$(curl -sS -o /etc/sfc/invitation.json -D /tmp/enroll.h -w '%%{http_code}' \
    -H 'Content-Type: application/json' -d "{\"name\":\"$NAME\",\"key\":\"$KEY\"}" "$BASE/enroll")
  [ "$code" = 200 ] && break
  [ "$code" = 409 ] && { echo "another key already enrolled as $NAME" >&2; exit 1; }
  sleep 5
done
h() { sed -n "s/^$1: *\([^[:space:]]*\).*/\1/Ip" /tmp/enroll.h; }
ENDPOINT=$(h X-Sfc-Endpoint)
` + vpsNodeSetup("", "YAML", "$NAME", "$ENDPOINT", "${ENDPOINT##*:}") + `if [ -n "$why" ]; then
  echo "the container engine did not start; joining without it: $why" >&2
  curl -sS -o /dev/null -G --data-urlencode "failed=$why" "$BASE/engine?name=$NAME" || true
fi
sfcd --config /etc/sfc/node.yaml join --cluster "$(h X-Sfc-Cluster)" \
  --source-public-key "$(h X-Sfc-Source-Public-Key)" --invitation /etc/sfc/invitation.json ||
  echo "sfcd join ended with $?; the sfcd service continues the join" >&2
[ -f ` + vpsEngineUnit + ` ] || cat > /etc/systemd/system/sfcd.service <<UNIT
` + vpsServiceUnit + `UNIT
` + vpsEnable + `
`

var vpsScriptHost = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}(:[0-9]{1,5})?$`)

var selfBuild = sync.OnceValues(func() (control.VPSBuild, error) {
	path, err := os.Executable()
	if err != nil {
		return control.VPSBuild{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return control.VPSBuild{}, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return control.VPSBuild{}, err
	}
	b := control.VPSBuild{OS: runtime.GOOS, Arch: runtime.GOARCH}
	copy(b.SHA256[:], h.Sum(nil))
	return b, nil
})

func (r *Runtime) serveNodeEnroll(w http.ResponseWriter, req *http.Request, source netip.Addr) {
	ctx, cancel := context.WithTimeout(req.Context(), 30*time.Second)
	defer cancel()
	switch {
	case req.URL.Path == vpsEnrollBinary && (req.Method == http.MethodGet || req.Method == http.MethodHead):
		r.serveVPSBinary(ctx, w, req, source)
	case req.URL.Path == vpsEnrollEngine && req.Method == http.MethodGet:
		r.serveVPSEngine(ctx, w, req, source)
	case req.URL.Path == vpsEnrollPost && req.Method == http.MethodPost:
		r.serveVPSEnroll(ctx, w, req, source)
	case req.URL.Path == vpsEnrollScript && req.Method == http.MethodGet:
		r.serveVPSScript(ctx, w, req, source)
	default:
		http.NotFound(w, req)
	}
}

// vpsTarget is what installing a server needs, whether the cluster created
// the VPS (control.VPSServer) or the operator owns it (control.OwnedVPS).
type vpsTarget struct {
	// Node is the id of the server it is or becomes.
	Name, Node, Account, PublicIP, Endpoint, JoinID string
	// Managed servers carry what picks the SSH login (vpsLoginFor).
	Managed    bool
	InstanceID string
	SSHKeys    []string
	Build      *control.VPSBuild
	Invitation *membership.Invitation
}

func managedTarget(cluster [32]byte, v control.VPSServer) vpsTarget {
	return vpsTarget{Name: string(v.Name), Node: v.NodeID(cluster), Account: v.Account, PublicIP: v.PublicIP, Endpoint: v.Endpoint(), JoinID: v.JoinID(), Build: v.Build, Invitation: v.Invitation,
		Managed: true, InstanceID: v.InstanceID, SSHKeys: v.SSHKeys}
}

func ownedTarget(cluster [32]byte, v control.OwnedVPS) vpsTarget {
	return vpsTarget{Name: string(v.Name), Node: v.NodeID(cluster), Account: v.Account, PublicIP: v.PublicIP, Endpoint: v.Endpoint(), JoinID: v.JoinID(), Build: v.Build, Invitation: v.Invitation}
}

// enrollingVPS finds the installing server name that source may act for:
// a managed VPS, or an owned one the leader checked (not an existing
// server, which needs no enrollment).
func (r *Runtime) enrollingVPS(ctx context.Context, name string, source netip.Addr) (cluster.View, vpsTarget, bool) {
	v, err := r.Engine().Read(ctx, false)
	if err != nil || !source.Is4() {
		return cluster.View{}, vpsTarget{}, false
	}
	if catalog, err := r.controlPolicy.VPS(v.State); err == nil {
		if server, ok := catalog.Server(nodeid.Name(name)); ok && server.Phase == control.VPSInstalling && server.PublicIP == source.String() {
			return v, managedTarget(r.controlPolicy.Cluster, server), true
		}
	}
	owned, err := r.controlPolicy.OwnedVPS(v.State)
	if err != nil {
		return cluster.View{}, vpsTarget{}, false
	}
	server, ok := owned.Server(nodeid.Name(name))
	if !ok || server.Phase != control.OwnedInstalling || server.Install == control.OwnedInstallExisting || server.PublicIP == "" || server.PublicIP != source.String() {
		return cluster.View{}, vpsTarget{}, false
	}
	return v, ownedTarget(r.controlPolicy.Cluster, server), true
}

// serveVPSScript hands the install script to the installing server that
// asks from its own address; the host it asked is the one the script uses.
func (r *Runtime) serveVPSScript(ctx context.Context, w http.ResponseWriter, req *http.Request, source netip.Addr) {
	_, server, ok := r.enrollingVPS(ctx, req.URL.Query().Get("name"), source)
	if !ok || server.Build == nil || !vpsScriptHost.MatchString(req.Host) {
		http.NotFound(w, req)
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript")
	_, _ = fmt.Fprintf(w, vpsInstallScript, req.Host, server.Name)
}

// vpsNoEngineHeader marks the one 404 that means the script takes sfcd
// alone.
const vpsNoEngineHeader = "X-Sfc-No-Engine"

// serveVPSEngine sends the engine bundle, or says there is none. The leader
// is told why, for vps status.
func (r *Runtime) serveVPSEngine(ctx context.Context, w http.ResponseWriter, req *http.Request, source netip.Addr) {
	_, server, ok := r.enrollingVPS(ctx, req.URL.Query().Get("name"), source)
	if !ok || server.Build == nil {
		http.NotFound(w, req)
		return
	}
	// The script tells that the engine it took did not start.
	if failed := req.URL.Query().Get("failed"); failed != "" {
		r.reportEngineNote(req.Context(), server.Name, "the engine did not start on the server: "+failed)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	own, err := selfBuild()
	if err != nil || own != *server.Build {
		http.Error(w, "this server does not run the leader's sfcd", http.StatusServiceUnavailable)
		return
	}
	var bundle *engineBundle
	if req.URL.Query().Get("skip") == "packaged" {
		err = errors.New(vpsHasPackage)
	} else {
		var from engineSource
		if from, err = leaderEngineSource(r.stateDir); err == nil {
			bundle, err = from.open(req.Context())
		}
	}
	if err != nil {
		r.reportEngineNote(req.Context(), server.Name, err.Error())
		w.Header().Set(vpsNoEngineHeader, "1")
		http.Error(w, "no container engine: "+err.Error(), http.StatusNotFound)
		return
	}
	defer bundle.Close()
	r.reportEngineNote(req.Context(), server.Name, "")
	w.Header().Set("Content-Type", "application/gzip")
	// The transfer takes longer than an answer: no write deadline.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	if err := bundle.writeTo(w); err != nil {
		logsub.Warnf(logsub.Members, "vps: %s: the engine transfer ended early: %v", server.Name, err)
		panic(http.ErrAbortHandler)
	}
}

func (r *Runtime) serveVPSBinary(ctx context.Context, w http.ResponseWriter, req *http.Request, source netip.Addr) {
	_, server, ok := r.enrollingVPS(ctx, req.URL.Query().Get("name"), source)
	if !ok || server.Build == nil {
		http.NotFound(w, req)
		return
	}
	own, err := selfBuild()
	if err != nil || own != *server.Build {
		// Only the leader's exact build is installed; this server runs
		// another one, so the VPS tries again (another ingress or later).
		http.Error(w, "this server does not run the leader's sfcd", http.StatusServiceUnavailable)
		return
	}
	path, err := os.Executable()
	if err != nil {
		http.Error(w, "binary unavailable", http.StatusServiceUnavailable)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "binary unavailable", http.StatusServiceUnavailable)
		return
	}
	defer f.Close()
	// The file on disk may have been replaced since startup (an upgrade
	// in progress): hash exactly what this open file will send.
	h := sha256.New()
	_, herr := io.Copy(h, f)
	_, serr := f.Seek(0, io.SeekStart)
	info, err := f.Stat()
	if herr != nil || serr != nil || err != nil || [32]byte(h.Sum(nil)) != server.Build.SHA256 {
		http.Error(w, "this server does not run the leader's sfcd", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Sfc-Sha256", hex.EncodeToString(own.SHA256[:]))
	http.ServeContent(w, req, "sfcd", info.ModTime(), f)
}

type vpsEnrollRequest struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

func (r *Runtime) serveVPSEnroll(ctx context.Context, w http.ResponseWriter, req *http.Request, source netip.Addr) {
	var q vpsEnrollRequest
	d := json.NewDecoder(req.Body)
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	key, err := identity.ParseKey(q.Key)
	if err != nil || hex.EncodeToString(key[:]) != q.Key {
		http.Error(w, "bad key", http.StatusBadRequest)
		return
	}
	view, server, ok := r.enrollingVPS(ctx, q.Name, source)
	if !ok {
		http.NotFound(w, req)
		return
	}
	members, err := r.memberPolicy().Members(view.State)
	if err != nil {
		http.Error(w, "try again", http.StatusServiceUnavailable)
		return
	}
	switch vpsEnrollStep(server, members, q.Key) {
	case vpsEnrollConflict:
		http.Error(w, "another key already enrolled", http.StatusConflict)
	case vpsEnrollDone:
		inv := server.Invitation
		raw, err := inv.Encode()
		sourceKey, kerr := identity.ParseKey(inv.Source.Key)
		if err != nil || kerr != nil {
			http.Error(w, "invitation unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Sfc-Cluster", hex.EncodeToString(inv.Cluster[:]))
		w.Header().Set("X-Sfc-Source-Public-Key", hex.EncodeToString(sourceKey[:]))
		w.Header().Set("X-Sfc-Node", string(inv.Target.Name))
		w.Header().Set("X-Sfc-Endpoint", inv.Target.Endpoint)
		_, _ = w.Write(raw)
	case vpsEnrollWait:
		vpsEnrollPending(w) // invited; the leader signs the invitation next
	case vpsEnrollReport:
		report := control.MemberReport{Action: "vps-enroll", Node: server.Name, Expected: members.Revision, Source: server.PublicIP,
			Peer: vpsEnrollPeer(server.Name, q.Key, server.Endpoint)}
		err := r.memberReport(ctx, view, report)
		if errors.Is(err, errMemberReportNotMet) {
			logsub.Warnf(logsub.Members, "members: vps-enroll of %s refused: %v", server.Name, err)
		} else if err != nil && !errors.Is(err, errMemberReportStale) {
			http.Error(w, "try again", http.StatusServiceUnavailable)
			return
		}
		vpsEnrollPending(w)
	}
}

type vpsEnrollAnswer int

const (
	vpsEnrollReport   vpsEnrollAnswer = iota // ask the cluster to invite key
	vpsEnrollWait                            // invited, invitation not signed yet
	vpsEnrollDone                            // hand out the invitation
	vpsEnrollConflict                        // another key holds the name
)

// vpsEnrollStep decides one enroll request. The first key to enroll keeps
// the name; any other key is refused from then on.
func vpsEnrollStep(server vpsTarget, members membership.Directory, key string) vpsEnrollAnswer {
	if inv := server.Invitation; inv != nil {
		if inv.Target.Key != key {
			return vpsEnrollConflict
		}
		return vpsEnrollDone
	}
	if e, exists := vpsMember(members, server.Node); exists {
		if e.Peer.Key != key {
			return vpsEnrollConflict
		}
		return vpsEnrollWait
	}
	return vpsEnrollReport
}

func vpsEnrollPending(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	w.WriteHeader(http.StatusAccepted)
}

// vpsInvitation signs the join invitation of an enrolled VPS server. Only a
// voter that is a full member can; the shape is the node-invitation query's.
func (r *Runtime) vpsInvitation(v cluster.View, d membership.Directory, server vpsTarget) (*membership.Invitation, bool) {
	target, ok := d.Entry(server.Node)
	if !ok || target.Phase != membership.Invited || target.JoinID != server.JoinID {
		return nil, false
	}
	self := r.commandIdentity()
	var source config.Peer
	for _, entry := range d.Entries {
		if entry.CurrentPeer().Key == self.Actor() && membership.FullMember(entry) {
			source = entry.Peer
		}
	}
	if !source.Voter {
		return nil, false
	}
	inv := membership.Invitation{Schema: 1, Cluster: r.controlPolicy.Cluster, Admin: r.controlPolicy.BootstrapKey, Genesis: d.Genesis, Source: source, Target: target.Peer,
		JoinID: target.JoinID, ApprovalRevision: target.Job.Desired.Revision, MinimumIndex: v.RaftIndex}
	inv.Signature = ed25519.Sign(self.Private, membership.InvitationBytes(inv))
	return &inv, strings.HasPrefix(inv.JoinID, "vps-") || strings.HasPrefix(inv.JoinID, "owned-")
}
