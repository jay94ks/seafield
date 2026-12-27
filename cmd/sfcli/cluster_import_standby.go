// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

func noteImportRequestID(bundleID string, snapshotIndex uint64) string {
	h := sha256.Sum256([]byte("standby-note-import\x00" + bundleID + "\x00" + strconv.FormatUint(snapshotIndex, 10)))
	return "adopt-note-" + hex.EncodeToString(h[:16])
}

// importNow is the clock of the age a refusal tells; tests set it.
var importNow = time.Now

// exportedWhen says when a bundle was exported (the manifest's SnapshotAt, Unix
// milliseconds) and how long ago, so that whoever is refused sees whether it is
// an early export.
func exportedWhen(at uint64) string {
	if at == 0 {
		return "exported at an unknown time"
	}
	t := time.UnixMilli(int64(at)).UTC()
	age := importNow().Sub(t)
	var ago string
	switch {
	case age < 0:
		ago = "in the future"
	case age < time.Hour:
		ago = fmt.Sprintf("%d minute(s) ago", int(age/time.Minute))
	case age < 48*time.Hour:
		ago = fmt.Sprintf("%d hour(s) ago", int(age/time.Hour))
	default:
		ago = fmt.Sprintf("%d days ago", int(age/(24*time.Hour)))
	}
	return "exported " + t.Format("2006-01-02 15:04") + " UTC, " + ago
}

// guardBundle decides, before anything is adopted, whether bundle id (snapshot
// index) may be imported into a cluster in this standby phase, and notes it
// while the cluster waits. It says which bundle was noted last.
//
//   - a cluster that never waited is not checked;
//   - while it waits, the bundle is noted (the same one again is not an error)
//     and one older than the last noted is refused by name;
//   - after the switch, a bundle older than the last noted is refused, and so is
//     the first one when it is the only bundle ever noted: that is the one that
//     was imported before the old cluster stopped, and the volumes and apps
//     must come from the last export. allowFirst lifts only that refusal.
func guardBundle(ctx context.Context, out io.Writer, send adoptSender, id string, index, exportedAt uint64, allowFirst bool) error {
	phase, noted, err := send.Standby(ctx)
	if err != nil {
		return fmt.Errorf("cannot read the standby record of the cluster: %w", err)
	}
	if phase == "" {
		return nil
	}
	if noted.Last != "" {
		fmt.Fprintf(out, "bundle noted last: %s (snapshot index %d)\n", noted.Last, noted.LastIndex)
	}
	switch phase {
	case control.StandbyWaiting:
		code, reason, err := send.NoteImport(id, index)
		if err != nil {
			return fmt.Errorf("cannot note the bundle %s in the cluster: %w", id, err)
		}
		if code != "" && code != control.AdoptAlready {
			return fmt.Errorf("the cluster does not take the bundle %s: %s", id, reason)
		}
	case control.StandbySwitched:
		if noted.Last == "" {
			return nil
		}
		switch {
		case index < noted.LastIndex:
			return fmt.Errorf("the bundle %s (snapshot index %d) is older than the bundle imported last (%s, snapshot index %d): import the last export", id, index, noted.Last, noted.LastIndex)
		case id == noted.Last && noted.Last == noted.First && !allowFirst:
			return fmt.Errorf("the bundle %s (%s) is the bundle of the first import, the only one noted before the switch: import the last export (--allow-first-bundle imports this one anyway)", id, exportedWhen(exportedAt))
		}
	}
	return nil
}
