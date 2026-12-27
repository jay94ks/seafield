// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// Limits is node.yaml modules.ingress.limits: what this node lets one ingress
// take, whatever its Spec says (the smaller of the two applies), and how long
// a request may wait for a free slot when the ingress is full. A zero field
// leaves the Spec's value (or the queue default).
type Limits struct {
	MaxRequests    int `yaml:"maxRequests,omitempty"`
	MaxConnections int `yaml:"maxConnections,omitempty"`
	// QueueLength is how many requests may wait for a slot at once in one
	// ingress. 0 is DefaultQueueLength, -1 turns the queue off.
	QueueLength int `yaml:"queueLength,omitempty"`
	// QueueWait is the longest one request waits. 0 is DefaultQueueWait.
	QueueWait time.Duration `yaml:"queueWait,omitempty"`
	// RealtimeMemoryMiB is the memory the node's open realtime connections
	// (event streams and upgraded connections) may take, apart from every
	// other limit; each is counted as 128 KiB. 0 is DefaultRealtimeMemoryMiB.
	RealtimeMemoryMiB int `yaml:"realtimeMemoryMiB,omitempty"`
	// RealtimeDiskMiB is the sum of the files that hold what realtime
	// receivers have not taken, and RealtimeConnectionDiskKiB one
	// connection's file, both directions together. 0 is 512 MiB and 1024 KiB.
	RealtimeDiskMiB           int `yaml:"realtimeDiskMiB,omitempty"`
	RealtimeConnectionDiskKiB int `yaml:"realtimeConnectionDiskKiB,omitempty"`
	// OrdinaryStreams is the most streams that carry the data of backend
	// connections between this node and another; 0 is 8.
	OrdinaryStreams int `yaml:"ordinaryStreams,omitempty"`
	// RealtimeStreams is the same for the connections that stay open; 0 is 2.
	RealtimeStreams int `yaml:"realtimeStreams,omitempty"`
	// MultiPath also sends the data of backend connections through a relay
	// when the direct path is full; both nodes need it on.
	MultiPath bool `yaml:"multiPath,omitempty"`
}

const (
	DefaultQueueLength = 256
	DefaultQueueWait   = 3 * time.Second
	maxQueueLength     = 4096
	maxQueueWait       = time.Minute

	DefaultRealtimeMemoryMiB = 64
	maxRealtimeMemoryMiB     = 4096
	realtimeConnectionKiB    = 128

	DefaultRealtimeDiskMiB           = 512
	DefaultRealtimeConnectionDiskKiB = 1024
	maxRealtimeDiskMiB               = 1 << 16
	maxRealtimeConnectionDiskKiB     = 1 << 16
)

// Validate refuses a value outside what the ingress can keep.
func (l Limits) Validate() error {
	switch {
	case l.MaxRequests < 0 || l.MaxRequests > 1024:
		return fmt.Errorf("ingress limits: maxRequests %d is outside 0..1024", l.MaxRequests)
	case l.MaxConnections < 0 || l.MaxConnections > 4096:
		return fmt.Errorf("ingress limits: maxConnections %d is outside 0..4096", l.MaxConnections)
	case l.QueueLength < -1 || l.QueueLength > maxQueueLength:
		return fmt.Errorf("ingress limits: queueLength %d is outside -1..%d", l.QueueLength, maxQueueLength)
	case l.QueueWait < 0 || l.QueueWait > maxQueueWait:
		return fmt.Errorf("ingress limits: queueWait %s is outside 0..%s", l.QueueWait, maxQueueWait)
	case l.RealtimeMemoryMiB < 0 || l.RealtimeMemoryMiB > maxRealtimeMemoryMiB:
		return fmt.Errorf("ingress limits: realtimeMemoryMiB %d is outside 0..%d", l.RealtimeMemoryMiB, maxRealtimeMemoryMiB)
	case l.RealtimeDiskMiB < 0 || l.RealtimeDiskMiB > maxRealtimeDiskMiB:
		return fmt.Errorf("ingress limits: realtimeDiskMiB %d is outside 0..%d", l.RealtimeDiskMiB, maxRealtimeDiskMiB)
	case l.RealtimeConnectionDiskKiB < 0 || l.RealtimeConnectionDiskKiB > maxRealtimeConnectionDiskKiB:
		return fmt.Errorf("ingress limits: realtimeConnectionDiskKiB %d is outside 0..%d", l.RealtimeConnectionDiskKiB, maxRealtimeConnectionDiskKiB)
	case l.OrdinaryStreams < 0 || l.OrdinaryStreams > 16:
		return fmt.Errorf("ingress limits: ordinaryStreams %d is outside 0..16", l.OrdinaryStreams)
	case l.RealtimeStreams < 0 || l.RealtimeStreams > 8:
		return fmt.Errorf("ingress limits: realtimeStreams %d is outside 0..8", l.RealtimeStreams)
	}
	return nil
}

// SetLimits sets the node's limits; call it before serving.
func (m *Manager) SetLimits(l Limits) error {
	if err := l.Validate(); err != nil {
		return err
	}
	m.limits.Store(&l)
	return nil
}

func (m *Manager) nodeLimits() Limits {
	if p := m.limits.Load(); p != nil {
		return *p
	}
	return Limits{}
}

// effective is the smaller of a Spec's limit and the node's (0 = none).
func effective(spec, node int) int {
	if node > 0 && node < spec {
		return node
	}
	return spec
}

// maxRequests and maxConnections are the limits an ingress with spec s serves.
func (m *Manager) maxRequests(s Spec) int {
	return effective(s.MaxRequests, m.nodeLimits().MaxRequests)
}
func (m *Manager) maxConnections(s Spec) int {
	return effective(s.MaxConnections, m.nodeLimits().MaxConnections)
}

func (m *Manager) queueLimits() (length int, wait time.Duration) {
	l := m.nodeLimits()
	length, wait = l.QueueLength, l.QueueWait
	if length == 0 {
		length = DefaultQueueLength
	}
	if length < 0 {
		length = 0
	}
	if wait == 0 {
		wait = DefaultQueueWait
	}
	return length, wait
}

// slotQueue lets requests wait for a free slot of one ingress. A release
// closes the current channel, which wakes every waiter to look again.
type slotQueue struct {
	waiting atomic.Int32
	// refusing is set while the last refusals have not been followed by a
	// served request (logFull, acceptsAgain).
	refusing atomic.Bool
	ch       atomic.Pointer[chan struct{}]
}

func (q *slotQueue) channel() chan struct{} {
	for {
		if p := q.ch.Load(); p != nil {
			return *p
		}
		c := make(chan struct{})
		if q.ch.CompareAndSwap(nil, &c) {
			return c
		}
	}
}

// freed wakes the waiters; a release calls it.
func (q *slotQueue) freed() {
	if q.waiting.Load() == 0 {
		return
	}
	if old := q.ch.Swap(nil); old != nil {
		close(*old)
	}
}

// waitSlot waits for a free slot until free() holds (it checks under the
// instance lock and keeps it held when it returns true). It reports why it
// gave up: "queue-full" (too many waiting), "queue-timeout", or "canceled"
// (the client left). waited is what the request already waited in this queue:
// one request waits no longer than the queue's wait in all.
func (i *instance) waitSlot(ctx context.Context, waited time.Duration, free func() bool) (ok bool, why string) {
	length, wait := i.manager.queueLimits()
	wait -= waited
	if int(i.queue.waiting.Add(1)) > length {
		i.queue.waiting.Add(-1)
		return false, "queue-full"
	}
	defer i.queue.waiting.Add(-1)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		ch := i.queue.channel()
		if free() {
			return true, ""
		}
		select {
		case <-ch:
		case <-timer.C:
			return false, "queue-timeout"
		case <-ctx.Done():
			return false, "canceled"
		}
	}
}

// logFull marks the ingress as refusing requests for reason: one line when it
// starts and one when the reason changes, none for a repeat.
func (i *instance) logFull(reason string, limit int) {
	i.queue.refusing.Store(true)
	logsub.WaitEnter(logsub.Ingress, "ingress-full/"+i.key, "ingress %s refuses requests: %s (limit %d requests at once)", i.key, reason, limit)
}

// acceptsAgain ends the refusing state with one line once a request is
// served after refusals; the fast path costs one atomic read.
func (i *instance) acceptsAgain() {
	if i.queue.refusing.Load() && i.queue.refusing.CompareAndSwap(true, false) {
		logsub.WaitExit(logsub.Ingress, "ingress-full/"+i.key, "ingress %s accepts requests again", i.key)
	}
}
