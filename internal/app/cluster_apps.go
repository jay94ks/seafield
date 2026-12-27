// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/clusterapp"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// CheckClusterApps refuses to start with an enabled cluster app whose image is not
// installed on this node, or whose bundle has no release manifest signed by a
// trusted key, or does not hold the image that manifest names.
func CheckClusterApps(c config.Node) error {
	for _, name := range c.ClusterApps.Enabled() {
		if name == clusterapp.Web && c.ClusterApps.Web.Daemon() {
			if _, err := daemonUID(); err != nil {
				return fmt.Errorf("cluster app web: run: daemon needs the sfwd package: %w", err)
			}
			continue
		}
		if _, err := openClusterAppImage(name); err != nil {
			return fmt.Errorf("cluster app %s: %w", name, err)
		}
	}
	if web := c.ClusterApps.Web; web != nil && web.Enabled && web.SealKeyFile != "" {
		uid := web.UID
		if uid == 0 {
			uid = clusterapp.DefaultUID
		}
		if web.Daemon() {
			var err error
			if uid, err = daemonUID(); err != nil {
				return fmt.Errorf("cluster app web: %w", err)
			}
		}
		if err := ensureSealKey(web.SealKeyFile, uid); err != nil {
			return fmt.Errorf("cluster app web: seal key file: %w", err)
		}
		if _, err := readSealKey(web.SealKeyFile); err != nil {
			return fmt.Errorf("cluster app web: seal key file: %w", err)
		}
	}
	return nil
}

// openClusterAppImage verifies and opens an installed cluster app image
// against this node's release keys (devel/design/cluster-apps.md 3.3).
func openClusterAppImage(name string) (clusterapp.Bundle, error) {
	image, _ := clusterapp.Lookup(name)
	dir, err := clusterapp.InstalledImageDir(image)
	if err != nil {
		return clusterapp.Bundle{}, err
	}
	trust, err := clusterapp.LoadTrust(clusterapp.KeyDir)
	if err != nil {
		return clusterapp.Bundle{}, err
	}
	return clusterapp.Open(dir, image, trust)
}

// loadedClusterAppImage is a cluster app image pulled into the Engine: the
// manifest digest its release manifest named and the Engine's image ID.
type loadedClusterAppImage struct{ digest, id string }

// pullClusterAppImage has the Engine pull app's verified bundle by digest
// (devel/design/cluster-apps.md 3.3). The pull ticket lets purpose 37 answer
// the Engine's manifest and blob requests from the bundle, and only while
// this pull runs. It returns the Engine's image ID. Seafield keeps images
// in the containerd image store, where the ID is the manifest digest the
// release manifest names; an engine on the old image store reports the
// bundle's config digest instead. Either one is the verified bundle.
func (r *Runtime) pullClusterAppImage(ctx context.Context, app string, bundle clusterapp.Bundle) (string, error) {
	config, err := bundle.Image.ConfigName()
	if err != nil {
		return "", err
	}
	img, err := r.docker.PullClusterApp(ctx, bundle.PullRef(app), bundle.Open)
	if err != nil {
		return "", err
	}
	if !clusterAppImageID(img.ID, bundle.Release.Digest, config.String()) {
		return "", clusterapp.ErrImage
	}
	return img.ID, nil
}

// clusterAppImageID: id is the image the engine reports for a pull of the
// bundle's manifest digest (containerd image store) or of its config.
func clusterAppImageID(id, manifest, config string) bool {
	return id != "" && (id == manifest || id == config)
}

// Paths inside the sfc-web container (devel/design/cluster-apps.md 3). Its
// run directory is clusterapp.ContainerRunDir.
const (
	webContainerDataDir = "/var/lib/sfc-web"
	webContainerSealKey = "/run/secrets/seal-key"
)

func clusterAppDir(stateDir, app string) string { return filepath.Join(stateDir, "cluster-apps", app) }

// openClusterApps opens the cluster app owner whenever the network module runs, so
// a cluster app that node.yaml no longer enables is still removed.
func (r *Runtime) openClusterApps(c config.Node) error {
	if r.historicalOwner || r.network == nil || r.docker == nil {
		return nil
	}
	dir := filepath.Join(c.Node.StateDir, "cluster-apps")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	owner, err := clusterapp.OpenOwner(filepath.Join(dir, "journal.db"), r.docker, r.network)
	if err != nil {
		return err
	}
	owner.SetDNS(r.startClusterAppDNS)
	if r.clusterApps.stateDir == "" {
		r.clusterApps.stateDir = c.Node.StateDir
	}
	r.clusterApps.owner, r.clusterApps.images = owner, map[string]loadedClusterAppImage{}
	r.clusterApps.nat, r.egress = network.SetClusterApps, network.SetEgress
	r.egressDomains = newEgressDomains(network.SetEgress)
	r.egressDomains.failed = r.egressLookupFailed
	r.clusterApps.resolver = &clusterAppResolver{observe: r.egressDomains.Observe, exchange: services.ExchangeDNSUpstream}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.egressDomains.run(r.ctx)
	}()
	return nil
}

// reconcileClusterApps keeps each cluster app container as node.yaml says. A
// cluster app waits until this server's sfc-system Bridge is there and the
// cluster records this server as the one that runs it (claimClusterApps);
// one another server runs gets no container. While the Bridge drains, the
// container is removed so the Bridge can go.
func (r *Runtime) reconcileClusterApps(ctx context.Context, v cluster.View) error {
	// The list first: a container created in this pass starts with it.
	dnsErr := r.reconcileClusterAppDNS(ctx, v)
	target, err := r.reconcileWeb(ctx, v)
	if dnsErr != nil {
		err = errors.Join(err, fmt.Errorf("cluster app dns upstreams: %w", dnsErr))
	}
	// The web's cluster-wide address reaches its container only here, on
	// the server that runs it; any other server keeps no forward.
	// The host daemon has no container: nothing to forward to or to let out.
	pool := target
	if r.installation.config.ClusterApps.Web.Daemon() {
		pool = netip.AddrPort{}
	}
	var forwards []network.ClusterAppForward
	if cluster, ok := network.ClusterAppAddress(clusterapp.Web); ok && pool.IsValid() {
		in := r.systemTunnelDevice(v)
		forward := network.ClusterAppForward{Cluster: cluster, Pool: pool.Addr(), In: in}
		if in != "" {
			forward.To = r.clusterAppRegistryServices(v)
		}
		forwards = append(forwards, forward)
	}
	if r.clusterApps.nat != nil {
		if nerr := r.clusterApps.nat(forwards); nerr != nil {
			r.clusterApps.problems.set(clusterapp.Web, "failed", "address-unavailable")
			err = errors.Join(err, fmt.Errorf("cluster app address: %w", errClusterAppAddress))
		}
	}
	if eerr := r.setEgress(v, pool.Addr()); eerr != nil {
		err = errors.Join(err, fmt.Errorf("container egress: %w", eerr))
	}
	listen := ""
	if web := r.installation.config.ClusterApps.Web; web != nil && web.Enabled && target.IsValid() {
		listen = clusterAppListen(r.installation.config.BindAddress(), web.Port)
	}
	if perr := r.clusterApps.webPort.set(listen, target); perr != nil {
		r.clusterApps.problems.set(clusterapp.Web, "failed", "port-unavailable")
		err = errors.Join(err, fmt.Errorf("cluster app web port: %w", errClusterAppPort))
	}
	direct := ""
	if web := r.installation.config.ClusterApps.Web; web != nil && web.Enabled && target.IsValid() {
		direct = webDirectSocket(r.installation.config.Node.ManagementSocket)
	}
	if derr := r.clusterApps.webDirect.set(direct, target); derr != nil {
		// Only the SSH way in is lost; the app itself runs.
		logsub.Warnf(logsub.Web, "cluster app web: direct socket %s: %v", direct, derr)
	}
	return err
}

// systemTunnelDevice is this server's sfc-system TUN device, the one
// interface other servers' packets for a cluster address come in on ("" if
// it has none yet: then only this server's own connections reach the app).
func (r *Runtime) systemTunnelDevice(v cluster.View) string {
	key := tenancy.SourceIdentity{Kind: "tun", Network: tenancy.SystemNetwork, Node: r.installation.record.Root.Self.ID}.Key()
	o := v.State.Object(key)
	if !o.Present {
		return ""
	}
	spec, err := network.DecodeTunnel(o.Value)
	if err != nil {
		return ""
	}
	name, err := network.TunnelDeviceName(key, o.Generation, spec)
	if err != nil {
		return ""
	}
	return name
}

// reconcileWeb keeps the web container and gives where it listens once
// this server runs it.
func (r *Runtime) reconcileWeb(ctx context.Context, v cluster.View) (netip.AddrPort, error) {
	if r.clusterApps.owner == nil || r.installation == nil {
		return netip.AddrPort{}, nil
	}
	web := r.installation.config.ClusterApps.Web
	if web == nil || !web.Enabled {
		return netip.AddrPort{}, r.stopWeb(ctx)
	}
	resources, err := r.controlPolicy.Resources(v.State)
	if err != nil {
		return netip.AddrPort{}, err
	}
	node := r.installation.record.Root.Self.ID
	key := tenancy.SourceIdentity{Kind: "bridge", Network: tenancy.SystemNetwork, Node: node}.Key()
	o := v.State.Object(key)
	var member *tenancy.Network
	for _, m := range resources.Networks.SystemMembers() {
		if m.Node == node {
			member = &m
		}
	}
	bridge, decodeErr := network.DecodeBridge(o.Value)
	if !o.Present || decodeErr != nil || bridge.Lifecycle.Drain || member == nil || member.Draining {
		// Not joined yet (reconcileSystemNetwork joins), or leaving. A
		// join the cluster would refuse shows its reason meanwhile.
		if block := r.systemNetwork.blocked(); block != "" {
			r.clusterApps.problems.set(clusterapp.Web, "starting", block)
		} else {
			r.clusterApps.problems.set(clusterapp.Web, "", "")
		}
		return netip.AddrPort{}, r.stopWeb(ctx)
	}
	if _, refused := r.clusterApps.problems.refusedBy(clusterapp.Web); refused {
		r.clusterApps.problems.set(clusterapp.Web, "", "")
		return netip.AddrPort{}, r.stopWeb(ctx)
	}
	runner, addr, ok := resources.Networks.ClusterAppPoolAddress(clusterapp.Web, r.controlPolicy.SystemNetworkUsers(v.State, resources.Networks))
	if !ok || runner != node {
		// not claimed yet (claimClusterApps), or about to be refused
		r.clusterApps.problems.set(clusterapp.Web, "", "")
		return netip.AddrPort{}, r.stopWeb(ctx)
	}
	if web.Daemon() {
		target, err := r.runWebDaemon(ctx, *web)
		state, reason := clusterAppOutcome(err)
		r.clusterApps.problems.set(clusterapp.Web, state, reason)
		return target, err
	}
	err = r.leaveWebDaemon(ctx, *web)
	var spec clusterapp.ContainerSpec
	if err == nil {
		spec, err = r.webSpec(ctx, *web, key, o.Generation, addr, *member)
	}
	if err == nil {
		err = r.clusterApps.owner.Set(ctx, clusterapp.Web, &spec)
		if errors.Is(err, clusterapp.ErrImageNotFound) {
			// The Engine lost the image: pull it again next pass.
			delete(r.clusterApps.images, clusterapp.Web)
		}
	}
	state, reason := clusterAppOutcome(err)
	r.clusterApps.problems.set(clusterapp.Web, state, reason)
	if err != nil {
		return netip.AddrPort{}, err
	}
	return netip.AddrPortFrom(addr, clusterapp.WebDirectPort), nil
}

func (r *Runtime) webSpec(ctx context.Context, web config.ClusterAppWeb, bridge string, generation uint64, addr netip.Addr, member tenancy.Network) (clusterapp.ContainerSpec, error) {
	// Read the bundle every pass: a new image package with a new signed
	// release manifest takes effect without a sfcd rebuild, and its digest
	// changes the container's generation.
	bundle, err := openClusterAppImage(clusterapp.Web)
	if err != nil {
		return clusterapp.ContainerSpec{}, fmt.Errorf("cluster app web: %w", err)
	}
	pin := bundle.Release.Digest
	loaded := r.clusterApps.images[clusterapp.Web]
	if loaded.digest != pin || loaded.id == "" {
		id, err := r.pullClusterAppImage(ctx, clusterapp.Web, bundle)
		if err != nil {
			return clusterapp.ContainerSpec{}, fmt.Errorf("cluster app web: %w: %w", errClusterAppImageLoad, err)
		}
		loaded = loadedClusterAppImage{digest: pin, id: id}
		r.clusterApps.images[clusterapp.Web] = loaded
	}
	id := loaded.id
	dir := clusterAppDir(r.clusterApps.stateDir, clusterapp.Web)
	data := filepath.Join(dir, "data")
	uid := web.UID
	if uid == 0 {
		uid = clusterapp.DefaultUID
	}
	if err := ownedDir(data, int(uid)); err != nil {
		return clusterapp.ContainerSpec{}, err
	}
	cluster := r.controlPolicy.Cluster
	webAddress, ok := network.ClusterAppAddress(clusterapp.Web)
	if !ok {
		return clusterapp.ContainerSpec{}, errors.New("cluster app web: no cluster address")
	}
	s := clusterapp.ContainerSpec{
		Schema: 1, App: clusterapp.Web, Image: id, Digest: pin, Bridge: bridge, BridgeGeneration: generation, Address: addr,
		User: strconv.FormatUint(uint64(uid), 10) + ":" + strconv.FormatUint(uint64(uid), 10),
		Cmd: []string{
			"-socket", clusterapp.ContainerRunDir + "/sfcdp.sock",
			"-cluster", hex.EncodeToString(cluster[:]),
			"-node", r.installation.record.Root.Self.ID,
			"-node-key", hex.EncodeToString(r.Identity.Public[:]),
			"-data-dir", webContainerDataDir,
			"-listen", ":" + strconv.Itoa(int(clusterapp.WebPort)),
			"-acme-listen", ":" + strconv.Itoa(int(clusterapp.WebACMEPort)),
			// ingress dials the responder at web's cluster address, wherever
			// web runs; web fills it into the cluster setting itself
			"-acme-advertise", netip.AddrPortFrom(webAddress, clusterapp.WebACMEPort).String(),
			"-direct-listen", ":" + strconv.Itoa(int(clusterapp.WebDirectPort)),
		},
		Env: []string{"SFC_WEB_TRUSTED_PROXIES=" + trustedProxies(member)},
		Binds: []clusterapp.Bind{
			{Source: clusterapp.RunDir(r.clusterApps.stateDir, clusterapp.Web), Target: clusterapp.ContainerRunDir},
			{Source: data, Target: webContainerDataDir},
		},
	}
	if web.SealKeyFile != "" {
		// The container runs as uid, which cannot read a root-only key
		// file: it gets its own copy, owned by uid and readable only by it.
		key := filepath.Join(dir, "seal-key")
		if err := ownedCopy(web.SealKeyFile, key, int(uid)); err != nil {
			return clusterapp.ContainerSpec{}, fmt.Errorf("cluster app web: %w: %w", errClusterAppSealKey, err)
		}
		s.Binds = append(s.Binds, clusterapp.Bind{Source: key, Target: webContainerSealKey, ReadOnly: true})
		s.Env = append(s.Env, "SFC_WEB_SEAL_KEY_FILE="+webContainerSealKey)
	}
	return s, nil
}

// trustedProxies are the addresses ingress connects to sfc-web from: this
// server's own gateway on its pool, and the server addresses (the range's
// last /20, every server's tunnel address) other servers' ingress comes
// through. Other cluster apps sit in
// the pools and are not trusted.
func trustedProxies(member tenancy.Network) string {
	out := []string{network.ServerBlock.String()}
	for _, p := range member.Pools {
		out = append(out, p.Gateway.String())
	}
	return strings.Join(out, ",")
}

// ownedDir makes dir (0700) owned by uid. Its parent stays root's.
func ownedDir(dir string, uid int) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.Chown(dir, uid, uid); err != nil {
		return err
	}
	return os.Chmod(dir, 0700)
}

// ownedCopy keeps dst a copy of src (at most 64KiB) owned by uid with mode
// 0400, rewriting it only when the contents differ. dst's directory is root's.
func ownedCopy(src, dst string, uid int) error {
	raw, err := readSealKey(src)
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(dst); err == nil && bytes.Equal(old, raw) {
		if err = os.Chown(dst, uid, uid); err != nil {
			return err
		}
		return os.Chmod(dst, 0400)
	}
	tmp := dst + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Chown(tmp, uid, uid)
	}
	if err == nil {
		err = os.Chmod(tmp, 0400)
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// ensureSealKey makes the seal key file named in node.yaml when it is not
// there yet: 32 random bytes as hex, 0400, owned by the web container's
// UID (lab X9 2026-12-05: re-init made it by hand). An existing file is
// never replaced; a lost key stays lost (sfc-web then reports wrong-key and
// the sealed files are kept).
func ensureSealKey(path string, uid uint32) error {
	if _, err := os.Lstat(path); err == nil || !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	tmp := path + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
	if err != nil {
		return err
	}
	_, err = f.WriteString(hex.EncodeToString(key[:]) + "\n")
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chown(tmp, int(uid), int(uid))
	}
	if err == nil {
		err = os.Link(tmp, path) // never over a file made meanwhile
	}
	_ = os.Remove(tmp)
	if err != nil {
		return err
	}
	logsub.Warnf(logsub.Web, "cluster app web: made a new seal key at %s; back it up, sealed settings need it", path)
	return nil
}

// readSealKey reads node.yaml's seal key file: a regular, non-empty file of
// at most 64KiB.
func readSealKey(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > 64<<10 {
		return nil, fmt.Errorf("%s is not a regular non-empty file of at most 64KiB", path)
	}
	return os.ReadFile(path)
}

// shutdownClusterApps closes what this sfcd provides to the cluster app
// containers when it stops: the web port, direct socket, DNS and NAT. The
// containers keep running, so a restart or an upgrade does not take the web
// down for the whole time sfcd is away: the next sfcd keeps the container
// when its spec is the same, and replaces it only after the new image is
// loaded (reconcileWeb). Removing them is engine-stop's job.
func (r *Runtime) shutdownClusterApps() error {
	r.clusterApps.webPort.close()
	r.clusterApps.webDirect.close()
	r.clusterApps.resolver.close()
	var nat error
	if r.clusterApps.nat != nil {
		nat = r.clusterApps.nat(nil)
	}
	if r.egressDomains != nil {
		// No plans: later DNS answers open nothing, and the table goes.
		nat = errors.Join(nat, r.egressDomains.setPlans(nil))
	} else if r.egress != nil {
		nat = errors.Join(nat, r.egress(nil))
	}
	if r.clusterApps.owner == nil {
		return nat
	}
	return errors.Join(nat, r.clusterApps.owner.Close())
}

// clusterAppRegistryServices are the managed registries the web connects to
// directly (tech lead 2026-12-01): each enabled registry's owner server
// address and listen port, for a registry that another server owns. The web
// verifies TLS with the registry's authority name, as ingress re-encryption
// does. One on this server is not reached over the sfc-system TUN.
func (r *Runtime) clusterAppRegistryServices(v cluster.View) []netip.AddrPort {
	registries, err := r.controlPolicy.Registries(v.State)
	if err != nil {
		return nil
	}
	members, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return nil
	}
	servers := members.ServerAddresses()
	if r.installation == nil {
		return nil
	}
	self := r.installation.record.Root.Self.ID
	var out []netip.AddrPort
	for _, e := range registries.Entries() {
		listen, err := netip.ParseAddrPort(e.Spec.Address)
		server, known := servers[e.Spec.Node]
		if e.Deleted || !e.Spec.Enabled || e.Spec.Node == self || err != nil || !known || !network.ValidServerAddress(server) {
			continue
		}
		to := netip.AddrPortFrom(server, listen.Port())
		if !slices.Contains(out, to) {
			out = append(out, to)
		}
	}
	slices.SortFunc(out, func(a, b netip.AddrPort) int { return a.Compare(b) })
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}
