// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"strings"
	"testing"
)

func TestStandaloneUsesOriginalServiceCompilerAndOwnStableNamespace(t *testing.T) {
	f, input, ctx, _ := externalFixture(t)
	input.Name = ""
	input.Sfc.Delivery = nil
	for name := range input.Services {
		if len(input.Services) > 1 {
			delete(input.Services, name)
		}
	}
	for name, service := range input.Services {
		service.DependsOn = nil
		service.Sfc.Nodes = nil
		service.Sfc.PerNode = 0
		input.Services[name] = service
	}
	raw, err := marshalApp(input)
	if err != nil {
		t.Fatal(err)
	}
	ctx.Project = ""
	// Named references use the same committed-source discovery as app.yaml.
	ctx.ExternalNetworks = nil
	b, err := CompileStandaloneDocument(raw, "debug", f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if b.Scope().App != StandaloneScopeName(ctx.Tenant, "debug") || b.StandaloneName() != "debug" || b.OriginalDocument() == nil || !bytes.Equal(b.OriginalDocument().Body, raw) {
		t.Fatal("lost public source or owner kind")
	}
	service, _, err := b.TaskInput("web")
	if err != nil || len(service.Networks["app"].Aliases) != 0 {
		t.Fatal("omitted alias introduced a managed DNS requirement", service, err)
	}
	encoded, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := DecodeBlueprint(encoded)
	if err != nil || restored.Digest() != b.Digest() {
		t.Fatal("original standalone plan did not roundtrip", err)
	}
	if restored.CheckStandaloneInput() != nil || restored.CheckAppInput() == nil {
		t.Fatal("standalone forked the app service validation")
	}
	if StandaloneScopeName("tenant", "debug") == StandaloneScopeName("other", "debug") || StandaloneScopeName("tenant", "debug") == StandaloneScopeName("tenant", "other") {
		t.Fatal("internal owner namespace collided")
	}
}

func TestStandaloneRejectsAppOrReplicaCoupling(t *testing.T) {
	f, input, ctx, _ := externalFixture(t)
	input.Name = ""
	input.Sfc.Delivery = nil
	for name := range input.Services {
		if len(input.Services) > 1 {
			delete(input.Services, name)
		}
	}
	for name, service := range input.Services {
		service.DependsOn = nil
		input.Services[name] = service
	}
	for _, mutate := range []func(*Compose){func(c *Compose) {
		for name, s := range c.Services {
			s.DependsOn = Dependencies{"other": {Condition: "service_started"}}
			c.Services[name] = s
		}
	}, func(c *Compose) {
		for name, s := range c.Services {
			s.Sfc.Nodes = []string{"node"}
			s.Sfc.PerNode = 1
			c.Services[name] = s
		}
	}, func(c *Compose) {
		for _, s := range c.Services {
			c.Services["second"] = s
			break
		}
	}} {
		raw, _ := marshalApp(input)
		copy, err := ParseApp(raw)
		if err != nil {
			t.Fatal(err)
		}
		mutate(&copy)
		raw, err = marshalApp(copy)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = CompileStandaloneDocument(raw, "debug", f.c, ctx); err == nil {
			t.Fatal("coupled app accepted as standalone")
		}
	}
}

// The progressive marker is internal: only the cluster sets it on the record
// behind a standalone container. An app.yaml that names it is refused
// (INVALID_FIELD under x-sfc, UNSUPPORTED_FIELD at the top level).
func TestProgressiveMarkerIsNotAcceptedFromAppYAML(t *testing.T) {
	base := "name: app\nservices:\n  web:\n    image: docker.io/library/php@sha256:" + strings.Repeat("a", 64) + "\n"
	for _, doc := range []string{
		base + "x-sfc:\n  progressive: true\n",
		base + "progressive: true\n",
		base + "Progressive: true\n",
		strings.Replace(base, "    image:", "    x-sfc:\n      progressive: true\n    image:", 1),
	} {
		c, err := ParseApp([]byte(doc))
		if err == nil || !strings.Contains(err.Error(), "_FIELD") {
			t.Fatalf("progressive marker accepted from app.yaml (%v):\n%s", err, doc)
		}
		if c.Standalone {
			t.Fatal("app.yaml set the progressive marker")
		}
	}
	if c, err := ParseApp([]byte(base)); err != nil || c.Standalone {
		t.Fatal("plain app", err)
	}
}
