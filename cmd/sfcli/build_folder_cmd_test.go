// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
	"testing"
)

func TestFolderBuildImageNames(t *testing.T) {
	repository, tags, err := imageName([]string{"shop/web:1.2", "shop/web", "shop/web:1.2"})
	if err != nil || repository != "shop/web" || !slices.Equal(tags, []string{"1.2", "latest"}) {
		t.Fatal(repository, tags, err)
	}
	for _, refused := range [][]string{
		{"shop/web", "shop/api"}, {"Shop/web"}, {"shop/web:"}, {""}, {"shop/web:{version}"}, {"registry.example:5000/shop/web@sha256:00"},
	} {
		if repository, tags, err := imageName(refused); err == nil {
			t.Fatal(refused, "was taken as", repository, tags)
		}
	}
}
