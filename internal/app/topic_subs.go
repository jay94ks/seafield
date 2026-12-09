// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/topiclast"
)

// topicSubs tracks the subscriptions other servers hold here to one
// family, for a publisher that hands each message only to them (alm, eng:
// every server keeps <family>/# subscribed on every full member).
type topicSubs struct {
	family string

	mu   sync.Mutex
	subs map[string]map[sfcp.Interest]struct{} // peer ID -> its subscriptions here
}

// note is the sfcp.Topics OnInterest callback.
func (s *topicSubs) note(i sfcp.Interest) {
	if i.Pattern != s.family && !strings.HasPrefix(i.Pattern, s.family+"/") {
		return
	}
	added := i.Added
	i.Added = true
	s.mu.Lock()
	defer s.mu.Unlock()
	if added {
		if s.subs == nil {
			s.subs = map[string]map[sfcp.Interest]struct{}{}
		}
		if s.subs[i.PeerID] == nil {
			s.subs[i.PeerID] = map[sfcp.Interest]struct{}{}
		}
		s.subs[i.PeerID][i] = struct{}{}
		return
	}
	delete(s.subs[i.PeerID], i)
	if len(s.subs[i.PeerID]) == 0 {
		delete(s.subs, i.PeerID)
	}
}

// deliver hands raw to every other server reach admits (nil: all), once
// per server: the first of its subscriptions that still matches takes it.
// A server without a subscription here (down, or not yet subscribed)
// misses it. It returns the delivery errors.
func (s *topicSubs) deliver(t *sfcp.Topics, self, topic string, raw []byte, ttl time.Duration, reach func(peer string) bool) error {
	s.mu.Lock()
	var targets [][]sfcp.Interest
	for peer, subs := range s.subs {
		if peer == self || reach != nil && !reach(peer) {
			continue
		}
		var list []sfcp.Interest
		for i := range subs {
			list = append(list, i)
		}
		targets = append(targets, list)
	}
	s.mu.Unlock()
	var errs []error
	for _, list := range targets {
		for _, i := range list {
			err := t.PublishTo(i, topic, raw, sfcp.PublishOptions{TTL: ttl})
			if errors.Is(err, sfcp.ErrTopicGone) {
				continue
			}
			if err != nil {
				errs = append(errs, err)
			}
			break
		}
	}
	return errors.Join(errs...)
}

// dialMember opens a Topic subscription to the member called peer, over
// an existing session only (like dialObservations).
func (r *Runtime) dialMember(ctx context.Context, peer string, o sfcp.SubscribeOptions) (topiclast.Sub, []uint8, error) {
	key, ok := r.observationPeerKey(peer)
	if !ok {
		return nil, nil, sfcp.ErrAdmission
	}
	p, ok := r.Mesh.Peer(sfcp.Identity(key))
	if !ok {
		return nil, nil, sfcp.ErrAdmission
	}
	if !r.Mesh.Connected(sfcp.Identity(key)) {
		return nil, nil, errObservationPeerDown
	}
	call, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	s, err := r.Mesh.Dial(call, p)
	if err != nil {
		return nil, nil, err
	}
	sub, results, err := r.Topics().Subscribe(ctx, s, o)
	if err != nil {
		return nil, nil, err
	}
	return sub, results, nil
}
