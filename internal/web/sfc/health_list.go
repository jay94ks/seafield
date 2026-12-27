// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/userauth"
)

// ErrNoHealthList: not every member of the cluster has member-health-list-v1.
var ErrNoHealthList = errors.New("the cluster does not have the health lists")

func (c *realConn) QueryIngressHealthList(ctx context.Context, q control.IngressHealthListQuery) (control.IngressHealthList, error) {
	if ok, err := c.clusterHas(ctx, buildinfo.MemberHealthListV1); err != nil {
		return control.IngressHealthList{}, err
	} else if !ok {
		return control.IngressHealthList{}, ErrNoHealthList
	}
	return realCall(ctx, c, "ingress-health-list", func(u userauth.Client, s access.Session) (control.IngressHealthList, error) {
		return u.IngressHealthList(ctx, c.peer, s, q)
	})
}

func (c *realConn) NodeDrains(ctx context.Context) (control.NodeDrains, error) {
	if ok, err := c.clusterHas(ctx, buildinfo.MemberHealthListV1); err != nil {
		return control.NodeDrains{}, err
	} else if !ok {
		return control.NodeDrains{}, ErrNoHealthList
	}
	return realCall(ctx, c, "node-drains", func(u userauth.Client, s access.Session) (control.NodeDrains, error) {
		return u.NodeDrains(ctx, c.peer, s)
	})
}

func (c *fakeConn) hasHealthList() bool {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	return c.f.version != nil && hasFeature(c.f.version.ClusterFeatures, buildinfo.MemberHealthListV1)
}

// The fake's answers come from the same data as IngressHealth and
// NodeDrainStatus, once its server-version names the feature.
func (c *fakeConn) QueryIngressHealthList(ctx context.Context, q control.IngressHealthListQuery) (control.IngressHealthList, error) {
	const m = "ingress-health-list"
	if !c.hasHealthList() {
		return control.IngressHealthList{}, ErrNoHealthList
	}
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return control.IngressHealthList{}, err
	}
	admin := c.f.w.admin(user)
	var names []string
	for node := range c.f.w.backendDown {
		names = append(names, node)
	}
	c.unlock()
	if admin {
		names = names[:0]
		for after := ""; ; {
			p, err := c.Members(context.Background(), after)
			if err != nil {
				return control.IngressHealthList{}, err
			}
			for _, e := range p.Entries {
				if e.Phase == membership.Active {
					names = append(names, e.Peer.ID)
				}
			}
			if after = p.Next; after == "" {
				break
			}
		}
	}
	slices.Sort(names)
	out := control.IngressHealthList{Schema: 1, Limited: !admin}
	for _, node := range names {
		if q.Node != "" && node != q.Node {
			continue
		}
		r, err := c.IngressHealth(context.Background(), control.IngressHealth{Node: node, Action: "list"})
		if err != nil {
			return control.IngressHealthList{}, err
		}
		if admin || len(r.Down) > 0 {
			out.Nodes = append(out.Nodes, r)
			c.f.mu.Lock()
			if slices.Contains(c.f.w.healthCut, node) {
				out.Truncated = append(out.Truncated, node)
			}
			c.f.mu.Unlock()
		}
	}
	return out, nil
}

func (c *fakeConn) NodeDrains(ctx context.Context) (control.NodeDrains, error) {
	const m = "node-drains"
	if !c.hasHealthList() {
		return control.NodeDrains{}, ErrNoHealthList
	}
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return control.NodeDrains{}, err
	}
	defer c.unlock()
	w := c.f.w
	if !w.admin(user) {
		return control.NodeDrains{}, fail(m, CodeDenied, "")
	}
	out := control.NodeDrains{Schema: 1}
	seen := map[string]bool{}
	for _, st := range w.nodeDrains {
		if seen[st.Node] {
			continue
		}
		seen[st.Node] = true
		if op, ok := w.currentDrain(st.Node); ok {
			now := w.nodeDrains[st.Node+"/"+op]
			out.Items = append(out.Items, control.NodeDrainState{Node: st.Node, Operation: op, State: now.State})
		}
	}
	return out, nil
}
