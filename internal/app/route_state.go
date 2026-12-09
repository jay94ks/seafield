// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/network"
)

// routeState is the route part of the Runtime (R18 S7): the route owner
// store, the native TUN driver and the packet gates. Its zero value is ready.
type routeState struct {
	mu              sync.Mutex
	storeFailed     bool
	driver          *network.TunnelDriver
	gates           map[[32]byte]*routePacketGate
	admission       atomic.Pointer[routeAdmissionObservation]
	admissionError  atomic.Pointer[routeAdmissionObservation]
	flowCloseCursor uint64 // Scheduling only; no resource or admission authority.
}
