// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/eventbus"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/topiclast"
)

// A container that starts on "a" reaches "b" over eng/a/ct/<id>, and both
// ingresses check what they hold down on a (Jay 2026-12-03 15:39 KST).
// Stops and other notices stay home.
func TestEngineStartOverTopics(t *testing.T) {
	ids := map[string]*identity.Identity{}
	peers := map[sfcp.Identity]sfcp.Peer{}
	for _, n := range []string{"a", "b"} {
		id, err := identity.Create(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ids[n] = id
		peers[sfcp.Identity(id.Public)] = sfcp.Peer{ID: n, Policy: sfcp.Policy{Key: sfcp.Identity(id.Public), Member: true, Respond: true}}
	}
	lookup := func(key sfcp.Identity) (sfcp.Peer, bool) { p, ok := peers[key]; return p, ok }
	started := map[string]chan string{"a": make(chan string, 8), "b": make(chan string, 8)}
	sides := map[string]*engineTopics{}
	var server *sfcp.Transport
	for _, n := range []string{"a", "b"} {
		tr, err := sfcp.NewTransport(ids[n], [32]byte{7}, lookup)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tr.Close() })
		topics, err := sfcp.NewTopics(tr)
		if err != nil {
			t.Fatal(err)
		}
		if err = topics.ReserveTopic(sfcp.TopicFamilyEngine, sfcp.TopicACL{TTL: engineTopicTTL}); err != nil {
			t.Fatal(err)
		}
		dial := func(context.Context, string, sfcp.SubscribeOptions) (topiclast.Sub, []uint8, error) {
			return nil, nil, errObservationPeerDown
		}
		if n == "a" {
			server = tr
			if err = tr.Listen("127.0.0.1:0"); err != nil {
				t.Fatal(err)
			}
		} else {
			peer := peers[sfcp.Identity(ids["a"].Public)]
			peer.Endpoint = server.Addr().String()
			dial = func(ctx context.Context, to string, o sfcp.SubscribeOptions) (topiclast.Sub, []uint8, error) {
				s, err := tr.Dial(ctx, peer)
				if err != nil {
					return nil, nil, err
				}
				sub, res, err := topics.Subscribe(ctx, s, o)
				if err != nil {
					return nil, nil, err
				}
				return sub, res, nil
			}
		}
		ch := started[n]
		side := newEngineTopics(n, topics, dial, func(node string) { ch <- node })
		t.Cleanup(side.cache.Close)
		sides[n] = side
	}
	sides["b"].cache.SetPeers([]string{"a"})
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		sides["a"].mu.Lock()
		subscribed := len(sides["a"].subs) == 1
		sides["a"].mu.Unlock()
		if subscribed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("b did not subscribe to eng/# on a")
		}
	}
	got := func(n string, wait time.Duration) (string, bool) {
		select {
		case node := <-started[n]:
			return node, true
		case <-time.After(wait):
			return "", false
		}
	}
	// The subscription opening checks a's down backends once.
	if node, ok := got("b", 5*time.Second); !ok || node != "a" {
		t.Fatal("subscription open did not check a", node, ok)
	}
	sides["a"].send(eventbus.Event{Kind: eventbus.KindEngineContainer, Container: "c1", Reasons: []string{"stop"}})
	if node, ok := got("b", 300*time.Millisecond); ok {
		t.Fatal("a stop reached b", node)
	}
	sides["a"].send(eventbus.Event{Kind: eventbus.KindEngineContainer, Container: "0123abcd", Reasons: []string{"die", "start"}})
	if node, ok := got("a", time.Second); !ok || node != "a" {
		t.Fatal("a's own ingress not told", node, ok)
	}
	if node, ok := got("b", 5*time.Second); !ok || node != "a" {
		t.Fatal("b not told of a's start", node, ok)
	}
}

// A message whose topic does not name its publisher or its container is
// dropped.
func TestEngineTopicAcceptChecksTopic(t *testing.T) {
	var told []string
	e := &engineTopics{self: "b", started: func(n string) { told = append(told, n) }}
	body := []byte(`{"Container":"c1","Reasons":["start"]}`)
	for _, m := range []sfcp.Message{
		{Topic: "eng/x/ct/c1", PublisherID: "a", Data: body},
		{Topic: "eng/a/ct/c2", PublisherID: "a", Data: body},
		{Topic: "eng/a/nd/c1", PublisherID: "a", Data: body},
		{Topic: "eng/a/ct/c1", PublisherID: "a", Data: []byte(`{"Container":"c1","Other":1}`)},
	} {
		e.accept(m, nil, false)
	}
	if len(told) != 0 {
		t.Fatal("bad message acted on", told)
	}
	e.accept(sfcp.Message{Topic: "eng/a/ct/c1", PublisherID: "a", Data: body}, nil, false)
	if len(told) != 1 || told[0] != "a" {
		t.Fatal("good message", told)
	}
}

// An eng subscription that opens anew checks that server's down backends
// at once: starts there while it was not subscribed are lost (lab
// 2026-12-03, jay2's sfc-web started before vps1 resubscribed).
func TestEngineSubscriptionOpenChecksThatServer(t *testing.T) {
	var told []string
	e := &engineTopics{self: "b", started: func(n string) { told = append(told, n) }}
	e.subscribed("b")
	e.subscribed("a")
	if len(told) != 1 || told[0] != "a" {
		t.Fatal(told)
	}
}
