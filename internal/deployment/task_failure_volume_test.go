// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/workload"
	"github.com/moby/moby/api/types/container"
)

// moby/buildkit's rootless image declares a VOLUME; a service that does not
// mount it fails with a code and a log line naming the path.
func TestUnmountedImageVolumeNamesItsPath(t *testing.T) {
	image := &container.Config{User: "1000:1000", Entrypoint: []string{"rootlesskit", "buildkitd"}, Volumes: map[string]struct{}{"/home/user/.local/share/buildkit": {}}}
	_, err := workload.ResolveProcess("sha256:"+strings.Repeat("a", 64), image, workload.ProcessOverrides{User: "10001:10001"})
	if !errors.Is(err, workload.ErrProcessVolume) || !errors.Is(err, workload.ErrProcess) || !strings.Contains(err.Error(), "/home/user/.local/share/buildkit") {
		t.Fatalf("got %v", err)
	}
	if code := PreparationFailure(err); code != FailureProcessVolume || failureText(code) == "" {
		t.Fatalf("code %q", code)
	}
	if _, err := workload.ResolveProcess("sha256:"+strings.Repeat("a", 64), image, workload.ProcessOverrides{User: "10001:10001", MountTargets: []string{"/home/user/.local/share/buildkit"}}); err != nil {
		t.Fatalf("mounted VOLUME: %v", err)
	}
}
