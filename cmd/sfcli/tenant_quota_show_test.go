// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

func TestTenantQuotaShow(t *testing.T) {
	f := newCLIFixture(t)
	f.run(0, "tenant", "create", "shop", "--nodes", "node-a")
	f.run(0, "node", "quota", "set", "node-a", "--cpu", "4", "--memory", "8GiB", "--networks", "8", "--consumers", "16")
	f.run(0, "tenant", "quota", "set", "shop", "node-a", "--cpu", "1.5", "--memory", "1GiB")
	var shown struct {
		Tenant  string           `json:"tenant"`
		Servers []tenantQuotaUse `json:"nodes"`
	}
	f.json(&shown, "tenant", "quota", "show", "shop")
	if shown.Tenant != "shop" || len(shown.Servers) != 1 || shown.Servers[0].Node != "node-a" || shown.Servers[0].Limit.Capacity.Memory != 1<<30 || shown.Servers[0].Free.Memory != 1<<30 || shown.Servers[0].Used.CPU != 0 {
		t.Fatalf("%+v", shown)
	}
	if out := f.run(0, "--tenant", "shop", "tenant", "quota", "show"); !strings.Contains(out, "node-a") || !strings.Contains(out, "0/1.5") || !strings.Contains(out, "0B/1GiB") {
		t.Fatal(out)
	}
}

// Reservations add up per server; what is left never goes below zero.
func TestTenantQuotaUsesSumReservations(t *testing.T) {
	limit := tenancy.NodeLimit{Tenant: "shop", Node: "node-a", Capacity: workload.Resources{CPU: 2000, Memory: 1 << 30}, Networks: 4}
	rows := []control.ResourceEntry{
		{Limit: &limit},
		{Limit: &tenancy.NodeLimit{Tenant: "", Node: "node-a", Capacity: workload.Resources{CPU: 9000, Memory: 1 << 40}}},
		{Reservation: &tenancy.Reservation{Tenant: "shop", Node: "node-a", Need: workload.Resources{CPU: 1500, Memory: 1 << 29}}},
		{Reservation: &tenancy.Reservation{Tenant: "shop", Node: "node-a", Need: workload.Resources{CPU: 1000, Memory: 1 << 28}}},
		{Reservation: &tenancy.Reservation{Tenant: "shop", Node: "node-b", Need: workload.Resources{CPU: 100}}},
		{Network: &tenancy.Network{Tenant: "shop", Node: "node-a"}},
	}
	uses := tenantQuotaUses("shop", rows)
	if len(uses) != 2 || uses[0].Node != "node-a" || uses[0].Used.CPU != 2500 || uses[0].Free.CPU != 0 || uses[0].Free.Memory != 1<<28 || uses[0].Reservations != 2 || uses[0].Networks != 1 {
		t.Fatalf("%+v", uses)
	}
	if uses[1].Node != "node-b" || uses[1].Limit.Node != "" || uses[1].Used.CPU != 100 {
		t.Fatalf("%+v", uses[1])
	}
}
