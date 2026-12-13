// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/eventbus"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// A login notice another server published under its own name becomes one
// event for that account; a forged or malformed one, and one of this
// server's own, becomes nothing. Nothing is kept.
func TestLoginTopicAccept(t *testing.T) {
	bus := eventbus.New()
	l := &loginTopics{self: "n1", bus: bus}
	sub := bus.Subscribe(8, func(e eventbus.Event) bool { return e.Topic == eventbus.TopicLogin })
	defer sub.Close()
	ok := func(m sfcp.Message) {
		t.Helper()
		if l.accept(m, nil, false) {
			t.Fatal("a notice was kept")
		}
	}
	good := sfcp.Message{PublisherID: "n2", Topic: loginTopic("alice", "n2"), Data: []byte(`{"User":"alice"}`)}
	ok(good)
	ok(sfcp.Message{PublisherID: "n3", Topic: good.Topic, Data: good.Data})                                 // not its own name
	ok(sfcp.Message{PublisherID: "n2", Topic: loginTopic("bob", "n2"), Data: good.Data})                    // account differs from the topic
	ok(sfcp.Message{PublisherID: "n2", Topic: good.Topic, Data: []byte(`{"User":"alice","Extra":1}`)})      // strict body
	ok(sfcp.Message{PublisherID: "n1", Topic: loginTopic("alice", "n1"), Data: []byte(`{"User":"alice"}`)}) // this server's own
	ok(sfcp.Message{PublisherID: "n2", Topic: good.Topic, Data: good.Data, Binary: true})
	batch, _, err := sub.Next(t.Context())
	if err != nil || len(batch) != 1 || batch[0].Kind != eventbus.KindLoginRecord || batch[0].Node != "n2" || batch[0].Scope.User != "alice" {
		t.Fatal("login events", batch, err)
	}
}
