// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"testing"
)

func TestSetEngineEditsOnlyTheNamedValues(t *testing.T) {
	no, size, quiet := false, "128MiB", "1s"
	all := EngineChange{Build: &no, Size: &size, Quiet: &quiet}
	for name, c := range map[string]struct{ in, want string }{
		"block with comments": {
			"# top\nname: a\nengine:\n  build: true # why\n  logs:\n    # keep\n    size: 16MiB   # cap\nother: 1\n",
			"# top\nname: a\nengine:\n  build: false # why\n  logs:\n    # keep\n    size: 128MiB   # cap\n    quiet: 1s\nother: 1\n",
		},
		"flow": {
			"name: a\nengine:\n  build: true\n  logs: {quiet: 200ms, size: \"16MiB\"}\n",
			"name: a\nengine:\n  build: false\n  logs: {quiet: 1s, size: 128MiB}\n",
		},
		"no engine": {
			"name: a\n\n",
			"name: a\nengine:\n  build: false\n  logs:\n    quiet: 1s\n    size: 128MiB\n\n",
		},
		"empty engine": {
			"engine:\nname: a\n",
			"engine:\n  build: false\n  logs:\n    quiet: 1s\n    size: 128MiB\nname: a\n",
		},
		"crlf": {
			"engine:\r\n  build: true\r\n",
			"engine:\r\n  build: false\r\n  logs:\r\n    quiet: 1s\r\n    size: 128MiB\r\n",
		},
	} {
		got, err := SetEngine([]byte(c.in), all)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if string(got) != c.want {
			t.Errorf("%s:\n%q\nwant\n%q", name, got, c.want)
		}
	}
	bad := "1s\n x: y"
	if _, err := SetEngine([]byte("name: a\n"), EngineChange{Quiet: &bad}); !errors.Is(err, ErrEngineValue) {
		t.Fatal("injected text taken", err)
	}
	huge := "1h"
	if _, err := SetEngine([]byte("name: a\n"), EngineChange{Quiet: &huge}); !errors.Is(err, ErrEngineValue) {
		t.Fatal("out of range taken", err)
	}
	if _, err := SetEngine([]byte("engine: &e {build: true}\nother: *e\n"), EngineChange{Build: &no}); !errors.Is(err, ErrEngineLayout) {
		t.Fatal("an edit that reaches an alias taken", err)
	}
}
