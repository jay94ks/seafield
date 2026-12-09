// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func TestPrintIngressSlotChanges(t *testing.T) {
	var out bytes.Buffer
	c := &cli.Context{Out: &out}
	printIngressSlotChanges(c, nil)
	if out.Len() != 0 {
		t.Fatal("empty preview printed", out.String())
	}
	web := tree.Entry{Target: tree.Target{Kind: tree.TargetApp, Name: "shop", Service: "web", Port: 80}, Weight: 90}
	api := tree.Entry{Target: tree.Target{Kind: tree.TargetApp, Name: "shop", Service: "api", Port: 8080}}
	printIngressSlotChanges(c, []control.AppIngressSlotChange{
		{Change: "add", Address: tree.Address{Host: "shop.example.com", Path: "/"}, Entries: []tree.Entry{web}},
		{Change: "change", Address: tree.Address{Host: "shop.example.com", Path: "/api"}, Entries: []tree.Entry{api}, Before: []tree.Entry{web}, Manual: true},
		{Change: "remove", Address: tree.Address{Host: "shop.example.com", Ports: []uint16{8443}, Path: "/old"}, Before: []tree.Entry{api}},
	})
	want := "\nIngress tree:\n" +
		"+ shop.example.com  web:80 90\n" +
		"~ shop.example.com/api  api:8080  (a hand-made slot is here: the deploy stops with INGRESS_MANUAL_CONFLICT)\n" +
		"- shop.example.com:8443/old  api:8080\n"
	if out.String() != want {
		t.Fatalf("preview:\n%q\nwant\n%q", out.String(), want)
	}
}
