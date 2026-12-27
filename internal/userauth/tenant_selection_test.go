// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"testing"
)

func TestSelectTenantReturnsCurrentOwnedAllowedNodesAndTenantCAS(t *testing.T) {
	_, client, session, issuer := journalFixture(t)
	c, err := access.New(client.Self.Public)
	if err != nil {
		t.Fatal(err)
	}
	c, err = c.Enroll(client.Self.Public, access.User{ID: session.User, Username: session.User, Enabled: true, SystemAdmin: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: client.Self.Public, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	c, err = c.CreateTenant(session.User, "tenant", 0)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := c.Tenant("tenant")
	c, err = c.SetNodes(session.User, "tenant", tenant.Revision, []string{"node-a", "node-b"})
	if err != nil {
		t.Fatal(err)
	}
	service := Service{Policy: control.Policy{Cluster: client.Cluster, Issuers: [][32]byte{issuer.Public}}}
	user := api.UserView{ID: session.User, Username: session.User, SystemAdmin: true}
	read := func() api.SelectTenantReply {
		reply, code := service.selectTenantOf(c, user, session, time.Now().Unix(), "tenant")
		if code != "ok" {
			t.Fatal("select-tenant refused", code)
		}
		return reply
	}
	reply := read()
	tenant, _ = c.Tenant("tenant")
	if reply.Revision != tenant.Revision || len(reply.AllowedNodes) != 2 {
		t.Fatal("missing current tenant fields", reply)
	}
	reply.AllowedNodes[0] = "mutated"
	if again := read(); again.AllowedNodes[0] != "node-a" {
		t.Fatal("returned nodes alias catalog")
	}
	c, err = c.SetNodes(session.User, "tenant", tenant.Revision, []string{"node-b"})
	if err != nil {
		t.Fatal(err)
	}
	reply = read()
	if len(reply.AllowedNodes) != 1 || reply.AllowedNodes[0] != "node-b" {
		t.Fatal("stale node placement", reply)
	}
	listed := service.tenantsOf(c, user, session, time.Now().Unix())
	if len(listed.Tenants) != 1 || len(listed.Tenants[0].AllowedNodes) != 1 || listed.Tenants[0].AllowedNodes[0] != "node-b" {
		t.Fatal("list differs from select", listed)
	}
	counts := map[string]control.TenantCounts{"tenant": {Apps: 2, Networks: 1, Volumes: 3}}
	page := service.tenantSummaries(c, user, session, time.Now().Unix(), "", counts)
	if len(page.Items) != 1 || page.Next != "" {
		t.Fatal("summary page", page)
	}
	if got := page.Items[0]; got.ID != "tenant" || got.Nodes != 1 || got.Apps != 2 || got.Networks != 1 || got.Volumes != 3 {
		t.Fatal("summary row", got)
	}
	if after := service.tenantSummaries(c, user, session, time.Now().Unix(), "tenant", counts); len(after.Items) != 0 {
		t.Fatal("after the last tenant", after)
	}
	if _, code := service.selectTenantOf(c, user, session, time.Now().Unix(), "missing"); code != "denied" {
		t.Fatal("unknown tenant selected", code)
	}
}
