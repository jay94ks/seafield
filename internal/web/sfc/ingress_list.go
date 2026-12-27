// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
)

// ErrNoIngressList: not every member of the cluster has
// member-ingress-list-v1.
var ErrNoIngressList = errors.New("the cluster does not have ingress-list")

// How long a login keeps what the cluster's common features said.
const featureCheck = 15 * time.Second

// clusterHas reports whether every member has want, not only the server this
// login talks to.
func (c *realConn) clusterHas(ctx context.Context, want buildinfo.Feature) (bool, error) {
	c.mu.Lock()
	names, until := c.common, c.commonUntil
	c.mu.Unlock()
	if !time.Now().Before(until) {
		v, err := c.ServerVersion(ctx)
		if err != nil {
			return false, err
		}
		names = v.ClusterFeatures
		c.mu.Lock()
		c.common, c.commonUntil = names, time.Now().Add(featureCheck)
		c.mu.Unlock()
	}
	return hasFeature(names, want), nil
}

func hasFeature(names []string, want buildinfo.Feature) bool {
	return slices.ContainsFunc(names, func(name string) bool {
		f, ok := buildinfo.ParseFeature(name)
		return ok && f == want
	})
}

func (c *realConn) QueryIngressList(ctx context.Context, q control.IngressListQuery) (control.IngressList, error) {
	if ok, err := c.clusterHas(ctx, buildinfo.MemberIngressListV1); err != nil {
		return control.IngressList{}, err
	} else if !ok {
		return control.IngressList{}, ErrNoIngressList
	}
	return realCall(ctx, c, "ingress-list", func(u userauth.Client, s access.Session) (control.IngressList, error) {
		return u.IngressList(ctx, c.peer, s, q)
	})
}

// The fake answers ingress-list once its server-version names the feature,
// from the same rows as QueryIngresses.
func (c *fakeConn) QueryIngressList(ctx context.Context, q control.IngressListQuery) (control.IngressList, error) {
	const m = "ingress-list"
	c.f.mu.Lock()
	has := c.f.version != nil && hasFeature(c.f.version.ClusterFeatures, buildinfo.MemberIngressListV1)
	c.f.mu.Unlock()
	if !has {
		return control.IngressList{}, ErrNoIngressList
	}
	if _, err := c.lockSession(ctx, m); err != nil {
		return control.IngressList{}, err
	}
	c.unlock()
	var out control.IngressList
	one := q.Mappings()
	for len(out.Mappings) < control.IngressListMax {
		p, err := c.QueryIngresses(context.Background(), one)
		if err != nil {
			return control.IngressList{}, err
		}
		if out.Schema == 0 {
			out.IngressPage = p
			out.Mappings, out.Nodes = nil, nil
		}
		for _, row := range p.Mappings {
			if q.Metrics {
				part, err := c.QueryIngresses(context.Background(), control.IngressQuery{Key: row.Key, Tenant: row.Tenant, Part: "metrics"})
				if err != nil {
					return control.IngressList{}, err
				}
				if len(part.Mappings) == 1 && part.Mappings[0].Runtime != nil && row.Runtime != nil {
					snapshot := *row.Runtime
					snapshot.Metrics = part.Mappings[0].Runtime.Metrics
					row.Runtime, row.MetricsNext = &snapshot, part.Mappings[0].Next
				}
			}
			out.Mappings = append(out.Mappings, row)
		}
		for _, node := range p.Nodes {
			if !slices.ContainsFunc(out.Nodes, func(n control.IngressNodeSummary) bool { return n.Node == node.Node }) {
				out.Nodes = append(out.Nodes, node)
			}
		}
		out.Next = p.Next
		if p.Next == "" {
			break
		}
		one.After = p.Next
	}
	return out, nil
}
