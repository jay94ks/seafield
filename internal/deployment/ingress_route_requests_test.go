// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/sha256"
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"gopkg.in/yaml.v3"
)

// A line's written `requests` is kept in the plan only with
// app-route-requests, and the plan records that it was, so that compiling it
// again gives the same plan.
func TestAWrittenRequestsIsStoredOnlyWithTheFeature(t *testing.T) {
	limits := DefaultRouteLimits
	limits.RequestsGiven = true
	line := IngressRouteDeclaration{Host: "app.test", Path: "/", Service: "web", Port: 8080, HealthPath: "/readyz", Limits: &limits}
	for _, on := range []bool{false, true} {
		x := redeployedFixtureBegin(t, routeSetFixture(t, line), func(*Compose) {}, func(ctx *PlanningContext) {
			ctx.Features[FeatureIngressRouteSet] = true
			ctx.Features[FeatureIngressRouteRequests] = on
		}, true)
		var found bool
		for _, step := range x.b.Steps() {
			if step.Kind != "ingress" {
				continue
			}
			var d IngressDeclaration
			if err := json.Unmarshal(step.Goal, &d); err != nil {
				t.Fatal(err)
			}
			found = true
			if len(d.Routes) != 1 || d.Routes[0].Limits == nil || d.Routes[0].Limits.RequestsWritten != on || d.Routes[0].Limits.Requests != 64 {
				t.Fatalf("with the feature %t the plan keeps %+v", on, d.Routes)
			}
		}
		if !found {
			t.Fatal("no listener in the plan")
		}
		if x.b.CarriedFeatures()[FeatureIngressRouteRequests] != on {
			t.Fatal("carried", on, x.b.CarriedFeatures())
		}
		if limits.RequestsWritten {
			t.Fatal("compiling changed the declaration")
		}
		// The plan's stored input says the same after it is read again.
		raw, err := json.Marshal(x.b.d.Input)
		if err != nil {
			t.Fatal(err)
		}
		var input Compose
		if err := json.Unmarshal(raw, &input); err != nil {
			t.Fatal(err)
		}
		if got := input.Sfc.Ingress.Routes[0].Limits.RequestsWritten; got != on {
			t.Fatal("stored input", on, got)
		}
	}
}

// A listener stored without the mark, as by an earlier build, is updated in
// place when its file is deployed again with the feature.
func TestStoringAWrittenRequestsUpdatesTheListenerInPlace(t *testing.T) {
	limits := DefaultRouteLimits
	limits.RequestsGiven = true
	line := IngressRouteDeclaration{Host: "app.test", Path: "/", Service: "web", Port: 8080, HealthPath: "/readyz", Limits: &limits}
	old := redeployedFixtureBegin(t, routeSetFixture(t, line), func(*Compose) {}, func(ctx *PlanningContext) {
		ctx.Features[FeatureIngressRouteSet] = true
	}, true)
	marked := redeployedFixtureBegin(t, routeSetFixture(t, line), func(*Compose) {}, func(ctx *PlanningContext) {
		ctx.Features[FeatureIngressRouteSet] = true
		ctx.Features[FeatureIngressRouteRequests] = true
	}, true)
	if c := ingressVerdict(t, old.a.WithIngressRouteSet(true), marked.b); c.Action != "RuntimeUpdate" {
		t.Fatalf("the listener is %s (%s)", c.Action, c.Reason)
	}
}

// Writing the line's text again does not turn a default into a written
// `requests`.
func TestRouteLimitsTextKeepsWhatWasWritten(t *testing.T) {
	for _, c := range []struct {
		text    string
		written bool
	}{{"{}", false}, {"{requests: 64}", true}, {"{requests: 10}", true}} {
		var in routeLimitsYAML
		if err := yaml.Unmarshal([]byte(c.text), &in); err != nil {
			t.Fatal(err)
		}
		first, err := in.limits()
		if err != nil {
			t.Fatal(err)
		}
		again, err := routeLimitsOf(first).limits()
		if err != nil {
			t.Fatal(err)
		}
		if first.RequestsGiven != c.written || *again != *first {
			t.Fatalf("%s: %+v then %+v", c.text, first, again)
		}
	}
}

const requestsFile = "name: shop\nx-sfc:\n  ingress:\n  - {node: node-a, host: a.test, path: /, service: web, port: 80, health: /readyz, limits: {requests: 64}}\n  - {node: node-a, host: b.test, path: /, service: web, port: 80, health: /readyz, limits: {timeout: 20s}}\nservices:\n  web:\n    image: docker.io/library/nginx:1\n    networks: {app: {}}\n    x-sfc: {node: node-a}\nnetworks:\n  app: {name: shared}\n"

// textBeforeRouteRequests is what a server without app-route-requests keeps
// for requestsFile.
const textBeforeRouteRequests = `name: shop
services:
    web:
        image: docker.io/library/nginx:1
        read_only: true
        cap_drop:
            - ALL
        security_opt:
            - no-new-privileges:true
        networks:
            app: {}
        x-sfc:
            node: node-a
networks:
    app:
        name: shared
        external: true
x-sfc:
    ingress:
        - host: a.test
          service: web
          port: 80
          health: /readyz
          node: node-a
          gateway: external
          limits:
            timeout: 30s
            idle: 1m0s
            response: 10s
            body: 8MiB
            requests: 64
        - host: b.test
          service: web
          port: 80
          health: /readyz
          node: node-a
          gateway: external
          limits:
            timeout: 20s
            idle: 1m0s
            response: 10s
            body: 8MiB
            requests: 64
`

// The app text kept in the cluster state is the same from every server until
// the plan keeps a written `requests`.
func TestStoredAppTextIsUnchangedWithoutAWrittenRequests(t *testing.T) {
	c, err := ParseApp([]byte(requestsFile))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := marshalApp(withWrittenRequests(c, false))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != textBeforeRouteRequests {
		t.Fatalf("the text changed:\n%s", raw)
	}
	marked := withWrittenRequests(c, true)
	raw, err = marshalApp(marked)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), "requests: 64") != 1 {
		t.Fatalf("the unmarked line writes the default:\n%s", raw)
	}
	// Read again, only the line that wrote it is written.
	again, err := ParseApp(raw)
	if err != nil {
		t.Fatal(err)
	}
	routes := plannedRequests(again, marked).Sfc.Ingress.Routes
	if !routes[0].Limits.RequestsWritten || routes[1].Limits.RequestsWritten {
		t.Fatalf("%+v %+v", routes[0].Limits, routes[1].Limits)
	}
}

// A text that the cluster wrote for a plan without a written `requests` says
// 64 on every line; no file did.
func TestADerivedTextDoesNotWriteRequests(t *testing.T) {
	derived, err := ParseApp([]byte(textBeforeRouteRequests))
	if err != nil {
		t.Fatal(err)
	}
	planned, err := ParseApp([]byte(requestsFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range withWrittenRequests(plannedRequests(derived, withWrittenRequests(planned, false)), true).Sfc.Ingress.Routes {
		if r.Limits.RequestsWritten {
			t.Fatalf("%s is written", r.Host)
		}
	}
}

// Two lines of one address are one slot: one of them may leave `requests`
// out, and what the other writes is written for both.
func TestRequestsOfOneAddressIsWrittenForBothLines(t *testing.T) {
	c, err := ParseApp([]byte(strings.Replace(strings.Replace(requestsFile, "host: b.test", "host: a.test", 1), "{timeout: 20s}", "{timeout: 30s}", 1)))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range c.Sfc.Ingress.Routes {
		if !r.Limits.RequestsGiven {
			t.Fatalf("%+v", r.Limits)
		}
	}
}

// A plan of a file that writes `requests` keeps the file and still agrees with
// it, with the mark that the file's text does not carry.
func TestAPlanWithWrittenRequestsAgreesWithItsFile(t *testing.T) {
	f := makeFixture(t)
	raw := []byte(strings.Replace(gatewayNodesRaw(), "    health: /readyz\n", "    health: /readyz\n    limits: {requests: 8}\n", 1))
	file, err := ParseCompose(raw)
	if err != nil {
		t.Fatal(err)
	}
	ctx := contextFor(t, f)
	ctx.Features[FeatureIngressRouteRequests] = true
	b, err := Compile(file, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseCompose(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !hasWrittenRequests(b.d.Input) {
		t.Fatal("the plan holds no written requests")
	}
	if !matchesBlueprintInput(again, b, nil) {
		t.Fatal("the plan no longer agrees with its file")
	}
}

// A text that the cluster wrote, with an override on it, takes the marks from
// its plan only: the compiled candidate agrees with the text it came from.
func TestADerivedTextWithAnOverrideAgreesWithItsPlan(t *testing.T) {
	f, input, ctx, _ := externalFixture(t)
	lines, err := ParseCompose([]byte(strings.ReplaceAll("name: shop\nx-sfc:\n  ingress:\n"+
		"  - {node: NODE, gateway: external, host: app.test, path: /, service: web, port: 8080, health: /readyz, limits: {requests: 128}}\n"+
		"  - {node: NODE, gateway: external, host: app.test, path: /api, service: web, port: 8080, health: /readyz, limits: {timeout: 20s}}\n"+
		"services:\n  web:\n    image: docker.io/library/nginx:1\n    networks: {app: {}}\n    x-sfc: {node: NODE}\nnetworks:\n  app: {name: shared}\n", "NODE", srvA)))
	if err != nil {
		t.Fatal(err)
	}
	// The app was planned before the feature: nothing is marked.
	input.Sfc.Ingress = lines.Sfc.Ingress
	ctx.Gateways[srvA] = ctx.Gateways[srvB]
	input.Sfc.Delivery = &DeliveryDeclaration{Enabled: true}
	input.Sfc.Delivery.Source.Kind, input.Sfc.Delivery.Source.Repository = "git", "https://git.sfc.test/team/app.git"
	input.Sfc.Delivery.Source.Ref, input.Sfc.Delivery.Source.Path = "refs/heads/main", "app.yaml"
	if err := input.normalize(); err != nil {
		t.Fatal(err)
	}
	ctx.Features["git-cd"], ctx.Features[FeatureIngressRouteSet] = true, true
	b, err := CompileApp(input, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	i, err := NewInventory(ctx.Cluster, b.Scope().Tenant, b.Scope().App, b.Scope().Deployment)
	if err == nil {
		i, err = i.Begin(i.Revision(), f.c, ctx, b, "original", "user/original", 1, false)
	}
	if err != nil {
		t.Fatal(err)
	}
	d, err := NewAcceptedDelivery(b, i, f.c)
	if err != nil {
		t.Fatal(err)
	}
	o := DeliveryOverride{Path: []string{"services", "web", "environment", "APP_MODE"}, Value: goal("debug"), Revision: 1, Actor: "alice", CatalogRevision: b.d.CatalogRevision}
	task := ResourceKey("task", "tenant", b.d.App, "web")
	for _, step := range b.d.Steps {
		if step.Key == task {
			o.Anchors = []DeliveryOverrideAnchor{{Object: ObjectRef{task, 1, 1}, Node: step.Node, Owner: step.Owner}}
		}
	}
	d.d.Overrides = []DeliveryOverride{o}
	d.d.OverrideRevision = 1
	artifact := d.d.Candidate.Artifact
	if artifact.Original {
		t.Fatal("the fixture holds a file")
	}
	ctx.Features[FeatureIngressRouteRequests] = true
	// What compile does with a text the cluster wrote.
	text, err := artifactComposeKind(artifact, "app")
	if err != nil {
		t.Fatal(err)
	}
	text, err = d.derivedInput(text, artifact.Digest, b.Scope())
	if err != nil {
		t.Fatal(err)
	}
	planned, err := CompileApp(text, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range planned.d.Input.Sfc.Ingress.Routes {
		if r.Limits != nil && r.Limits.RequestsWritten {
			t.Fatal("the text wrote requests", r.Path, r.Limits.Requests)
		}
	}
	candidate := d.d.Running.Candidate
	candidate.Plan, candidate.Overrides, candidate.OverrideRevision = planned.d, d.d.Overrides, 1
	candidate.ID = candidateID(candidate)
	d.d.Candidate = &candidate
	if !d.validCandidate(candidate) {
		t.Fatal("the candidate does not agree with its text")
	}
}

// A written `requests` over what the ingress serves refuses a new deploy of
// the file and names the limit; the plan itself holds the lowered bound.
func TestAWrittenRequestsOverTheLimitIsNamed(t *testing.T) {
	for _, c := range []struct {
		requests         int
		tenant, buffer   int
		feature, written bool
		refusal          string
	}{
		{64, 4096, 1 << 20, true, true, "app.test/: requests 64, limit 16 (this tenant's ingress buffer of 1048576 bytes, 64 KiB a request)"},
		{64, 32, 256 << 20, true, true, "app.test/: requests 64, limit 32 (this tenant's ingress request limit)"},
		{300, 4096, 256 << 20, true, true, "app.test/: requests 300, limit 256 (the ingress instance's limit)"},
		{64, 4096, 256 << 20, true, true, ""},
		{192, 128, 256 << 20, true, true, "app.test/: requests 192, limit 128 (this tenant's ingress request limit)"},
		{192, 4096, 256 << 20, true, true, ""},
		{16, 4096, 1 << 20, true, true, ""},
		{64, 4096, 1 << 20, false, true, ""},
		{64, 4096, 1 << 20, true, false, ""},
	} {
		limits := DefaultRouteLimits
		limits.Requests, limits.RequestsGiven = c.requests, c.written
		line := IngressRouteDeclaration{Host: "app.test", Path: "/", Service: "web", Port: 8080, HealthPath: "/readyz", Limits: &limits}
		var catalog access.Catalog
		x := redeployedFixtureBegin(t, func(f *fixture, input *Compose, ctx *PlanningContext) {
			routeSetFixture(t, line)(f, input, ctx)
			catalog = f.c
		}, func(*Compose) {}, nil, false)
		ctx := x.ctx
		ctx.Features = maps.Clone(ctx.Features)
		ctx.Features[FeatureIngressRouteSet] = true
		ctx.Features[FeatureIngressDefaults] = true
		ctx.Features[FeatureIngressRouteRequests] = c.feature
		ctx.IngressLimits = map[string]IngressRuntime{}
		for id := range ctx.Nodes {
			ctx.IngressLimits[id] = IngressRuntime{MaxRequests: c.tenant, MaxConnections: 4096, BufferBytes: c.buffer}
		}
		compiled, err := CompileApp(x.input, catalog, ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got string
		if err := compiled.RequestsOverLimit(); err != nil {
			got = strings.TrimPrefix(err.Error(), "INGRESS_LIMIT_EXCEEDED: ")
		}
		if got != c.refusal {
			t.Fatalf("%+v refused with %q", c, got)
		}
	}
}

// Reading a CD file again, from the parse cache or with local services merged
// into it, keeps what the file writes.
func TestACopiedAppTextKeepsWhatWasWritten(t *testing.T) {
	body := []byte("name: shop\nservices:\n  web:\n    image: docker.io/library/php@sha256:" + strings.Repeat("a", 64) + "\nx-sfc:\n  ingress:\n    - {node: node-b, host: shop.test, service: web, port: 80, limits: {requests: 32}}\n")
	artifact := deliveryArtifact{Kind: "file", Digest: sha256.Sum256(body), Body: body}
	var cache artifactParseCache
	for _, read := range []string{"cold", "cached"} {
		model, err := cache.compose(artifact, "app")
		if err != nil {
			t.Fatal(read, err)
		}
		if !model.Sfc.Ingress.Routes[0].Limits.RequestsGiven {
			t.Fatal(read, "read lost the written requests")
		}
		merged, err := mergeLocalServices(model, &LocalServicesDocument{Revision: 1, Actor: "admin", Body: []byte("services:\n  extra:\n    image: docker.io/library/php@sha256:" + strings.Repeat("b", 64) + "\n"), Digest: sha256.Sum256([]byte("services:\n  extra:\n    image: docker.io/library/php@sha256:" + strings.Repeat("b", 64) + "\n"))}, AppScope{Tenant: "t", App: "shop", Deployment: "d"})
		if err != nil {
			t.Fatal(read, err)
		}
		if !merged.Sfc.Ingress.Routes[0].Limits.RequestsGiven {
			t.Fatal(read, "merging local services lost the written requests")
		}
	}
}
