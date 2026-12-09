// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

func TestTagMovedTextNamesEachService(t *testing.T) {
	web := deployment.ResourceKey("task", "tenant", "shop", "web")
	db := deployment.ResourceKey("task", "tenant", "shop", "db")
	got := tagMovedText([]deployment.TagMove{{Key: web, From: "a", To: "b"}, {Key: db, From: "a", To: "b", Refused: "ROLLING_DEPENDENCY_CONFLICT"}})
	if !strings.Contains(got, "re-creating web: image tag moved (IMAGE_TAG_MOVED)") || !strings.Contains(got, "image tag of db moved but it is kept running (ROLLING_DEPENDENCY_CONFLICT)") {
		t.Fatal(got)
	}
	if tagMovedText(nil) != "" {
		t.Fatal("text without moves")
	}
}
