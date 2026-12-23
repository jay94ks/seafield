// SPDX-License-Identifier: Apache-2.0

package volumes

import (
	"crypto/ed25519"
	"errors"
	"time"

	"golang.org/x/sys/unix"

	"github.com/jay94ks/seafield/internal/adopt"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// AdoptCheckFixed looks, read only, at the directory an old cluster used as a
// fixed volume and says, signed by this node, whether it is there under the
// storage root rootID whose attested path is rootPath. It creates, changes and
// removes nothing: a missing directory, a link that leaves the root and a
// mount point below it are refused. A rootPath of "" says this node has no
// such usable root.
func AdoptCheckFixed(rootID, rootPath, path string, bind adopt.Binding, now time.Time, key ed25519.PrivateKey, node [32]byte) adopt.Check {
	c := adopt.Check{Kind: adopt.KindVolumeFixed, Subject: path, Cluster: bind.Cluster, ExportDigest: bind.ExportDigest, Expect: adopt.FixedValue(rootID, rootPath, path), At: now.Unix()}
	refuse := func(reason, why string) adopt.Check {
		if len(why) > 400 {
			why = why[:400]
		}
		c.Verdict, c.Reason = adopt.VerdictRefused, reason+": "+why
		return adopt.Sign(c, key, node)
	}
	if rootPath == "" {
		return refuse(adopt.ReasonUnsupported, "this node has no usable storage root "+rootID)
	}
	root, err := nodestorage.OpenDirectory(rootPath)
	if err != nil {
		return refuse(adopt.ReasonUnreadable, "the storage root cannot be opened: "+err.Error())
	}
	defer root.Close()
	dir, err := nodestorage.OpenWithin(root, path)
	switch {
	case errors.Is(err, unix.ENOENT):
		return refuse(adopt.ReasonAbsent, "there is no directory at the path")
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.EXDEV), errors.Is(err, unix.ENOTDIR), errors.Is(err, nodestorage.ErrStorage):
		return refuse(adopt.ReasonMismatch, "the path is not a plain directory inside the storage root: "+err.Error())
	case err != nil:
		return refuse(adopt.ReasonUnreadable, err.Error())
	}
	_ = dir.Close()
	c.Observed = c.Expect
	return adopt.Sign(c, key, node)
}
