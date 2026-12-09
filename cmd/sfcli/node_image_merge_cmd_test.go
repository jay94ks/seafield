// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestNodeImageMergeCommands(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, sfcli := newCLICluster(t, ctx)

	type listed struct {
		Revision uint64 `json:"revision"`
		Nodes    []struct {
			Node  string `json:"node"`
			Merge bool   `json:"merge"`
		} `json:"nodes"`
	}
	list := func() listed {
		t.Helper()
		out, _ := sfcli(0, "node", "image-merge", "list", "-o", "json")
		var l listed
		if err := json.Unmarshal([]byte(out), &l); err != nil || len(l.Nodes) != 1 || l.Nodes[0].Node != "node-a" {
			t.Fatal("image-merge list", err, out)
		}
		return l
	}
	if l := list(); l.Revision != 0 || l.Nodes[0].Merge {
		t.Fatal("merging starts off", l)
	}
	if out, _ := sfcli(0, "node", "image-merge", "list"); !strings.Contains(out, "node-a") || !strings.Contains(out, "off") {
		t.Fatal("image-merge table", out)
	}
	sfcli(2, "node", "image-merge", "set", "node-a")
	sfcli(2, "node", "image-merge", "set", "node-a", "yes")
	sfcli(2, "node", "image-merge", "set", "Node_A", "on")
	sfcli(1, "node", "image-merge", "set", "node-a", "off", "-y")

	sfcli(0, "node", "image-merge", "set", "node-a", "on", "--id", "merge-on", "-y")
	if l := list(); l.Revision != 1 || !l.Nodes[0].Merge {
		t.Fatal("merging on", l)
	}
	if _, diag := sfcli(1, "node", "image-merge", "set", "node-a", "on"); !strings.Contains(diag, "already on") {
		t.Fatal("already on", diag)
	}
	sfcli(1, "node", "image-merge", "set", "node-a", "off", "--if-revision", "0", "-y")
	sfcli(0, "node", "image-merge", "set", "node-a", "off", "-y")
	if l := list(); l.Revision != 2 || l.Nodes[0].Merge {
		t.Fatal("merging off", l)
	}
	sfcli(1, "node", "image-merge", "set", "node-z", "on", "-y")

	// Merging off on a fresh node: no store, nothing to discard.
	out, diag := sfcli(0, "node", "image-merge", "blobs", "node-a")
	if !strings.Contains(diag, "no cluster image store") {
		t.Fatal("blobs without a store", out, diag)
	}
	if out, _ = sfcli(0, "node", "image-merge", "blobs", "node-a", "-o", "json"); !strings.Contains(out, `"no-store"`) || !strings.Contains(out, `"blobs": []`) {
		t.Fatal("blobs json", out)
	}
	sfcli(2, "node", "image-merge", "blobs")
	if _, diag = sfcli(2, "node", "image-merge", "discard", "node-a"); !strings.Contains(diag, "7 days") {
		t.Fatal("discard without --now", diag)
	}
	sfcli(2, "node", "image-merge", "discard", "node-a", "sha256:abc", "--now", "-y")
	sfcli(1, "node", "image-merge", "discard", "node-a", "--now")
	if out, _ = sfcli(0, "node", "image-merge", "discard", "node-a", "--now", "-y", "-o", "json"); !strings.Contains(out, `"blobs": 0`) {
		t.Fatal("discard with no store", out)
	}
}
