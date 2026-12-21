// SPDX-License-Identifier: Apache-2.0

package access

// ExportPolicy is the cluster's exportable setting, committed with the
// accounts like ClockPolicy. While it is off (the default, also when none was
// ever set) the export calls, seal-export and snapshot-export, are refused:
// taking secret values and the state out of the cluster is something an
// administrator turns on for the window of an export and off again after.
// Revision is the catalog ordinal of the last change.
type ExportPolicy struct {
	Revision uint64
	On       bool `json:"on,omitempty"`
}

// ExportPolicyChange is set-exportable's payload.
type ExportPolicyChange struct {
	On bool `json:"on"`
}

// Export is the committed setting; Revision 0 means it was never set (off).
func (c Catalog) Export() ExportPolicy { return c.export }

// Exportable reports whether the export calls may answer.
func (c Catalog) Exportable() bool { return c.export.On }

// SetExportable changes the setting. Only a system administrator may, with
// the setting's own CAS (expected is its revision, 0 before the first
// change). A change to the value it already has is accepted and writes
// nothing.
func (c Catalog) SetExportable(actor string, expected uint64, on bool) (Catalog, error) {
	if !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	if c.export.Revision != expected {
		return c, ErrConflict
	}
	if c.export.On == on {
		return c, nil
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	n.export = ExportPolicy{Revision: n.revision, On: on}
	return n, nil
}
