// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// VPNMethod reads the virtual apps and the client addresses reserved in them
// from this server's view (both are committed Raft books). A system
// administrator reads every tenant; anyone else names a tenant they may read
// and sees the apps of it and their own addresses only.
var _ = define(api.VPNMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q control.VPNQuery) (control.VPNPage, string) {
	c, issuer, ok := s.accountCatalog(view, session)
	if !ok {
		return control.VPNPage{}, "unavailable"
	}
	now := time.Now().Unix()
	all := c.AuthorizeSession(session, s.Policy.Cluster, issuer, now, "", access.ManageCluster, "") == nil
	own := !all && q.Tenant == ""
	if !all && !own && c.AuthorizeSession(session, s.Policy.Cluster, issuer, now, q.Tenant, access.Read, "") != nil {
		return control.VPNPage{}, "denied"
	}
	apps, err := s.Policy.VirtualApps(view.State)
	if err != nil {
		return control.VPNPage{}, "unavailable"
	}
	addresses, err := s.Policy.VPNAddresses(view.State)
	if err != nil {
		return control.VPNPage{}, "unavailable"
	}
	if own {
		// Without a tenant a reader sees nothing of the tenants' declarations,
		// only the addresses their own keys hold (a revoke gives them back).
		apps.Apps, addresses.Pools = nil, nil
	}
	page := control.VPNPageOf(apps, addresses, q, all, session.User)
	if q.App != "" {
		if a, ok := apps.Lookup(q.Tenant, q.App); ok && !own {
			cfg, err := s.Policy.VPNConfigOf(view.State, a)
			if err != nil {
				return control.VPNPage{}, "unavailable"
			}
			s.askEntranceKeys(ctx, view, &cfg)
			page.Config = &cfg
		}
	}
	return page, "ok"
})

// entranceAsk bounds the question to one entrance node: an entrance that does
// not answer in time is left out of the settings with its reason.
const entranceAsk = 4 * time.Second

// askEntranceKeys asks each entrance node live for the public key of its sfvd
// (the key is in no book: only sfvd holds it). The answers are what the node
// says now: an entrance that cannot be asked, whose sfvd is not there, holds no
// key or cannot serve WireGuard gets a reason and no key. Nothing is stored.
func (s Service) askEntranceKeys(ctx context.Context, view cluster.View, cfg *control.VPNConfigView) {
	var wg sync.WaitGroup
	for i := range cfg.Entrances {
		e := &cfg.Entrances[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			why, ok := s.askEntrance(ctx, view, e)
			if !ok {
				e.Reasons = append(e.Reasons, why)
			}
		}()
	}
	wg.Wait()
}

func (s Service) askEntrance(ctx context.Context, view cluster.View, e *control.VPNEntranceView) (string, bool) {
	if s.VPNKeyer == nil {
		return control.VPNReasonUnreachable, false
	}
	owner, err := s.Policy.NodeOwner(view.State, e.Node)
	if err != nil {
		logsub.Changed(logsub.Vault, "vpn-config/owner/"+e.Node, "vpn config: node %s is not a member the cluster knows", e.Node)
		return control.VPNReasonUnreachable, false
	}
	actx, cancel := context.WithTimeout(ctx, entranceAsk)
	defer cancel()
	r, err := s.VPNKeyer(actx, api.VPNKeyQuery{Node: e.Node, Op: api.VPNKeyShow}, owner)
	if err != nil {
		logsub.Changed(logsub.Vault, "vpn-config/ask/"+e.Node, "vpn config: node %s could not be asked for its server key: %v", e.Node, err)
		return control.VPNReasonUnreachable, false
	}
	logsub.ClearChanged(logsub.Vault, "vpn-config/ask/"+e.Node)
	return applyEntranceKey(e, r)
}

// applyEntranceKey puts what a node's sfvd reported on the entrance, or says
// why the entrance cannot be used.
func applyEntranceKey(e *control.VPNEntranceView, r api.VPNKeyReply) (string, bool) {
	switch {
	case !r.Online:
		return control.VPNReasonOffline, false
	case !r.Reported:
		return control.VPNReasonNotReported, false
	case !slices.Contains(r.Protocols, "wireguard"):
		return control.VPNReasonProtocol, false
	case r.PublicKey == "" || r.Current == "":
		return control.VPNReasonNoKey, false
	}
	e.KeyID, e.PublicKey, e.SFVD = r.Current, r.PublicKey, r.SFVD
	return "", true
}

// VPN reads the virtual apps and the reserved client addresses.
func (c Client) VPN(ctx context.Context, peer sfcp.Peer, session access.Session, q control.VPNQuery) (control.VPNPage, error) {
	if !q.Valid() {
		return control.VPNPage{}, sfcp.ErrAdmission
	}
	page, err := call(ctx, c, peer, session, api.VPNMethod, q)
	if err != nil {
		return control.VPNPage{}, err
	}
	if page.Schema != 1 {
		return control.VPNPage{}, sfcp.ErrFrame
	}
	for _, a := range page.Apps {
		if q.Tenant != "" && a.Tenant != q.Tenant {
			return control.VPNPage{}, sfcp.ErrFrame
		}
	}
	for _, a := range page.Addresses {
		if q.Tenant != "" && a.Tenant != q.Tenant {
			return control.VPNPage{}, sfcp.ErrFrame
		}
	}
	return page, nil
}
