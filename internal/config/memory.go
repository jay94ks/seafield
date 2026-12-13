// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Memory is node.yaml memory: what the node daemons (sfcd and sfed) may
// hold in RAM, page cache included.
type Memory struct {
	// Daemons is the memory.high of the one systemd slice that holds sfcd and
	// sfed: "10%" of the node's physical memory (also the default) or a size
	// such as "512MiB" (KiB/MiB/GiB/TiB). Past it the kernel reclaims their
	// file pages and throttles their allocations; nothing is killed.
	Daemons string `yaml:"daemons,omitempty" json:",omitempty"`
	// Reserve is the RAM kept for the system (sfcd, sfed, the OS) that
	// workloads may not reserve: "12%" of the node's memory (also the default,
	// never below the smaller of a quarter of RAM and 384MiB, never above a
	// quarter) or a size such as "1GiB". A percentage is at most 50%, a size
	// at least 128MiB; either is held to half of the node's memory.
	Reserve string `yaml:"reserve,omitempty" json:",omitempty"`
	// WorkloadSwap is the swap the node's workloads may use together: "50%" of
	// the node's swap (also the default) or a size such as "4GiB", held to the
	// node's swap. A percentage is 1 to 100, a size at least 64MiB.
	WorkloadSwap string `yaml:"workloadSwap,omitempty" json:",omitempty"`
}

const (
	DefaultDaemonMemoryPercent = 10
	// MinDaemonMemory keeps a typo from throttling the daemons to a crawl.
	MinDaemonMemory = 128 << 20
)

// DaemonsBytes is memory.daemons in bytes for a node with ram bytes of
// physical memory, and whether the file set it (false: the default).
func (m Memory) DaemonsBytes(ram uint64) (uint64, bool, error) {
	pct := float64(DefaultDaemonMemoryPercent)
	set := false
	switch v := strings.TrimSpace(m.Daemons); {
	case v == "":
	case logsPercent.MatchString(v):
		pct, _ = strconv.ParseFloat(logsPercent.FindStringSubmatch(v)[1], 64)
		if pct <= 0 || pct > 100 {
			return 0, false, errors.New("memory.daemons must be more than 0% and at most 100%")
		}
		set = true
	case logsSize.MatchString(v):
		g := logsSize.FindStringSubmatch(v)
		n, err := strconv.ParseUint(g[1], 10, 64)
		shift := map[string]uint{"KiB": 10, "MiB": 20, "GiB": 30, "TiB": 40}[g[2]]
		if err != nil || n == 0 || n > (1<<62)>>shift {
			return 0, false, errors.New("memory.daemons is out of range")
		}
		if n<<shift < MinDaemonMemory {
			return 0, false, errors.New("memory.daemons must be at least 128MiB")
		}
		return n << shift, true, nil
	default:
		return 0, false, errors.New(`memory.daemons must be a percentage ("10%") or a size ("512MiB")`)
	}
	return max(uint64(float64(ram)*pct/100), MinDaemonMemory), set, nil
}

// MinReserve and MinWorkloadSwap keep a typo from starving the system or
// switching workload swap off by accident.
const (
	MinReserve      = 128 << 20
	MinWorkloadSwap = 64 << 20
)

var memPercent = regexp.MustCompile(`^([0-9]{1,3}(?:\.[0-9]+)?)%$`)

// sizeOrPercent reads "NN%" or "NNMiB"; set is false for an empty value.
func sizeOrPercent(name, v string, maxPct float64, minSize uint64) (pct float64, size uint64, set bool, err error) {
	switch v = strings.TrimSpace(v); {
	case v == "":
		return 0, 0, false, nil
	case memPercent.MatchString(v):
		pct, _ = strconv.ParseFloat(memPercent.FindStringSubmatch(v)[1], 64)
		if pct <= 0 || pct > maxPct {
			return 0, 0, false, fmt.Errorf("memory.%s must be more than 0%% and at most %g%%", name, maxPct)
		}
		return pct, 0, true, nil
	case logsSize.MatchString(v):
		g := logsSize.FindStringSubmatch(v)
		n, perr := strconv.ParseUint(g[1], 10, 64)
		shift := map[string]uint{"KiB": 10, "MiB": 20, "GiB": 30, "TiB": 40}[g[2]]
		if perr != nil || n == 0 || n > (1<<62)>>shift {
			return 0, 0, false, fmt.Errorf("memory.%s is out of range", name)
		}
		if n<<shift < minSize {
			return 0, 0, false, fmt.Errorf("memory.%s must be at least %dMiB", name, minSize>>20)
		}
		return 0, n << shift, true, nil
	}
	return 0, 0, false, fmt.Errorf(`memory.%s must be a percentage ("12%%") or a size ("1GiB")`, name)
}

// ReserveBytes is memory.reserve for a node with ram bytes: the override in
// bytes (held to half of ram), and whether the file set it (false: derive).
func (m Memory) ReserveBytes(ram uint64) (uint64, bool, error) {
	pct, size, set, err := sizeOrPercent("reserve", m.Reserve, 50, MinReserve)
	if err != nil || !set {
		return 0, false, err
	}
	if size == 0 {
		size = uint64(float64(ram) * pct / 100)
	}
	return max(min(size, ram/2), min(MinReserve, ram/2)), true, nil
}

// WorkloadSwapBytes is memory.workloadSwap for a node with swap bytes of
// swap: the budget in bytes (held to swap), and whether the file set it.
func (m Memory) WorkloadSwapBytes(swap uint64) (uint64, bool, error) {
	pct, size, set, err := sizeOrPercent("workloadSwap", m.WorkloadSwap, 100, MinWorkloadSwap)
	if err != nil || !set {
		return 0, false, err
	}
	if size == 0 {
		size = uint64(float64(swap) * pct / 100)
	}
	return min(size, swap), true, nil
}

// Validate checks the memory section.
func (m Memory) Validate() error {
	if _, _, err := m.DaemonsBytes(1 << 40); err != nil {
		return err
	}
	if _, _, err := m.ReserveBytes(1 << 40); err != nil {
		return err
	}
	_, _, err := m.WorkloadSwapBytes(1 << 40)
	return err
}
