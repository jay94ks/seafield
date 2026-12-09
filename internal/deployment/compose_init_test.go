// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"
)

// init is a plain compose bool, read for apps and standalone containers.
func TestComposeInitField(t *testing.T) {
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	for name, parse := range map[string]func([]byte) (Compose, error){"app": ParseCompose, "standalone": ParseStandalone} {
		for value, want := range map[string]bool{"": false, "    init: true\n": true, "    init: false\n": false} {
			c, err := parse([]byte("name: demo\nservices:\n  web:\n    image: " + image + "\n" + value))
			if err != nil {
				t.Fatal(name, value, err)
			}
			if c.Services["web"].Init != want {
				t.Fatal(name, "init", value, c.Services["web"].Init)
			}
		}
		if _, err := parse([]byte("name: demo\nservices:\n  web:\n    image: " + image + "\n    init: maybe\n")); err == nil {
			t.Fatal(name, "non-bool init accepted")
		}
	}
}
