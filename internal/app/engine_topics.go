// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/eventbus"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/topiclast"
)

// Container starts travel on the SFCP Topic channel, family eng
// (devel/design/sfcp-topic-space.md 2): a server publishes a container of
// its own that started (or changed health) as eng/<server>/ct/<id>, and
// every server keeps eng/# subscribed on every full member, as with alm.
// A server's ingress then checks at once the backends it holds down on
// the publisher, rather than waiting out their recheck (Jay 2026-12-03
// 15:39 KST: "컨테이너 가동 상태도 sfcp로"). Delivery is best effort: the
// starting retries (CheckDownOn) cover a lost message.
const (
	// engineTopicTTL is the eng family's message TTL: a start is worth
	// acting on only while it is fresh.
	engineTopicTTL = 30 * time.Second
	engineAll      = sfcp.TopicFamilyEngine + "/#"
)

// engineTopicMessage is an eng/<server>/ct/<id> body.
type engineTopicMessage struct {
	Container string
	Reasons   []string
}

// engineTopics is this server's side of the eng family.
type engineTopics struct {
	self    string
	topics  *sfcp.Topics
	cache   *topiclast.Cache
	started func(node string)
	topicSubs
}

// startEngineTopics attaches the eng family to the mesh. It runs with
// startAlarmTopics; refreshObservationPeers keeps its member list.
func (r *Runtime) startEngineTopics(self string) error {
	t := r.Topics()
	if err := t.ReserveTopic(sfcp.TopicFamilyEngine, sfcp.TopicACL{TTL: engineTopicTTL}); err != nil {
		return err
	}
	e := newEngineTopics(self, t, r.dialMember, r.containerStartedOn)
	r.Mesh.OnPeerConnected(func(p sfcp.Peer) { e.cache.PeerUp(p.ID) })
	r.engTopics = e
	return nil
}

func newEngineTopics(self string, t *sfcp.Topics, dial topiclast.Dialer, started func(string)) *engineTopics {
	e := &engineTopics{self: self, topics: t, started: started, topicSubs: topicSubs{family: sfcp.TopicFamilyEngine}}
	t.OnInterest(e.note)
	// Starts are events, not values: accept keeps nothing.
	// A subscription that opens anew may have missed starts there (the
	// server restarted, or this one could not subscribe while it was
	// starting): check its down backends as if one was heard (lab
	// 2026-12-03: vps1 resubscribed to jay2 after sfc-web started there,
	// and web.cmdlet.run waited out the 3-minute recheck).
	e.cache = topiclast.NewCache(dial, topiclast.CacheOptions{Accept: e.accept, Subscribed: e.subscribed})
	e.cache.Want(engineAll, false)
	return e
}

// engineStarts reports whether a container notice is a start worth
// telling the cluster: started, restarted or a health change.
func engineStarts(e eventbus.Event) bool {
	if e.Kind != eventbus.KindEngineContainer || e.Container == "" {
		return false
	}
	for _, r := range e.Reasons {
		if r == "start" || r == "health" {
			return true
		}
	}
	return false
}

// send tells this server's ingress and every subscribed server that a
// container here started.
func (e *engineTopics) send(ev eventbus.Event) {
	if !engineStarts(ev) {
		return
	}
	e.started(e.self)
	raw, err := json.Marshal(engineTopicMessage{Container: ev.Container, Reasons: ev.Reasons})
	if err != nil {
		return
	}
	topic := sfcp.TopicName(sfcp.TopicFamilyEngine, e.self, sfcp.TopicEngineObject["container"], ev.Container)
	if err = e.deliver(e.topics, e.self, topic, raw, engineTopicTTL, nil); err != nil {
		logsub.Debugf(logsub.Network, "eng: container %s start not delivered everywhere: %v", ev.Container, err)
	}
}

// accept acts on a start another member published under its own name. It
// keeps nothing.
func (e *engineTopics) accept(m sfcp.Message, _ []byte, _ bool) bool {
	segs := strings.Split(m.Topic, "/")
	if m.Binary || len(segs) != 4 || segs[0] != sfcp.TopicFamilyEngine || segs[1] != m.PublisherID || segs[2] != sfcp.TopicEngineObject["container"] {
		return false
	}
	var msg engineTopicMessage
	if sfcp.StrictJSON(m.Data, &msg) != nil || msg.Container == "" || sfcp.TopicSegment(msg.Container) != segs[3] {
		return false
	}
	if m.PublisherID != e.self {
		e.started(m.PublisherID)
	}
	return false
}

// subscribed is told when this server's eng subscription to peer opens.
func (e *engineTopics) subscribed(peer string) {
	if peer != e.self {
		e.started(peer)
	}
}

// publishEngine is the engine bus's publish: the local eventbus, and a
// container start on the eng family.
func (r *Runtime) publishEngine(ev eventbus.Event) {
	r.bus.Publish(ev)
	if e := r.engTopics; e != nil {
		e.send(ev)
	}
}

// containerStartedOn checks at once the backends this server's ingress
// holds down on node, like a path that opened: a container there started,
// likely one of them.
func (r *Runtime) containerStartedOn(node string) {
	if r.ingress == nil || node == "" {
		return
	}
	if n := r.ingress.CheckDownOn(node); n > 0 {
		logsub.Infof(logsub.Network, "container started on %s: checking %d down ingress backend(s) there now", node, n)
	}
}
