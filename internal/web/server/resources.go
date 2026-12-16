// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// Creating shared tenant resources (UI-50, UI-60/61, the Vault screen). The
// browser sends plain fields; the daemon builds the real sfcd payload,
// checks it with the product's own input decoder (control.InputChange) and
// sends it as one original operation of the caller: sign → store → send.
// Authority is sfcd's (TM(Network) / TM(Volumes) / Vault manage).
//
// The opId makes a create idempotent. The stored op keeps the digest of the
// browser body, so the same opId with the same body returns that op even
// after the collection revision moved, and with another body is 409.

// sharedCreate is the common path. build runs on the caller's connection
// and returns the action, the payload, Expected and the op target.
func (s *Server) sharedCreate(w http.ResponseWriter, r *http.Request, ws *webSession, opID string, body any,
	build func(ctx context.Context, c sfc.Conn, sess sfc.Session) (action string, payload any, expected uint64, target string, err error)) {
	s.sharedCreateHold(w, r, ws, opID, body, build, nil)
}

// rootedPayload: a payload whose plan names the root revision to sign with
// (registry maintenance plans give the maintenance root, as userauth
// picks per command key).
type rootedPayload struct {
	payload any
	root    uint64
}

// requestPayload: a payload whose signed operation must carry this
// RequestID (a sealed provider key names the write it goes into).
type requestPayload struct {
	payload any
	request string
}

// sfcdPayload: a payload sfcd itself wrote (an approval item's Approve or
// Deny command). It is sent as given: the web's input check knows only
// the payloads the web builds, and sfcd checks it on submit.
type sfcdPayload struct{ raw json.RawMessage }

// holdFunc decides, for a signed original not yet sent, whether to keep it
// in web bbolt instead of sending it now (it then fills o's job fields and
// state); false sends it as usual.
type holdFunc func(ctx context.Context, c sfc.Conn, o *store.Op, op sfc.SignedOp) (bool, error)

// sharedCreateHold is sharedCreate with a hold step between signing and
// sending (build-secret approvals).
func (s *Server) sharedCreateHold(w http.ResponseWriter, r *http.Request, ws *webSession, opID string, body any,
	build func(ctx context.Context, c sfc.Conn, sess sfc.Session) (action string, payload any, expected uint64, target string, err error), hold holdFunc) {
	s.sharedCreateWith(w, r, ws, opID, body, build, hold, nil)
}

// sharedCreateWith is sharedCreateHold whose reply for a change sent by
// THIS request (not a replayed opId) also carries extra(o)'s fields
// (an invitation's one-time link).
func (s *Server) sharedCreateWith(w http.ResponseWriter, r *http.Request, ws *webSession, opID string, body any,
	build func(ctx context.Context, c sfc.Conn, sess sfc.Session) (action string, payload any, expected uint64, target string, err error), hold holdFunc,
	extra func(o *store.Op) map[string]any) {
	tenant := r.PathValue("t")
	if !uuidRE.MatchString(opID) {
		writeError(w, http.StatusBadRequest, "bad-request", "opId must be a lowercase UUID v4")
		return
	}
	reason, err := opReasonOf(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad-request", err.Error())
		return
	}
	raw, _ := json.Marshal(struct {
		Path   string
		Body   any
		Reason *store.OpReason `json:",omitempty"`
	}{r.URL.Path, body, reason})
	sum := sha256.Sum256(raw)
	dg := hex.EncodeToString(sum[:])
	if old, err := s.opt.Store.GetOp(ws.user.ID, opID); err == nil {
		if old.Digest != dg {
			writeError(w, http.StatusConflict, "op-conflict", "this opId was already used for a different change")
			return
		}
		writeJSON(w, opStatus(old), map[string]any{"op": viewOp(old)})
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}

	ctx, cancel := s.callCtx(r)
	defer cancel()
	var o *store.Op
	var replayed bool
	err = ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		sess, ok := c.Session()
		if !ok {
			return &sfc.Error{Code: sfc.CodeNotLoggedIn, Method: "session"}
		}
		action, payload, expected, target, err := build(ctx, c, sess)
		if err != nil {
			return err
		}
		var planRoot uint64
		if rp, ok := payload.(rootedPayload); ok {
			payload, planRoot = rp.payload, rp.root
		}
		var revertOf, restores string
		if rp, ok := payload.(opPayload); ok {
			payload, revertOf, restores = rp.payload, rp.revertOf, rp.restores
			if rp.tenant != "" {
				tenant = rp.tenant
			}
		}
		request := ""
		if rp, ok := payload.(requestPayload); ok {
			payload, request = rp.payload, rp.request
		}
		sfcdMade := false
		if rp, ok := payload.(sfcdPayload); ok {
			payload, sfcdMade = rp.raw, true
		}
		p, _ := json.Marshal(payload)
		ch := sfc.Change{Schema: 1, Action: action, Principal: ws.user.ID, Expected: expected, Payload: p}
		if !mockAction(action) && !sfcdMade {
			doc, _ := json.Marshal(control.ChangeDocument{Schema: 1, Action: action, Expected: expected, Payload: p})
			if ch, err = control.InputChange(doc, ws.user.ID); err != nil {
				return &httpErr{http.StatusUnprocessableEntity, "invalid", action + ": the values do not make a valid request"}
			}
		}
		who, err := c.Whoami(ctx)
		if err != nil {
			return err
		}
		o = &store.Op{ID: opID, User: ws.user.ID, Username: ws.user.Username, RequestID: request, Action: action, Tenant: tenant, Target: target, Digest: dg, Reason: reason, RevertOf: revertOf, Restores: restores}
		root := who.RootFor(action)
		if planRoot != 0 {
			root = planRoot
		}
		var existing *store.Op
		replayed = false
		if hold == nil {
			existing, err = s.sendStored(ctx, c, o, ch, root)
		} else {
			existing, err = s.prepareHold(ctx, c, o, ch, root, hold)
		}
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.Digest != dg {
				return &httpErr{http.StatusConflict, "op-conflict", "this opId was already used for a different change"}
			}
			o, replayed = existing, true
		}
		return nil
	})
	if err == nil {
		s.log.Info("create", "user", ws.user.Username, "action", o.Action, "tenant", tenant, "target", o.Target, "op", o.ID, "state", o.State)
		out := map[string]any{"op": viewOp(o)}
		if extra != nil && !replayed {
			for k, v := range extra(o) {
				out[k] = v
			}
		}
		writeJSON(w, opStatus(o), out)
		return
	}
	s.writeOpOutcome(w, ws, nil, 0, err)
}

// mockAction reports an action the product input decoder
// (control.InputChange) cannot check, so sfcd's result decides: one sfcd
// does not have yet (REQ mock), or one sfcd takes only through its own
// typed command (the certificate store's delete/disable, built here as
// control.CertificateSelection).
func mockAction(action string) bool {
	switch action {
	case sfc.ActionDeleteCertificate, sfc.ActionDisableCertificate:
		return true
	case sfc.ActionSetAccountScope, sfc.ActionCordonNode, sfc.ActionUncordonNode, sfc.ActionPruneNodeImages,
		sfc.ActionDrainNode, sfc.ActionDemoteNode, sfc.ActionRotateNodeIdentity, sfc.ActionForceRemoveNode,
		sfc.ActionIngressBlock, sfc.ActionIngressUnblock, sfc.ActionIngressBlockExtend,
		sfc.ActionSetNodeGateways, sfc.ActionDrainIngress, sfc.ActionUndrainIngress,
		sfc.ActionRaftCompact,
		sfc.ActionPutProviderAccount, sfc.ActionRemoveProviderAccount, sfc.ActionMarkProviderUse, sfc.ActionUnmarkProviderUse,
		sfc.ActionSetVPSAccount, sfc.ActionCreateVPSNode, sfc.ActionStopVPSNode, sfc.ActionStartVPSNode, sfc.ActionDeleteVPSNode, sfc.ActionSetVPSNodeCap,
		sfc.ActionAttachOwnedVPS, sfc.ActionDetachOwnedVPS, sfc.ActionSetOwnedVPS,
		sfc.ActionSetNodeShellPolicy, sfc.ActionSetNodeShellNode, sfc.ActionSetNodeShellGrant, sfc.ActionCloseNodeShell:
		return true
	}
	return false
}

func invalid(msg string) error { return &httpErr{http.StatusUnprocessableEntity, "invalid", msg} }

// systemRange: a tenant network may not use the system network's range.
// sfcd refuses it too (result reason system-range-overlap), also for a
// range an administrator changed; this checks the default range.
func systemRange(field string) error {
	return &httpErr{http.StatusUnprocessableEntity, "system-range", field + ": " + network.SystemRange.String() + " is the system network (sfc-system)"}
}

func validName(s string) bool { return certNameRE.MatchString(s) }

// netPool is one server's address pool "main": an IPv4 network (at most
// /29), its gateway (default the first host) and the MTU.
func netPool(cidr, gateway string, mtu int) (tenancy.Subnet, error) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil || !prefix.Addr().Is4() || prefix != prefix.Masked() || prefix.Bits() > 29 {
		return tenancy.Subnet{}, invalid("cidr: an IPv4 network such as 10.40.0.0/24 (at most /29)")
	}
	if prefix.Overlaps(network.SystemRange) {
		return tenancy.Subnet{}, systemRange("cidr")
	}
	gw := prefix.Addr().Next()
	if gateway != "" {
		if gw, err = netip.ParseAddr(gateway); err != nil || !prefix.Contains(gw) || gw == prefix.Addr() {
			return tenancy.Subnet{}, invalid("gateway must be a host address inside cidr")
		}
	}
	return tenancy.Subnet{ID: "main", Prefix: prefix, Gateway: gw, MTU: mtu}, nil
}

// POST /t/{t}/networks: a network (Expected is Networks.Revision).
//
//	{opId, kind:"tun", name, members:[{node, cidr, gateway?}], mtu?, toggles?}
//	  → create-tun-network: one network on one or more servers (a
//	    one-server network is one member; toggles.local keeps it there). Each
//	    server has its own pool; its tunnel address is the server's own
//	    address, which sfcd fills in.
func (s *Server) handleCreateNetwork(w http.ResponseWriter, r *http.Request, ws *webSession) {
	type member struct {
		Node    string `json:"node"`
		CIDR    string `json:"cidr"`
		Gateway string `json:"gateway,omitempty"`
	}
	var req struct {
		OpID    string   `json:"opId"`
		Kind    string   `json:"kind,omitempty"`
		Name    string   `json:"name"`
		Node    string   `json:"node,omitempty"`
		CIDR    string   `json:"cidr,omitempty"`
		Gateway string   `json:"gateway,omitempty"`
		MTU     int      `json:"mtu,omitempty"`
		Members []member `json:"members,omitempty"`
		// Toggles: tun network toggles to turn on or off, by name
		// (tenancy.NetworkToggles; "local": kept on one server).
		Toggles map[string]bool `json:"toggles,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant := r.PathValue("t")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		if !validName(req.Name) {
			return "", nil, 0, "", invalid("name: lowercase letters, digits and '-'")
		}
		mtu := req.MTU
		if mtu == 0 {
			mtu = 1500
		}
		if mtu < 1280 || mtu > 9000 {
			return "", nil, 0, "", invalid("mtu: 1280..9000")
		}
		var action string
		var payload any
		switch req.Kind {
		case "tun":
			d, err := tunDefinition(tenant, req.Name, mtu, func(yield func(node, cidr, gateway string) error) error {
				if req.Node != "" || req.CIDR != "" || len(req.Members) == 0 || len(req.Members) > 32 {
					return invalid("a tun network has 1..32 members and no top-level node or cidr")
				}
				for _, m := range req.Members {
					if err := yield(m.Node, m.CIDR, m.Gateway); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return "", nil, 0, "", err
			}
			for _, t := range tenancy.NetworkToggles() {
				on := req.Toggles[string(t)]
				if !tenancy.ToggleAllowed(t, on, len(d.Members)) {
					return "", nil, 0, "", invalid(fmt.Sprintf("toggles.%s: %v is not allowed with %d nodes", t, on, len(d.Members)))
				}
				if on {
					d.Toggles = append(d.Toggles, t)
				}
			}
			for name := range req.Toggles {
				if !slices.Contains(tenancy.NetworkToggles(), tenancy.NetworkToggle(name)) {
					return "", nil, 0, "", invalid(fmt.Sprintf("toggles: one of %v", tenancy.NetworkToggles()))
				}
			}
			action, payload = sfc.ActionCreateTUNNetwork, d
		default:
			return "", nil, 0, "", invalid(`kind: "tun" (a network on one server is a tun network with one member; toggles.local keeps it there)`)
		}
		p, err := screenResources(ctx, c, tenant, "")
		if err != nil {
			return "", nil, 0, "", err
		}
		return action, payload, p.Collection, req.Name, nil
	})
}

// tunDefinition builds create-tun-network's payload. Owners and tunnel
// addresses (each server's own) are left for sfcd to fill; the gateway
// mode is sfcd's default.
func tunDefinition(tenant, name string, mtu int, members func(yield func(node, cidr, gateway string) error) error) (tenancy.TUNDefinition, error) {
	d := tenancy.TUNDefinition{Tenant: tenant, Name: name}
	seen := map[string]bool{}
	err := members(func(node, cidr, gateway string) error {
		if !validName(node) || seen[node] {
			return invalid("members[].node: distinct node names (lowercase letters, digits and '-')")
		}
		seen[node] = true
		pool, err := netPool(cidr, gateway, mtu)
		if err != nil {
			return err
		}
		d.Members = append(d.Members, tenancy.TUNNode{Node: node, Pools: []tenancy.Subnet{pool}})
		return nil
	})
	if err != nil {
		return d, err
	}
	for i, a := range d.Members {
		for _, b := range d.Members[i+1:] {
			if a.Pools[0].Prefix.Overlaps(b.Pools[0].Prefix) {
				return d, invalid("member pools must not overlap each other")
			}
		}
	}
	return d, nil
}

// netipLast is the last address of an IPv4 prefix (its broadcast).
func netipLast(p netip.Prefix) netip.Addr {
	a := p.Addr().As4()
	v := uint32(a[0])<<24 | uint32(a[1])<<16 | uint32(a[2])<<8 | uint32(a[3])
	v |= 1<<(32-p.Bits()) - 1
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// POST /t/{t}/networks/{name}/dns {opId, zone, upstreamMode?, upstreams?,
// ttl?, negativeTtl?, reverse?, enabled?, expected?}: configure-network-dns,
// a full policy replacement. upstreamMode "follow" uses the tenant's (and
// cluster's) upstream DNS setting, "own" replaces it with upstreams (at
// most 4; the apps' own additions still come after and denies still win).
// upstreams without upstreamMode picks own when not empty, else follow. sfcd runs managed DNS only on tun networks. expected is the
// row's DNS.Revision (0 the first time). Limits are fixed web defaults.
func (s *Server) handleNetworkDNS(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID        string    `json:"opId"`
		Zone        string    `json:"zone"`
		Mode        string    `json:"upstreamMode,omitempty"`
		Upstreams   *[]string `json:"upstreams,omitempty"`
		TTL         *uint32   `json:"ttl,omitempty"`
		NegativeTTL *uint32   `json:"negativeTtl,omitempty"`
		Reverse     *bool     `json:"reverse,omitempty"`
		Enabled     *bool     `json:"enabled,omitempty"`
		Expected    uint64    `json:"expected,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant, name := r.PathValue("t"), r.PathValue("name")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		if !validName(name) {
			return "", nil, 0, "", invalid("network name")
		}
		zone, err := services.Domain(req.Zone)
		if err != nil || len(zone) > 200 {
			return "", nil, 0, "", invalid("zone: a domain name such as shop.internal")
		}
		// start from the current policy, so fields the request leaves out
		// (and the ones the screen never sets) stay as they are
		p := services.ManagedDNSPolicy{TTL: services.DefaultDNSTTL, NegativeTTL: services.DefaultDNSNegativeTTL, Transports: []string{"udp", "tcp"}, Upstreams: []netip.AddrPort{},
			MaxQueries: 64, MaxCacheEntries: 512, MaxResponseBytes: 4096, MaxConnections: 64, RequestTimeoutMS: 5000}
		n, _, err := findNetwork(ctx, c, tenant, name)
		if err != nil {
			return "", nil, 0, "", err
		}
		if n.DNS != nil && n.DNS.Policy.Transports != nil {
			p = n.DNS.Policy
		}
		// names added by hand move with the zone
		if old, err := services.Domain(p.Zone); err == nil && old != zone && len(p.Records) > 0 {
			clientZone := ""
			if p.ClientZone != "" {
				clientZone, _ = services.Domain(p.ClientZone)
			}
			if p.Records, err = services.MoveDNSRecords(p.Records, old, zone, clientZone); err != nil {
				return "", nil, 0, "", invalid("zone: the names added by hand do not fit the new zone")
			}
		}
		p.Zone, p.Enabled = zone, req.Enabled == nil || *req.Enabled
		if req.Reverse != nil {
			p.Reverse = *req.Reverse
		}
		if req.TTL != nil {
			p.TTL = *req.TTL
			if req.NegativeTTL == nil {
				p.NegativeTTL = min(p.NegativeTTL, p.TTL)
			}
		}
		if req.NegativeTTL != nil {
			p.NegativeTTL = *req.NegativeTTL
		}
		if p.TTL == 0 || p.TTL > 3600 || p.NegativeTTL == 0 || p.NegativeTTL > p.TTL {
			return "", nil, 0, "", invalid("ttl: 1..3600, negativeTtl: 1..ttl")
		}
		mode := req.Mode
		if mode == "" && req.Upstreams != nil {
			mode = "follow"
			if len(*req.Upstreams) > 0 {
				mode = "own"
			}
		}
		switch mode {
		case "":
		case "follow":
			if req.Upstreams != nil && len(*req.Upstreams) > 0 {
				return "", nil, 0, "", invalid("upstreams: a network that follows its tenant keeps no list of its own")
			}
			p.UpstreamMode, p.Upstreams = services.UpstreamsFollow, []netip.AddrPort{}
		case "own":
			if req.Upstreams != nil {
				rec, err := netpolicy.DNS.Normalize(netpolicy.Network, *req.Upstreams, nil)
				if err != nil {
					return "", nil, 0, "", dnsChangeError(err)
				}
				p.Upstreams = []netip.AddrPort{}
				for _, u := range rec.Allow {
					p.Upstreams = append(p.Upstreams, netip.MustParseAddrPort(u))
				}
			}
			p.UpstreamMode = services.UpstreamsOwn
		default:
			return "", nil, 0, "", invalid("upstreamMode: follow or own")
		}
		if p.Upstreams == nil {
			p.Upstreams = []netip.AddrPort{}
		}
		d := services.ManagedDNSDefinition{Schema: 1, Tenant: tenant, Network: name, Policy: p}
		return sfc.ActionConfigureNetworkDNS, d, req.Expected, name, nil
	})
}

// POST /t/{t}/volumes: a data store.
//
//	{opId, kind:"managed", name, app, node, uid, gid, mode?(octal text), capacityBytes?}
//	  → begin-volume-create in the app's namespace (the server makes the directory)
//	{opId, kind:"fixed", name, node, storage, path, capacityBytes?, rootGeneration?}
//	  → register-fixed-volume: an existing directory under an approved
//	    storage root of the server (data is never created or deleted)
func (s *Server) handleCreateVolume(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID           string `json:"opId"`
		Kind           string `json:"kind"`
		Name           string `json:"name"`
		App            string `json:"app,omitempty"`
		Node           string `json:"node"`
		UID            uint32 `json:"uid,omitempty"`
		GID            uint32 `json:"gid,omitempty"`
		Mode           string `json:"mode,omitempty"`
		Storage        string `json:"storage,omitempty"`
		Path           string `json:"path,omitempty"`
		CapacityBytes  uint64 `json:"capacityBytes,omitempty"`
		RootGeneration uint64 `json:"rootGeneration,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant := r.PathValue("t")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, sess sfc.Session) (string, any, uint64, string, error) {
		if !validName(req.Name) || !validName(req.Node) {
			return "", nil, 0, "", invalid("name and node: lowercase letters, digits and '-'")
		}
		if req.CapacityBytes > 1<<40 {
			return "", nil, 0, "", invalid("capacityBytes: at most 1 TiB")
		}
		scope := volumes.Scope{Cluster: sess.Cluster, Tenant: tenant, ID: req.Name, Generation: 1}
		switch req.Kind {
		case "managed":
			if !validName(req.App) {
				return "", nil, 0, "", invalid("app: the app namespace the data store belongs to")
			}
			if req.UID == 0 || req.GID == 0 || req.UID == 1<<32-1 || req.GID == 1<<32-1 {
				return "", nil, 0, "", invalid("uid and gid must be non-root")
			}
			mode := uint32(0o750)
			if req.Mode != "" {
				m, err := strconv.ParseUint(req.Mode, 8, 32)
				if err != nil || m&0o700 != 0o700 || m&^0o770 != 0 {
					return "", nil, 0, "", invalid("mode: 0700, 0750 or 0770")
				}
				mode = uint32(m)
			}
			scope.App = req.App
			if err := volumeCreateBudget(ctx, c, tenant, req.Node, req.CapacityBytes); err != nil {
				return "", nil, 0, "", err
			}
			q := control.VolumeCreate{Scope: scope, Node: req.Node, UID: req.UID, GID: req.GID, Mode: mode, QuotaMode: "observe", CapacityBytes: req.CapacityBytes}
			return sfc.ActionBeginVolumeCreate, q, 0, req.Name, nil
		case "fixed":
			if !validName(req.Storage) {
				return "", nil, 0, "", invalid("storage is required")
			}
			// A path written without a leading "/" is relative to the tenant's
			// directory under the storage root (<root>/tenants/<tenant>/<path>);
			// left out, it is the volume's name. sfcd resolves it from the
			// committed root, so the daemon sends it as written.
			if req.Path == "" {
				req.Path = req.Name
			}
			relative := nodestorage.RelativeRegisterPath(req.Path)
			if relative && !nodestorage.ValidRegisterRel(req.Path) {
				return "", nil, 0, "", &httpErr{http.StatusUnprocessableEntity, "fixed-path-invalid", "path must be a clean relative path without '..' (letters, digits, '.', '_' and '-', at most 8 levels), or the full path below the storage root"}
			}
			// The root generation pins the approved storage root. Only a
			// system admin can read node-storage today (REQUEST.md REQ-30);
			// others pass rootGeneration and sfcd checks it exactly.
			gen := req.RootGeneration
			fixedPath := req.Path
			root, err := findStorageRoot(ctx, c, req.Node, req.Storage)
			switch {
			case err == nil && root != nil:
				if root.Draining || !root.Definition.Allows(tenant) {
					return "", nil, 0, "", invalid("storage root " + req.Storage + " on " + req.Node + " is not approved for this tenant")
				}
				if gen != 0 && gen != root.Generation {
					return "", nil, 0, "", invalid("rootGeneration does not match the storage root")
				}
				gen = root.Generation
				if !relative && (fixedPath != path.Clean(fixedPath) || fixedPath == root.Definition.Path || !strings.HasPrefix(fixedPath, strings.TrimSuffix(root.Definition.Path, "/")+"/")) {
					return "", nil, 0, "", &httpErr{http.StatusUnprocessableEntity, "fixed-path-outside-root", "path must be a clean directory below the storage root " + root.Definition.Path}
				}
			case err == nil:
				return "", nil, 0, "", invalid("no storage root " + req.Storage + " on " + req.Node)
			case errors.Is(err, sfc.ErrDenied):
				if gen == 0 {
					return "", nil, 0, "", &httpErr{http.StatusUnprocessableEntity, "storage-root-unknown", "only a system administrator can read storage roots; pass rootGeneration"}
				}
				if !relative && (fixedPath != path.Clean(fixedPath) || fixedPath == "/") {
					return "", nil, 0, "", &httpErr{http.StatusUnprocessableEntity, "fixed-path-not-absolute", "path must be the directory's full, clean path below the storage root"}
				}
			default:
				return "", nil, 0, "", err
			}
			if err := volumeCreateBudget(ctx, c, tenant, req.Node, req.CapacityBytes); err != nil {
				return "", nil, 0, "", err
			}
			q := control.VolumeFixedRegister{Scope: scope, Node: req.Node, Storage: req.Storage, Path: fixedPath, RootGeneration: gen, QuotaMode: "observe", CapacityBytes: req.CapacityBytes}
			return sfc.ActionRegisterFixedVolume, q, 0, req.Name, nil
		}
		return "", nil, 0, "", invalid(`kind: "managed" or "fixed"`)
	})
}

// POST /t/{t}/vault {opId, realm?(default the tenant), parent, id,
// kind:"secret"|"group", profile?, object?, keys?}: vault-create. Only the
// metadata (name, place, keys); values and a Group password are written
// separately (vault_write.go, SecretInput). Expected is the Vault tree revision.
func (s *Server) handleCreateVault(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID    string   `json:"opId"`
		Realm   string   `json:"realm,omitempty"`
		Parent  string   `json:"parent"`
		ID      string   `json:"id"`
		Kind    string   `json:"kind"`
		Profile string   `json:"profile,omitempty"`
		Object  string   `json:"object,omitempty"`
		Keys    []string `json:"keys,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tenant := r.PathValue("t")
	if req.Realm == "" {
		req.Realm = tenant
	}
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		if req.Realm != tenant {
			return "", nil, 0, "", invalid("realm must be this tenant")
		}
		o := secrets.Object{ID: req.ID, Parent: req.Parent}
		switch req.Kind {
		case "group":
			if req.Profile != "" || req.Object != "" || len(req.Keys) != 0 {
				return "", nil, 0, "", invalid("a group has no profile, object or keys")
			}
			o.Kind = secrets.Group
		case "secret":
			if len(req.Keys) == 0 || len(req.Keys) > 64 {
				return "", nil, 0, "", invalid("keys: 1..64 names")
			}
			keys := slices.Clone(req.Keys)
			slices.Sort(keys)
			o.Kind, o.Reference = secrets.Secret, secrets.Reference{Profile: req.Profile, Object: req.Object, Keys: keys}
		default:
			return "", nil, 0, "", invalid(`kind: "secret" or "group"`)
		}
		p, err := c.Vault(ctx, tenant, "")
		if err != nil {
			return "", nil, 0, "", err
		}
		if p.Collection == 0 && len(p.Items) == 0 {
			// sfcd would refuse with a bare condition failure (qa4): say
			// what is missing instead, before anything is signed.
			return "", nil, 0, "", &httpErr{http.StatusConflict, "vault-not-initialized", "this Vault has no tree yet: create it with its root group first (POST …/vault/init)"}
		}
		return sfc.ActionVaultCreate, control.VaultObject{Realm: req.Realm, Object: o}, p.Collection, req.Parent + "/" + req.ID, nil
	})
}

// findStorageRoot returns the storage root id on node (nil when none).
func findStorageRoot(ctx context.Context, c sfc.Conn, node, id string) (*sfc.StorageRoot, error) {
	after := ""
	for {
		p, err := c.NodeStorage(ctx, node, after)
		if err != nil {
			return nil, err
		}
		for i := range p.Items {
			if p.Items[i].Definition.ID == id {
				return &p.Items[i], nil
			}
		}
		if p.Next == "" {
			return nil, nil
		}
		after = p.Next
	}
}

// volumeCreateBudget is sfcli's check before begin-volume-create: a size
// needs both the tenant's and the node-wide volume budget on that node, and
// a node with a budget needs a size. sfcd refuses either case with only a
// failed condition, so the web says which one first.
func volumeCreateBudget(ctx context.Context, c sfc.Conn, tenant, node string, size uint64) error {
	rows, err := readBackupLimits(ctx, c, tenant, node)
	if err != nil {
		return err
	}
	var own *control.PublicBackupLimit
	for i := range rows {
		if rows[i].Tenant == tenant && rows[i].Node == node {
			own = &rows[i]
		}
	}
	// sfcd's rule: a tenant with its own original limit on the node needs
	// both that and the node-wide one; a tenant without one shares the
	// node-wide limit alone. Size 0 only where neither exists.
	tenantBudget := own != nil && own.Original != nil
	clusterBudget, clusterKnown := own != nil && own.GlobalOriginal, own != nil
	if own == nil {
		// The tenant read has a row only where the tenant has its own
		// limit, so a node-wide budget alone is not on it. A session that
		// may read the cluster rows (system administrator) sees it there;
		// for others sfcd decides (VOLUME_SIZE_REQUIRED, VOLUME_LIMIT_MISSING).
		if global, err := readBackupLimits(ctx, c, "", node); err == nil {
			clusterKnown = true
			for _, g := range global {
				if g.Tenant == "" && g.Node == node && g.Original != nil {
					clusterBudget = true
				}
			}
		} else if !errors.Is(err, sfc.ErrDenied) && !errors.Is(err, sfc.ErrInvalid) {
			return err
		}
	}
	switch {
	case size == 0 && (tenantBudget || clusterBudget):
		return invalidCode("VOLUME_SIZE_REQUIRED", node+" has a data store budget: give capacityBytes")
	case size != 0 && clusterKnown && !clusterBudget:
		return invalidCode("VOLUME_LIMIT_MISSING", node+" has no node-wide data store budget: a system administrator sets one first, or leave out capacityBytes")
	}
	return nil
}
