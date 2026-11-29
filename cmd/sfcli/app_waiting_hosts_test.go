// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
)

func TestNoteWaitingHosts(t *testing.T) {
	var errOut bytes.Buffer
	c := &cli.Context{Err: &errOut}
	noteWaitingHosts(c, nil)
	if errOut.Len() != 0 {
		t.Fatal("no waiting host printed a note", errOut.String())
	}
	noteWaitingHosts(c, []string{"a.shop.example", "b.shop.example"})
	got := errOut.String()
	if strings.Count(got, "\n") != 2 || !strings.Contains(got, "route host a.shop.example") || !strings.Contains(got, "route host b.shop.example") || !strings.Contains(got, "sfcli domain requests") {
		t.Fatal(got)
	}
}
