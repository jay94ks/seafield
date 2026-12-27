// SPDX-License-Identifier: Apache-2.0

package access

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

// AdoptedSetting is the export item of an older cluster one cluster setting
// or volume folder grant was adopted from. Target names the setting here,
// Written is the digest of what the adoption wrote.
type AdoptedSetting struct {
	Target, ExportDigest, OldID string
	OldRevision                 uint64
	Written                     [32]byte
}

func adoptedRow(target string) string {
	d := sha256.Sum256([]byte(target))
	return "a/" + hex.EncodeToString(d[:])
}

func compareAdopted(a, b AdoptedSetting) int { return strings.Compare(a.Target, b.Target) }

func validAdoptedSettings(list []AdoptedSetting) bool {
	for i, a := range list {
		if a.Target == "" || len(a.Target) > 1024 || a.ExportDigest == "" || i > 0 && list[i-1].Target >= a.Target {
			return false
		}
	}
	return len(list) <= maxRecords
}

// AdoptedSettings lists the provenance of the adopted settings, by target.
func (c Catalog) AdoptedSettings() []AdoptedSetting { return slices.Clone(c.adoptedSettings) }

// AdoptedSetting is the provenance of target, if it was adopted.
func (c Catalog) AdoptedSetting(target string) (AdoptedSetting, bool) {
	i, ok := slices.BinarySearchFunc(c.adoptedSettings, AdoptedSetting{Target: target}, compareAdopted)
	if !ok {
		return AdoptedSetting{}, false
	}
	return c.adoptedSettings[i], true
}

// WithAdoptedSetting records where a setting came from. An empty
// ExportDigest drops the record of the target.
func (c Catalog) WithAdoptedSetting(a AdoptedSetting) (Catalog, error) {
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	i, found := slices.BinarySearchFunc(n.adoptedSettings, a, compareAdopted)
	switch {
	case a.ExportDigest == "" && found:
		n.adoptedSettings = slices.Delete(n.adoptedSettings, i, i+1)
	case a.ExportDigest == "":
	case found:
		n.adoptedSettings[i] = a
	default:
		n.adoptedSettings = slices.Insert(n.adoptedSettings, i, a)
	}
	if !validAdoptedSettings(n.adoptedSettings) {
		return c, ErrInvalid
	}
	return n, nil
}

// WithoutNodeCLI, WithoutClockSkew and WithoutAccessPolicy put a setting back
// to never set, which is what taking an adoption back leaves. Only a system
// administrator may.
func (c Catalog) WithoutNodeCLI(actor string) (Catalog, error) {
	return c.unset(actor, func(n *Catalog) { n.nodeCLI = NodeCLIPolicy{} })
}

func (c Catalog) WithoutClockSkew(actor string) (Catalog, error) {
	return c.unset(actor, func(n *Catalog) { n.clock = ClockPolicy{} })
}

func (c Catalog) WithoutAccessPolicy(actor string) (Catalog, error) {
	return c.unset(actor, func(n *Catalog) { n.access = AccessPolicy{} })
}

func (c Catalog) unset(actor string, change func(*Catalog)) (Catalog, error) {
	if !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	change(&n)
	return n, nil
}
