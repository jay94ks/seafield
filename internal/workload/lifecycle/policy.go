// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"encoding/json"
	"slices"
)

// Defaults lifecycle-policy.yaml applies when a key is left out.
const (
	DefaultTimeoutMS   = 30_000
	DefaultMemoryBytes = 32 << 20
)

// MaxTenantSourceBytes bounds one tenant's staged sources on one node.
const MaxTenantSourceBytes = 64 << 20

// tenantSourceBudget is MaxTenantSourceBytes; tests lower it.
var tenantSourceBudget uint64 = MaxTenantSourceBytes

// ExecutionPolicy bounds one JavaScript run. There is no process, so CPU and
// PID limits do not exist; the deadline and WASM memory bound the run.
type ExecutionPolicy struct {
	MaxConcurrent           int
	TimeoutMS               int64
	MemoryBytes             int64
	OutputBytes, ProbeBytes int
	Capabilities            []string
}

type TenantPolicy struct {
	Tenant      string
	Revision    uint64
	Enabled     bool
	SourceBytes uint64 // the largest accepted script source
	Execution   ExecutionPolicy
}

func sortedNames(values []string, limit int) bool {
	if len(values) > limit {
		return false
	}
	for i, v := range values {
		if !name(v) || i > 0 && values[i-1] >= v {
			return false
		}
	}
	return true
}

func (p TenantPolicy) Validate() error {
	if raw, err := json.Marshal(p); err != nil || len(raw) > 4<<10 {
		return ErrContract
	}
	e := p.Execution
	if !name(p.Tenant) || p.Revision == 0 || p.SourceBytes < 1 || p.SourceBytes > MaxScriptBytes || e.MaxConcurrent < 1 || e.MaxConcurrent > 128 || e.TimeoutMS < 1 || e.TimeoutMS > 10*60_000 || e.MemoryBytes < 16<<20 || e.MemoryBytes > 1<<30 || e.OutputBytes < 1 || e.OutputBytes > 1<<20 || e.ProbeBytes < 1 || e.ProbeBytes > 1<<20 || !sortedNames(e.Capabilities, 7) || len(e.Capabilities) == 0 {
		return ErrContract
	}
	for _, c := range e.Capabilities {
		if c != "connect" && c != "dependency" && c != "exec" && c != "exit-connect" && c != "exit-resolve" && c != "file" && c != "healthz" {
			return ErrContract
		}
	}
	return nil
}

// UsesExit reports whether p allows a probe that only an exit check has.
func (p TenantPolicy) UsesExit() bool {
	return slices.Contains(p.Execution.Capabilities, "exit-connect") || slices.Contains(p.Execution.Capabilities, "exit-resolve")
}

func (p TenantPolicy) Clone() TenantPolicy {
	p.Execution.Capabilities = slices.Clone(p.Execution.Capabilities)
	return p
}

func (p TenantPolicy) AllowsSource(f SourceFact) bool {
	return f.Verify() == nil && p.AllowsDescriptor(f.Descriptor())
}

func (p TenantPolicy) AllowsDescriptor(f SourceDescriptor) bool {
	return p.Enabled && p.Validate() == nil && f.Validate() == nil && f.Tenant == p.Tenant && f.Length <= p.SourceBytes
}
