// SPDX-License-Identifier: Apache-2.0

package deployment

import "fmt"

// The resources a NODE_CAPACITY refusal can name.
const (
	CapacityMemory = "memory"
	CapacitySwap   = "swap"
	CapacityCPU    = "cpu"
)

// Shortage is what a NODE_CAPACITY refusal tells: which resource is short, what
// the service needs and what this tenant has left on the node (bytes for memory
// and swap, nano-CPUs for cpu). Counts only; the node-wide budget is not in it
// (it would show other tenants' use).
type Shortage struct {
	Resource     string
	Needed, Free uint64
}

// ValidCapacityResource reports whether name is one of the resources above.
func ValidCapacityResource(name string) bool {
	return name == CapacityMemory || name == CapacitySwap || name == CapacityCPU
}

// Shortage is the refusal's numbers; the zero Shortage when it has none.
func (e *InputError) Shortage() Shortage {
	return Shortage{Resource: e.Resource, Needed: e.Needed, Free: e.Free}
}

// Known reports whether the shortage names a resource and carries a need.
func (s Shortage) Known() bool { return ValidCapacityResource(s.Resource) && s.Needed > 0 }

// Text is the one sentence every client shows (the CLI, the web UI). Needed and
// free print in the same unit, and in exact counts when they would otherwise
// round to the same text.
func (s Shortage) Text() string {
	need, free := shortageAmount(s.Resource, s.Needed, false), shortageAmount(s.Resource, s.Free, false)
	if need == free {
		need, free = shortageAmount(s.Resource, s.Needed, true), shortageAmount(s.Resource, s.Free, true)
	}
	switch s.Resource {
	case CapacitySwap:
		return fmt.Sprintf("the service needs %s of swap allowance and this tenant has %s left on the node", need, free)
	case CapacityCPU:
		return fmt.Sprintf("the service needs %s and this tenant has %s left on the node", need, free)
	}
	return fmt.Sprintf("the service needs %s of memory and this tenant has %s left on the node", need, free)
}

func shortageAmount(resource string, n uint64, exact bool) string {
	if resource == CapacityCPU {
		if exact {
			return fmt.Sprintf("%d nano-CPUs", n)
		}
		return fmt.Sprintf("%.2f CPUs", float64(n)/1e9)
	}
	if exact {
		return fmt.Sprintf("%d bytes", n)
	}
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d bytes", n)
}
