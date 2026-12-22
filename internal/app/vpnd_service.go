// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/peercred"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/vpnd"
	vpnanswer "github.com/jay94ks/seafield/internal/vpnd/answer"
)

// vpndSocket is where sfvd asks sfcd (docs/reference/unix-sockets). It sits in
// the directory of the management socket, under sfc/, and is made only on a
// node that serves ingress: sfvd runs where the gateway is.
func vpndSocket(managementSocket string) string {
	return filepath.Join(filepath.Dir(managementSocket), "sfc", "vpnd.sock")
}

// changeHub is a broadcast "something changed": every reader holds the channel
// of the moment it looked, and Fire closes it and starts the next.
type changeHub struct {
	mu sync.Mutex
	ch chan struct{}
}

func newChangeHub() *changeHub { return &changeHub{ch: make(chan struct{})} }

func (h *changeHub) Changed() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ch
}

func (h *changeHub) Fire() {
	h.mu.Lock()
	close(h.ch)
	h.ch = make(chan struct{})
	h.mu.Unlock()
}

// vpnOccupancy is the live table of the client addresses in use through this
// node's seats. It is node-local and never written to Raft; sfvd reports every
// change and re-reports nothing (R14).
type vpnOccupancy struct {
	mu   sync.Mutex
	used map[string]string // tenant/app/credential -> address
}

func (o *vpnOccupancy) set(tenant, app, user, credential, address string, up bool) {
	k := tenant + "/" + app + "/" + user + "/" + credential
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.used == nil {
		o.used = map[string]string{}
	}
	if !up {
		if _, ok := o.used[k]; ok {
			delete(o.used, k)
			logsub.Infof(logsub.SFCP, "vpn: %s released %s in %s/%s", credential, address, tenant, app)
		}
		return
	}
	if o.used[k] != address {
		o.used[k] = address
		logsub.Infof(logsub.SFCP, "vpn: %s of %s took %s in %s/%s", credential, user, address, tenant, app)
	}
}

// vpndSource gives the answerer this node's view.
type vpndSource struct {
	r   *Runtime
	hub *changeHub
	occ *vpnOccupancy
}

func (s vpndSource) Books(ctx context.Context) (vpnanswer.Books, error) {
	view, err := s.r.Engine().Read(ctx, false)
	if err != nil {
		return vpnanswer.Books{}, err
	}
	return vpnanswer.BooksOf(s.r.readPolicy(), view.State)
}

func (s vpndSource) Changed() <-chan struct{} { return s.hub.Changed() }

func (s vpndSource) Seats(ctx context.Context, after uint64) ([]ingress.VPNSeat, uint64, error) {
	return s.r.ingress.WaitVPNSeats(ctx, after)
}

// Alive is this node's view of a node: itself, or a peer it holds a live
// transport session with. The anchor an ingress node serves is the first
// candidate it can reach, which is the one it can forward to.
func (s vpndSource) Alive(node string) bool {
	_, d, err := s.r.members(s.r.ctx, false)
	if err != nil {
		return false
	}
	for _, entry := range d.Entries {
		if entry.Peer.ID != node {
			continue
		}
		full, err := identity.ParseKey(entry.CurrentPeer().Key)
		if err != nil {
			return false
		}
		return full == s.r.Identity.Public || s.r.Mesh.Connected(sfcp.Identity(full))
	}
	return false
}

func (s vpndSource) Occupy(tenant, app, user, credential, address string, up bool) {
	s.occ.set(tenant, app, user, credential, address, up)
}

// startVPNService opens the socket sfvd asks on and answers it until the
// runtime ends. A node without ingress has none.
func (r *Runtime) startVPNService(managementSocket string) error {
	if r.ingress == nil {
		return nil
	}
	if managementSocket == "" {
		managementSocket = sfcp.DefaultManagementSocket
	}
	path := vpndSocket(managementSocket)
	l, err := listenVPND(path)
	if err != nil {
		// The socket serves only the VPN: without it sfvd keeps asking ("sfcd
		// did not answer") and everything else of this node goes on.
		logsub.Warnf(logsub.SFCP, "vpn: the socket for sfvd %s could not be opened, so VPN seats get no answers on this node: %v", path, err)
		return nil
	}
	hub := newChangeHub()
	// What can change an answer: a committed change, or a peer coming or going.
	r.Mesh.OnPeerConnected(func(sfcp.Peer) { hub.Fire() })
	r.Mesh.OnPeerLost(func(sfcp.Peer) { hub.Fire() })
	r.wg.Add(2)
	go func() {
		defer r.wg.Done()
		for {
			ch := r.Engine().Changes()
			if ch == nil {
				select {
				case <-r.ctx.Done():
					return
				case <-time.After(time.Second):
				}
				continue
			}
			select {
			case <-r.ctx.Done():
				return
			case <-ch:
				hub.Fire()
			}
		}
	}()
	go func() {
		defer r.wg.Done()
		a := vpnanswer.New(vpndSource{r: r, hub: hub, occ: &vpnOccupancy{}}, time.Now)
		a.Ring = r.vpnKeys()
		if n := r.vpnData.Load(); n != nil && n.carrier != nil {
			a.Carrier = n.carrier
		}
		if err := vpnd.Serve(r.ctx, l, a); err != nil && r.ctx.Err() == nil {
			logsub.Warnf(logsub.SFCP, "vpn: the socket for sfvd stopped: %v", err)
		}
	}()
	logsub.Infof(logsub.SFCP, "vpn: sfvd is answered on %s", path)
	return nil
}

// vpndUser is the system user sfvd runs as (the sfc-vpn package makes it).
const vpndUser = "sfvd"

// vpndPeerOK says whether a process of uid may ask on the sfvd socket: root,
// this daemon's own user, or the user sfvd runs as. lookup finds that user
// each time (it may be made after sfcd started: installing sfc-vpn never
// restarts sfcd).
func vpndPeerOK(uid uint32, own int, lookup func(string) (*user.User, error)) bool {
	if uid == 0 || int(uid) == own {
		return true
	}
	u, err := lookup(vpndUser)
	if err != nil {
		return false
	}
	id, err := strconv.ParseUint(u.Uid, 10, 32)
	return err == nil && uint32(id) == uid
}

// listenVPND opens the socket and admits only a process of the same user, root
// or the sfvd user (peerChecked): sfvd holds the server key and is trusted
// as much as sfcd. The mode lets the sfvd user connect; the peer check, made on
// the kernel's own record of who is at the other end, is what admits.
func listenVPND(path string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0o666); err != nil {
		l.Close()
		return nil, err
	}
	return peerChecked{Listener: l, lookup: user.Lookup}, nil
}

// peerChecked refuses a connection whose peer is not vpndPeerOK and closes it
// without a word.
type peerChecked struct {
	net.Listener
	lookup func(string) (*user.User, error)
}

func (p peerChecked) Accept() (net.Conn, error) {
	for {
		c, err := p.Listener.Accept()
		if err != nil {
			return nil, err
		}
		u, ok := c.(*net.UnixConn)
		if !ok {
			c.Close()
			continue
		}
		proc, err := peercred.Peer(u)
		if err != nil || !vpndPeerOK(proc.UID, os.Geteuid(), p.lookup) {
			if err == nil {
				// Said when the refused user changes, not at every connection.
				logsub.Changed(logsub.SFCP, "vpn/socket-peer", "vpn: a process of uid %d asked on the sfvd socket and was refused (only root, this user and the %s user are served)", proc.UID, vpndUser)
			}
			c.Close()
			if err == nil {
				proc.Close()
			}
			continue
		}
		proc.Close()
		logsub.ClearChanged(logsub.SFCP, "vpn/socket-peer")
		return c, nil
	}
}
