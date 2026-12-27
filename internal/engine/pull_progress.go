// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"strings"
	"time"

	"github.com/moby/moby/api/types/jsonstream"
)

// PullProgress is where one image pull stands, from the engine's pull
// stream.
type PullProgress struct {
	// Bytes of Total are downloaded. The engine names a layer's size when its
	// download starts, so until TotalKnown the total still grows.
	Bytes, Total uint64
	TotalKnown   bool
	Done, Layers uint32
	// Unpacking: every layer is downloaded and layers are being unpacked.
	Unpacking bool
	// At is when the pull last moved.
	At time.Time
}

type pullLayer struct {
	bytes, total, unpacked      int64
	downloaded, unpacking, done bool
	present                     bool // the node already had it
}

type pullTracker struct {
	layers map[string]*pullLayer
	at     time.Time
}

// add takes one message of the stream and says whether the pull moved.
func (t *pullTracker) add(m jsonstream.Message, now time.Time) (PullProgress, bool) {
	if m.ID == "" || strings.HasPrefix(m.Status, "Pulling from") {
		return PullProgress{}, false
	}
	switch m.Status {
	case "Pulling fs layer", "Waiting", "Downloading", "Verifying Checksum", "Download complete", "Extracting", "Pull complete", "Already exists":
	default:
		return PullProgress{}, false
	}
	if t.layers == nil {
		t.layers = map[string]*pullLayer{}
	}
	l, moved := t.layers[m.ID], false
	if l == nil {
		l, moved = &pullLayer{}, true
		t.layers[m.ID] = l
	}
	was := *l
	switch m.Status {
	case "Downloading":
		if p := m.Progress; p != nil {
			l.bytes, l.total = max(l.bytes, p.Current), max(l.total, p.Total)
		}
	case "Download complete":
		l.downloaded, l.bytes = true, max(l.bytes, l.total)
	case "Extracting":
		l.unpacking, l.downloaded, l.bytes = true, true, max(l.bytes, l.total)
		if p := m.Progress; p != nil {
			l.unpacked = p.Current
		}
	case "Pull complete":
		l.done, l.downloaded, l.bytes = true, true, max(l.bytes, l.total)
	case "Already exists":
		l.done, l.downloaded, l.present = true, true, true
	}
	if moved = moved || was != *l; !moved {
		return PullProgress{}, false
	}
	t.at = now
	return t.progress(), true
}

func (t *pullTracker) progress() PullProgress {
	out := PullProgress{Layers: uint32(len(t.layers)), TotalKnown: true, At: t.at}
	downloaded, unpacking := true, false
	for _, l := range t.layers {
		out.Bytes += uint64(max(l.bytes, 0))
		out.Total += uint64(max(l.total, 0))
		if l.done {
			out.Done++
		}
		// A small layer can finish without ever naming a size; nothing more
		// is learned about it.
		out.TotalKnown = out.TotalKnown && (l.downloaded || l.total > 0)
		downloaded = downloaded && l.downloaded
		unpacking = unpacking || l.unpacking
	}
	out.Unpacking = downloaded && unpacking && out.Done < out.Layers
	return out
}
