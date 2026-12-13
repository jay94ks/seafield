// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/eventbus"
	"github.com/jay94ks/seafield/internal/loginlog"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/topiclast"
)

// Login record notices travel on the SFCP Topic channel, family lgn
// (devel/design/sfcp-topic-space.md 2): a server that kept a login record
// publishes lgn/<account segment>/<server> with the account only, and a
// server reads them only while a watch of that account is open here: it
// subscribes lgn/<account segment>/# then and drops it when the watch
// closes. Nothing is stored; a missed notice is made up by the next read.
const loginTopicTTL = 30 * time.Second

// loginTopicMessage is an lgn/<account>/<server> body: no values.
type loginTopicMessage struct{ User string }

// loginTopics is this server's side of the lgn family.
type loginTopics struct {
	self   string
	topics *sfcp.Topics
	cache  *topiclast.Cache
	bus    *eventbus.Bus
}

// startLoginTopics attaches the lgn family to the mesh. It runs with
// startEngineTopics; refreshObservationPeers keeps its member list.
func (r *Runtime) startLoginTopics(self string) error {
	t := r.Topics()
	// Only the server named in the last segment publishes a topic.
	err := t.ReserveTopic(sfcp.TopicFamilyLogin, sfcp.TopicACL{
		TTL: loginTopicTTL,
		Publish: func(p sfcp.Peer, topic string) bool {
			segs := strings.Split(topic, "/")
			return len(segs) == 3 && segs[2] == p.ID
		},
	})
	if err != nil {
		return err
	}
	l := &loginTopics{self: self, topics: t, bus: r.bus}
	l.cache = topiclast.NewCache(r.dialMember, topiclast.CacheOptions{Accept: l.accept})
	r.Mesh.OnPeerConnected(func(p sfcp.Peer) { l.cache.PeerUp(p.ID) })
	r.lgnTopics = l
	return nil
}

func loginTopic(user, server string) string {
	return sfcp.TopicName(sfcp.TopicFamilyLogin, sfcp.TopicSegment(user), server)
}

// notify tells the account's open watches, here and on the servers that
// subscribed, that a login record was added.
func (l *loginTopics) notify(user string) {
	l.emit(user, l.self)
	raw, err := json.Marshal(loginTopicMessage{User: user})
	if err != nil {
		return
	}
	if err = l.topics.Publish(loginTopic(user, l.self), raw, sfcp.PublishOptions{Replace: true, TTL: loginTopicTTL}); err != nil {
		logsub.Debugf(logsub.Network, "lgn: login notice not published: %v", err)
	}
}

func (l *loginTopics) emit(user, node string) {
	l.bus.Publish(eventbus.Event{Topic: eventbus.TopicLogin, Kind: eventbus.KindLoginRecord, Node: node, Changed: true, Scope: eventbus.Scope{User: user}})
}

// accept hands a notice another server published under its own name to this
// server's watches. It keeps nothing.
func (l *loginTopics) accept(m sfcp.Message, _ []byte, _ bool) bool {
	segs := strings.Split(m.Topic, "/")
	if m.Binary || len(segs) != 3 || segs[0] != sfcp.TopicFamilyLogin || segs[2] != m.PublisherID || m.PublisherID == l.self {
		return false
	}
	var msg loginTopicMessage
	if sfcp.StrictJSON(m.Data, &msg) != nil || msg.User == "" || sfcp.TopicSegment(msg.User) != segs[1] {
		return false
	}
	l.emit(msg.User, m.PublisherID)
	return false
}

// want reads the account's notices from every other server until release.
func (l *loginTopics) want(user string) (release func()) {
	return l.cache.Want(sfcp.TopicFamilyLogin+"/"+sfcp.TopicSegment(user)+"/#", true)
}

// wantLogins is the ChangeWatch hook of a watch of user's login notices.
func (r *Runtime) wantLogins(user string) func() {
	if l := r.lgnTopics; l != nil {
		return l.want(user)
	}
	return func() {}
}

// loginAdded is told that rec was kept: the account's watches refresh.
func (r *Runtime) loginAdded(rec loginlog.Record) {
	if l := r.lgnTopics; l != nil && rec.User != "" {
		l.notify(rec.User)
	}
}
