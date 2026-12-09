// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/schema"
)

func TestNodeInspectContainerTopicNeedsAName(t *testing.T) {
	if !(NodeInspectQuery{Node: "node-1", Topic: InspectContainer, Container: "web"}).Valid() || (NodeInspectQuery{Node: "node-1", Topic: InspectContainer}).Valid() || (NodeInspectQuery{Node: "node-1", Topic: InspectContainer, Container: "../web"}).Valid() || !(NodeInspectQuery{Node: "node-1", Topic: InspectNet}).Valid() {
		t.Fatal("topic container query check")
	}
}

func TestNodeInspectEnvelopeCarriesUnknownFields(t *testing.T) {
	q := NodeInspectQuery{Node: "node-1", Topic: InspectStatus}
	if !q.Valid() || (NodeInspectQuery{Node: "node-1", Topic: "no-such-topic"}).Valid() || (NodeInspectQuery{Node: "../x", Topic: InspectStatus}).Valid() {
		t.Fatal("query validity")
	}
	if !(NodeInspectQuery{Node: "node-1", Topic: InspectNet, Container: "sfc-web.1"}).Valid() || (NodeInspectQuery{Node: "node-1", Topic: InspectStatus, Container: "a"}).Valid() || (NodeInspectQuery{Node: "node-1", Topic: InspectNet, Container: "../a"}).Valid() || (NodeInspectQuery{Node: "node-1", Topic: InspectNet, Container: "-a"}).Valid() {
		t.Fatal("container validity")
	}
	// A newer server's result with a field this build does not know.
	data := []byte(`{"Schema":1,"Node":"node-1","FromTheFuture":{"x":1}}`)
	r := NodeInspectReplyOf(q, 1, data)
	if !r.Valid(q) {
		t.Fatal("fresh envelope invalid")
	}
	// A relay decodes the envelope strictly and passes Data on unchanged.
	raw, _ := json.Marshal(r)
	relayed, err := schema.Decode[NodeInspectReply](raw)
	if err != nil || !relayed.Valid(q) || string(relayed.Data) != string(data) {
		t.Fatalf("relayed = %+v, %v", relayed, err)
	}
	for name, bad := range map[string]func(*NodeInspectReply){
		"digest": func(r *NodeInspectReply) { r.Digest[0] ^= 1 },
		"size":   func(r *NodeInspectReply) { r.Size++ },
		"topic":  func(r *NodeInspectReply) { r.Topic = InspectEvents },
		"node":   func(r *NodeInspectReply) { r.Node = "node-2" },
		"schema": func(r *NodeInspectReply) { r.ResultSchema = 0 },
	} {
		c := r
		bad(&c)
		if c.Valid(q) {
			t.Fatal(name, "accepted")
		}
	}
}
