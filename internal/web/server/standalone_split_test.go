// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

// The web form's flat definition must pass sfcd's compose rules once split:
// every network, named volume and secret the service uses needs a top-level
// binding, which the flat definition (one app.yaml service) cannot carry.
func TestSplitStandaloneBindsReferences(t *testing.T) {
	flat := "name: try-shell\nlifetime: temp\nttl: 1h\ngrace: 10m\nmode: shell\n" +
		"image: docker.io/library/busybox:1.36\ncommand: [/bin/sh]\n" +
		"networks: {shop-net: {}, shop-back: {aliases: [tool]}}\n" +
		"volumes: [uploads:/srv/uploads:ro, {type: volume, source: cache, target: /cache}]\n" +
		"secrets: [{source: shop-db, target: /run/secrets/db}]\n"
	def, doc, err := splitStandalone([]byte(flat))
	if err != nil || def.Name != "try-shell" || def.Mode != "shell" {
		t.Fatalf("split: %v %+v", err, def)
	}
	c, err := deployment.ParseStandalone(doc)
	if err != nil {
		t.Fatalf("sfcd refuses the split document: %v\n%s", err, doc)
	}
	for _, n := range []string{"shop-net", "shop-back"} {
		if !c.Networks[n].External {
			t.Fatalf("network %s not external: %+v", n, c.Networks)
		}
	}
	if !c.Volumes["uploads"].External || !c.Volumes["cache"].External || !c.Secrets["shop-db"].External {
		t.Fatalf("bindings: %+v %+v", c.Volumes, c.Secrets)
	}

	// The form's CPU·memory limits are service fields sfcd accepts (no deploy section).
	_, doc, err = splitStandalone([]byte("name: test\nlifetime: fixed\nrestart: on-failure\nmode: shell\nimage: ubuntu:latest\ncommand: [/bin/sh]\ntty: true\nstdin_open: true\nlogging: {driver: local, options: {max-size: 10m, max-file: \"3\"}}\ncpus: \"1\"\nmem_limit: 64M\nx-sfc: {node: jay4}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c, err = deployment.ParseStandalone(doc); err != nil || c.Services["test"].CPUs != "1" || c.Services["test"].Memory != "67108864" {
		t.Fatalf("limits: %v %+v", err, c.Services["test"])
	}

	// No references → no top-level sections.
	_, doc, err = splitStandalone([]byte("name: bare\nlifetime: fixed\nimage: docker.io/library/busybox:1.36\n"))
	if err != nil || strings.Contains(string(doc), "external") {
		t.Fatalf("bare: %v\n%s", err, doc)
	}
	if _, err = deployment.ParseStandalone(doc); err != nil {
		t.Fatalf("bare refused: %v", err)
	}

	// A networks list stays sfcd's own explicit-attachment error.
	_, doc, _ = splitStandalone([]byte("name: listed\nlifetime: fixed\nimage: docker.io/library/busybox:1.36\nnetworks: [shop-net]\n"))
	var in *deployment.InputError
	if _, err = deployment.ParseStandalone(doc); !errors.As(err, &in) || in.Code != "EXPLICIT_ATTACHMENTS_REQUIRED" {
		t.Fatalf("list: %v", err)
	}
}
