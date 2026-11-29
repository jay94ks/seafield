// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"io"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/jay94ks/seafield/internal/cli"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// lifecyclePolicyFile is lifecycle-policy.yaml: the tenant's limits for
// running lifecycle scripts. Sizes are written like 256KiB, times like 30s.
// timeout and memory default to 30s and 32MiB; the other limits are needed.
type lifecyclePolicyFile struct {
	Version   int    `yaml:"version"`
	Enabled   bool   `yaml:"enabled"`
	Source    string `yaml:"source"`
	Execution struct {
		MaxConcurrent int      `yaml:"concurrency"`
		Timeout       string   `yaml:"timeout,omitempty"`
		Memory        string   `yaml:"memory,omitempty"`
		Output        string   `yaml:"output"`
		Probe         string   `yaml:"probe"`
		Capabilities  []string `yaml:"capabilities,omitempty"`
	} `yaml:"execution"`
	// Modules is reserved for script imports; any value is refused.
	Modules reservedKey `yaml:"modules,omitempty"`
}

// reservedKey notes that a reserved key was written, whatever its value.
type reservedKey struct{ set bool }

func (r *reservedKey) UnmarshalYAML(*yaml.Node) error {
	r.set = true
	return nil
}

type policyReader struct{ err error }

func (r *policyReader) size(name, text string) uint64 {
	if r.err != nil || text == "" {
		return 0
	}
	v, err := cli.ParseSize(text)
	if err != nil {
		r.err = fmt.Errorf("%s: %w", name, err)
	}
	return uint64(v)
}

func (r *policyReader) millis(name, text string) int64 {
	if r.err != nil {
		return 0
	}
	if text == "" {
		return 0
	}
	v, err := time.ParseDuration(text)
	if err != nil || v < 0 {
		r.err = fmt.Errorf("%s must be a time such as 30s", name)
	}
	return v.Milliseconds()
}

// policy converts the file for tenant; the server checks the limits.
func (f lifecyclePolicyFile) policy(tenant string) (checker.TenantPolicy, error) {
	if f.Version != 1 {
		return checker.TenantPolicy{}, errors.New("the first line must be 'version: 1'")
	}
	if f.Modules.set {
		return checker.TenantPolicy{}, errors.New("modules: INVALID_FIELD: modules are not accepted yet")
	}
	var r policyReader
	e := f.Execution
	p := checker.TenantPolicy{Tenant: tenant, Enabled: f.Enabled, SourceBytes: r.size("source", f.Source)}
	p.Execution = checker.ExecutionPolicy{MaxConcurrent: e.MaxConcurrent, TimeoutMS: r.millis("execution.timeout", e.Timeout), MemoryBytes: int64(r.size("execution.memory", e.Memory)), OutputBytes: int(r.size("execution.output", e.Output)), ProbeBytes: int(r.size("execution.probe", e.Probe)), Capabilities: e.Capabilities}
	if e.Timeout == "" {
		p.Execution.TimeoutMS = checker.DefaultTimeoutMS
	}
	if e.Memory == "" {
		p.Execution.MemoryBytes = checker.DefaultMemoryBytes
	}
	if r.err != nil {
		return p, r.err
	}
	// The server gives the policy its revision; check the rest here.
	check := p
	check.Revision = 1
	if err := check.Validate(); err != nil {
		return p, fmt.Errorf("the policy is not valid: %w", err)
	}
	return p, nil
}

// writeLifecyclePolicy prints a stored policy as lifecycle-policy.yaml.
func writeLifecyclePolicy(w io.Writer, p checker.TenantPolicy) error {
	var f lifecyclePolicyFile
	f.Version, f.Enabled = 1, p.Enabled
	ms := func(v int64) string { return (time.Duration(v) * time.Millisecond).String() }
	size := func(v uint64) string { return cli.Size(v).String() }
	f.Source = size(p.SourceBytes)
	e := p.Execution
	f.Execution.MaxConcurrent, f.Execution.Timeout, f.Execution.Memory = e.MaxConcurrent, ms(e.TimeoutMS), size(uint64(e.MemoryBytes))
	f.Execution.Output, f.Execution.Probe, f.Execution.Capabilities = size(uint64(e.OutputBytes)), size(uint64(e.ProbeBytes)), e.Capabilities
	fmt.Fprintf(w, "# tenant %s, revision %d\n", p.Tenant, p.Revision)
	e2 := yaml.NewEncoder(w)
	e2.SetIndent(2)
	if err := e2.Encode(f); err != nil {
		return err
	}
	return e2.Close()
}
