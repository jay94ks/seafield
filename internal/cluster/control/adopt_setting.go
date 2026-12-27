// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// A setting of the old cluster (a quota, a DNS policy, a firewall, ...) is
// adopted by one action of the book that owns it, and all of them answer a
// second import the same way. The last export is taken right before the old
// cluster stops, after an earlier one was already imported, so an item can come
// again with another digest, and an item can be gone from the new bundle.
//
// The request names the digest it replaces (Adoption.Replaces) and an empty
// Data takes the adoption back. The three checks below are the only ways a
// setting that exists is replaced or taken back. A removal has no revision of
// its own (the item is not in the new bundle), so only Replaces and the
// "changed here" check protect it.

// adoptedSetting is what a setting remembers of the export item that made it.
type adoptedSetting struct {
	ExportDigest string
	OldRevision  uint64
	// Changed says that the setting is no longer what the adoption wrote.
	Changed bool
}

// settingAdoption is the verdict of adoptSettingCheck.
type settingAdoption int

const (
	// settingNew: nothing was adopted for this item; the caller writes it, and
	// refuses itself when the setting exists for another reason.
	settingNew settingAdoption = iota
	// settingReplace: the item replaces the recorded adoption (a removal when
	// the Data is empty).
	settingReplace
	// settingRefused: the refusal is in the returned writes and code.
	settingRefused
)

// adoptSettingCheck decides one item against what the setting remembers of its
// adoption (nil: the setting was not adopted from an export, or does not
// exist). what names the setting in the logged reason. A refusal says which
// check failed.
func adoptSettingCheck(a exportbundle.Adoption, rec *adoptedSetting, what string) (settingAdoption, map[string][]byte, state.Code) {
	removal := len(a.Data) == 0
	if rec == nil {
		switch {
		case removal:
			w, c := state.RefuseCode(AdoptCheckRefused, "adopt "+a.Kind+": "+what+" was not adopted from an export, so there is nothing to take back")
			return settingRefused, w, c
		case a.Replaces != "":
			w, c := state.RefuseCode(AdoptCheckRefused, "adopt "+a.Kind+": "+what+" names an adoption it replaces, but none is recorded")
			return settingRefused, w, c
		}
		return settingNew, nil, state.Applied
	}
	if !removal && a.Digest == rec.ExportDigest {
		w, c := state.RefuseCode(AdoptAlready, "adopt "+a.Kind+": "+what+" is already adopted from this export")
		return settingRefused, w, c
	}
	switch {
	case a.Replaces != rec.ExportDigest:
		w, c := state.RefuseCode(AdoptCheckRefused, "adopt "+a.Kind+": "+what+" does not replace the adoption recorded for it")
		return settingRefused, w, c
	case !removal && a.OldRevision < rec.OldRevision:
		w, c := state.RefuseCode(AdoptCheckRefused, "adopt "+a.Kind+": "+what+" is older than the adoption recorded for it")
		return settingRefused, w, c
	case rec.Changed:
		w, c := state.RefuseCode(AdoptCheckRefused, "adopt "+a.Kind+": "+what+" was changed in this cluster since it was adopted")
		return settingRefused, w, c
	}
	return settingReplace, nil, state.Applied
}
