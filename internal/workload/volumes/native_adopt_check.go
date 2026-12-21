// SPDX-License-Identifier: Apache-2.0

package volumes

import (
	"context"
	"crypto/ed25519"
	"os"
	"time"

	cerrdefs "github.com/containerd/errdefs"

	"github.com/jay94ks/seafield/internal/adopt"
)

// AdoptCheckManaged looks, read only, at the engine volume an old cluster
// left under native and says, signed by this node, whether it is the one the
// bundle names: it exists as a local volume with a real directory and carries
// the owner label (old cluster and node key) the bundle expects. It creates,
// changes and removes nothing; refusals say absent, mismatch or unreadable.
func (m *NativeManager) AdoptCheckManaged(ctx context.Context, native, owner string, bind adopt.Binding, now time.Time, key ed25519.PrivateKey, node [32]byte) adopt.Check {
	c := adopt.Check{Kind: adopt.KindVolumeManaged, Subject: native, Cluster: bind.Cluster, ExportDigest: bind.ExportDigest, Expect: adopt.VolumeValue(native, owner), At: now.Unix()}
	refuse := func(reason, why string) adopt.Check {
		c.Verdict, c.Reason = adopt.VerdictRefused, reason+": "+why
		return adopt.Sign(c, key, node)
	}
	if m == nil || m.driver.engine == nil || native == "" || owner == "" {
		return refuse(adopt.ReasonUnsupported, "no engine, native name or owner to check")
	}
	got, err := m.driver.engine.VolumeInspect(ctx, native)
	switch {
	case cerrdefs.IsNotFound(err):
		return refuse(adopt.ReasonAbsent, "the engine has no volume "+native)
	case err != nil:
		return refuse(adopt.ReasonUnreadable, err.Error())
	}
	v := got.Volume
	if v.Name != native || v.Driver != "local" || v.Scope != "local" || v.Labels["org.sfc.kind"] != "volume" {
		return refuse(adopt.ReasonMismatch, "it is not a local engine volume of this kind")
	}
	if info, err := os.Lstat(v.Mountpoint); err != nil || !info.IsDir() {
		return refuse(adopt.ReasonUnreadable, "its data directory is not readable here")
	}
	c.Observed = adopt.VolumeValue(v.Name, v.Labels["org.sfc.owner"])
	return adopt.Sign(c, key, node)
}
