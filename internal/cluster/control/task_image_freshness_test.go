// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

// A tag service's row compares the digest its container runs with the
// app's last resolution of the tag; a digest reference gets none.
func TestTaskImageFreshness(t *testing.T) {
	running := "docker.io/library/php@sha256:" + strings.Repeat("c", 64)
	moved := "docker.io/library/php@sha256:" + strings.Repeat("d", 64)
	resolved := func(r deployment.ImageResolution) func(string) (deployment.ImageResolution, bool) {
		return func(tag string) (deployment.ImageResolution, bool) {
			return r, tag == "docker.io/library/php:8.3-fpm"
		}
	}
	for _, c := range []struct {
		name, image, digest string
		r                   deployment.ImageResolution
		want                TaskView
	}{
		{"moved", "php:8.3-fpm", running, deployment.ImageResolution{Digest: moved}, TaskView{ImageDigest: running, ImageLatest: moved, ImageUpdate: true}},
		{"same", "php:8.3-fpm", running, deployment.ImageResolution{Digest: running}, TaskView{ImageDigest: running, ImageLatest: running}},
		{"unreported", "php:8.3-fpm", "", deployment.ImageResolution{Digest: moved}, TaskView{ImageLatest: moved}},
		{"unreachable", "php:8.3-fpm", running, deployment.ImageResolution{Code: "UNREACHABLE"}, TaskView{ImageDigest: running, ImageSource: "registry-unreachable"}},
		{"missing", "php:8.3-fpm", running, deployment.ImageResolution{Code: "NOT_FOUND"}, TaskView{ImageDigest: running, ImageSource: "registry-missing"}},
		{"denied", "php:8.3-fpm", running, deployment.ImageResolution{Code: "DENIED"}, TaskView{ImageDigest: running}},
		{"digest reference", running, running, deployment.ImageResolution{Digest: moved}, TaskView{ImageDigest: running}},
	} {
		row := TaskView{ImageDigest: c.digest}
		freshness(&row, c.image, resolved(c.r))
		if row.ImageDigest != c.want.ImageDigest || row.ImageLatest != c.want.ImageLatest || row.ImageUpdate != c.want.ImageUpdate || row.ImageSource != c.want.ImageSource {
			t.Errorf("%s: %+v", c.name, row)
		}
	}
}
