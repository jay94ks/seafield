// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"testing"
)

func TestWriteSfcdLogLine(t *testing.T) {
	var b bytes.Buffer
	writeSfcdLogLine(&b, `{"time":"2026-11-29T00:00:01Z","level":"DEBUG","sub":"network","msg":"route up","peer":"node-b","n":3,"why":"two words"}`)
	writeSfcdLogLine(&b, `not json`)
	want := "2026-11-29T00:00:01Z DEBUG network route up n=3 peer=node-b why=\"two words\"\nnot json\n"
	if b.String() != want {
		t.Fatalf("got %q", b.String())
	}
}
