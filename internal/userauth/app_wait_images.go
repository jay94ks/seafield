// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/observability"
)

// imageWaiting is the wave of a deploy whose old containers keep running until
// its servers have the images, as the server that answers judges it: the
// leader, to which the query is forwarded.
type imageWaiting struct {
	operation string
	wave      int
	images    []deployment.FetchImage
	leader    string
	seen      *ImageSeen
}

// ImageSeen remembers when the answering server first read that a server was
// getting the images of a wave; reports carry no start time.
type ImageSeen struct {
	mu sync.Mutex
	at map[string]uint64
}

func (s *ImageSeen) since(key string, now uint64) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if at, ok := s.at[key]; ok && at <= now {
		return at
	}
	if s.at == nil || len(s.at) >= 1024 {
		s.at = map[string]uint64{}
	}
	s.at[key] = now
	return now
}

func ago(from, now uint64) string {
	return (time.Duration(now-min(from, now)) * time.Millisecond).Round(time.Second).String()
}

// pullStalledAfter is how long a pull moves nothing before the line says so.
const pullStalledAfter = 60_000

// pullLine is how far a pull is, as of a report made at; "" when the server
// sent no numbers.
func pullLine(p observability.PullProgress, at uint64) string {
	if p.Layers == 0 {
		return ""
	}
	layers := fmt.Sprintf("%d of %d layers", p.Done, p.Layers)
	var line string
	if p.Unpacking {
		line = "downloaded, unpacking, " + layers + " done"
	} else {
		of := "of "
		if !p.TotalKnown {
			of = "of at least "
		}
		const mib = 1 << 20
		line = fmt.Sprintf("%d %s%d MiB, %s", p.Bytes/mib, of, (p.Total+mib-1)/mib, layers)
	}
	if p.At != 0 && at > p.At+pullStalledAfter {
		line += ", no data for " + ago(p.At, at)
	}
	return line
}

// reason is why the wave still waits for node's images, from what node
// reported: it cannot pull one, it is getting them, it has answered and the
// leader has not taken the answer, or no answer of this wave counts. "" when
// the wave does not wait for node.
func (w *imageWaiting) reason(reports []observability.Report, now uint64, tenant, app, node string) string {
	var owner [32]byte
	found := false
	for _, image := range w.images {
		if image.Node == node {
			owner, found = image.Owner, true
			break
		}
	}
	if !found {
		return ""
	}
	digest := deployment.ImagesDigest(w.images, node)
	var last uint64
	for _, r := range reports {
		if r.Node != node || r.Key != owner || r.Host == nil {
			continue
		}
		last = max(last, r.At)
		if !access.FreshMillis(r.At, now, observability.MaxImageFetchAge) {
			continue
		}
		for _, f := range r.Host.Fetches {
			if f.Tenant != tenant || f.App != app || f.Operation != w.operation || f.Wave != w.wave || f.Images != digest {
				continue
			}
			switch f.State {
			case observability.FetchError:
				return "it cannot pull " + f.Image + ": " + f.Code
			case observability.FetchReady:
				return "it has it; the leader (" + w.leader + ") has not taken the answer yet"
			case observability.FetchUnchecked:
				return "it cannot check it before the old container stops and has answered so; the leader (" + w.leader + ") has not taken the answer yet"
			}
			line := "it is getting it"
			if w.seen != nil {
				key := node + "\x00" + w.operation + "\x00" + strconv.Itoa(w.wave) + "\x00" + digest
				line += ", for at least " + ago(w.seen.since(key, now), now)
			}
			if far := pullLine(f.Progress, r.At); far != "" {
				line += ": " + far
			}
			return line
		}
	}
	if last == 0 {
		return "no answer from it: no report from it at all"
	}
	return fmt.Sprintf("no answer from it; its last report came %s ago", ago(last, now))
}
