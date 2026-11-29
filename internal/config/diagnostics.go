// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"strconv"

	"github.com/jay94ks/seafield/internal/logsub"
)

// Diagnostics is node.yaml diagnostics (devel/design/diagnostics.md 3절):
// what this server's root allows for its sfcd's debug logs and deep
// diagnostic reads. It is the only switch: nothing turns debug on
// remotely, and sfcd reads this block again on reload (SIGHUP).
type Diagnostics struct {
	// Enabled allows deep diagnostic reads and debug logs. Without it
	// (or without the block) only the basic diagnostics bundle, sfcd's
	// info log ring and refusal records are there.
	Enabled bool `yaml:"enabled,omitempty" json:",omitempty"`
	// Debug lists the features logged at debug (logsub names or all).
	Debug []string `yaml:"debug,omitempty" json:",omitempty"`
	// Size is the in-memory log ring: a byte count or KiB/MiB/GiB,
	// 1MiB–64MiB, default 8MiB.
	Size string `yaml:"size,omitempty" json:",omitempty"`
	// Last writes the newest 1MiB of the ring to data/logs/sfcd-last.jsonl
	// when sfcd stops, so a server that died can still be looked at.
	Last bool `yaml:"last,omitempty" json:",omitempty"`
}

const (
	MinDiagnosticsSize = 1 << 20
	MaxDiagnosticsSize = 64 << 20
)

// Validate checks the block: debug, size and last need enabled, names
// are the fixed list, size is in range.
func (d Diagnostics) Validate() error {
	if !d.Enabled && (len(d.Debug) > 0 || d.Size != "" || d.Last) {
		return errors.New("invalid field diagnostics: debug, size and last need diagnostics.enabled: true")
	}
	if _, err := logsub.Expand(d.Debug); err != nil {
		return errors.New("invalid field diagnostics.debug: " + err.Error())
	}
	_, err := d.SizeBytes()
	return err
}

// DebugSubs is diagnostics.debug as feature names (empty when off).
func (d Diagnostics) DebugSubs() []logsub.Sub {
	if !d.Enabled {
		return nil
	}
	subs, _ := logsub.Expand(d.Debug)
	return subs
}

// SizeBytes is diagnostics.size in bytes, or the default.
func (d Diagnostics) SizeBytes() (int, error) {
	if d.Size == "" {
		return logsub.DefaultRingBytes, nil
	}
	m := sizePattern.FindStringSubmatch(d.Size)
	if m == nil {
		return 0, errors.New("invalid field diagnostics.size: a byte count or a whole number with KiB, MiB or GiB (for example 8MiB)")
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err == nil {
		n <<= map[string]uint{"": 0, "KiB": 10, "MiB": 20, "GiB": 30}[m[2]]
	}
	if err != nil || n < MinDiagnosticsSize || n > MaxDiagnosticsSize {
		return 0, errors.New("invalid field diagnostics.size: must be 1MiB–64MiB")
	}
	return int(n), nil
}
