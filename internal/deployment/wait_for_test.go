// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestWaitForRefusesWhatNoStartCouldSatisfy(t *testing.T) {
	healthy := &Readiness{Kind: "http", Port: 80, Path: "/"}
	wait := func(entries ...WaitFor) ComposeService {
		return ComposeService{Sfc: ServiceExtension{WaitFor: entries, Readiness: healthy}}
	}
	for name, test := range map[string]struct {
		services map[string]ComposeService
		code     string
	}{
		"itself":                      {map[string]ComposeService{"web": wait(WaitFor{Service: "web"})}, "WAIT_FOR_SELF"},
		"itself by the app's name":    {map[string]ComposeService{"web": wait(WaitFor{App: "shop", Service: "web"})}, "WAIT_FOR_SELF"},
		"a cycle":                     {map[string]ComposeService{"web": wait(WaitFor{Service: "db"}), "db": wait(WaitFor{Service: "web"})}, "WAIT_FOR_CYCLE"},
		"healthy without a check":     {map[string]ComposeService{"web": wait(WaitFor{Service: "db"}), "db": {}}, "WAIT_FOR_NEEDS_HEALTHCHECK"},
		"started without a check":     {map[string]ComposeService{"web": wait(WaitFor{Service: "db", Condition: WaitForStarted}), "db": {}}, ""},
		"another app, same name":      {map[string]ComposeService{"web": wait(WaitFor{App: "data", Service: "web"})}, ""},
		"a service not there yet":     {map[string]ComposeService{"web": wait(WaitFor{Service: "later"})}, ""},
		"an unknown condition":        {map[string]ComposeService{"web": wait(WaitFor{Service: "db", Condition: "ready"})}, "INVALID_WAIT_FOR"},
		"no service":                  {map[string]ComposeService{"web": wait(WaitFor{App: "data"})}, "INVALID_WAIT_FOR"},
		"the same twice":              {map[string]ComposeService{"web": wait(WaitFor{Service: "db"}, WaitFor{App: "shop", Service: "db"})}, "INVALID_WAIT_FOR"},
		"more than eight":             {map[string]ComposeService{"web": wait(make([]WaitFor, 9)...)}, "INVALID_WAIT_FOR"},
		"two that wait for one other": {map[string]ComposeService{"web": wait(WaitFor{Service: "db"}), "api": wait(WaitFor{Service: "db"}, WaitFor{Service: "web"}), "db": wait()}, ""},
	} {
		err := Compose{Name: "shop", Services: test.services}.checkWaitFor()
		var input *InputError
		if test.code == "" && err != nil || test.code != "" && (!errors.As(err, &input) || input.Code != test.code) {
			t.Error(name, err)
		}
	}
}

func TestWaitForNeedsItsFeatureAndIsKeptInThePlan(t *testing.T) {
	f, c, ctx, _ := lifecyclePlanFixture(t)
	var waiting string
	for name, service := range c.Services {
		waiting = name
		service.Sfc.WaitFor = []WaitFor{{App: "data", Service: "postgres"}}
		c.Services[name] = service
		break
	}
	_, err := CompileApp(c, f.c, ctx)
	var input *InputError
	if !errors.As(err, &input) || input.Code != "FEATURE_UNAVAILABLE" || input.Path != FeatureWaitFor {
		t.Fatal(err)
	}
	ctx.Features[FeatureWaitFor] = true
	b, err := CompileApp(c, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	read, err := DecodeBlueprint(raw)
	madeAgain(t, f, c, ctx, b, FeatureWaitFor)
	want := []ServiceWait{{waiting, "data", "postgres", WaitForHealthy}}
	if err != nil || !slices.Equal(read.Waits(), want) {
		t.Fatal(read.Waits(), err)
	}
}

func TestWaitForInAppYAML(t *testing.T) {
	c, err := ParseApp([]byte("name: shop\nservices:\n  web:\n    image: docker.io/library/nginx@sha256:" + strings.Repeat("a", 64) + "\n    x-sfc:\n      wait_for:\n      - {app: data, service: postgres}\n      - {service: cache, condition: service_started}\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []WaitFor{{App: "data", Service: "postgres"}, {Service: "cache", Condition: WaitForStarted}}
	if got := c.Services["web"].Sfc.WaitFor; !slices.Equal(got, want) {
		t.Fatal(got)
	}
	out, err := yaml.Marshal(c.Services["web"].Sfc)
	if err != nil || !strings.Contains(string(out), "wait_for:") {
		t.Fatal(string(out), err)
	}
}

// The app's name may come from outside the file: an entry that writes it is
// still this app.
func TestWaitForIsCheckedAfterTheAppIsNamed(t *testing.T) {
	for name, test := range map[string]struct {
		entries []WaitFor
		other   []WaitFor
		check   bool
		code    string
	}{
		"itself":             {entries: []WaitFor{{App: "shop", Service: "web"}}, check: true, code: "WAIT_FOR_SELF"},
		"a cycle":            {entries: []WaitFor{{App: "shop", Service: "db"}}, other: []WaitFor{{App: "shop", Service: "web"}}, check: true, code: "WAIT_FOR_CYCLE"},
		"the same twice":     {entries: []WaitFor{{Service: "db"}, {App: "shop", Service: "db"}}, check: true, code: "INVALID_WAIT_FOR"},
		"no health check":    {entries: []WaitFor{{App: "shop", Service: "db"}}, code: "WAIT_FOR_NEEDS_HEALTHCHECK"},
		"two mistakes, db's": {entries: []WaitFor{{Service: "web"}}, other: []WaitFor{{Service: "x", Condition: "ready"}}, check: true, code: "INVALID_WAIT_FOR"},
	} {
		f, c, ctx, _ := lifecyclePlanFixture(t)
		ctx.Features[FeatureWaitFor], ctx.Project, ctx.Deployment = true, "shop", ""
		c.Name, c.Sfc.Deployment = "", ""
		var first string
		for n := range c.Services {
			first = n
		}
		base := c.Services[first]
		base.Sfc.Lifecycle, base.Sfc.Readiness = nil, nil
		web, db := base, base
		web.Sfc.WaitFor, db.Sfc.WaitFor = test.entries, test.other
		if test.check {
			healthy := &Readiness{Kind: "http", Port: 80, Path: "/"}
			web.Sfc.Readiness, db.Sfc.Readiness = healthy, healthy
		}
		c.Services = map[string]ComposeService{"web": web, "db": db}
		_, err := CompileApp(c, f.c, ctx)
		var input *InputError
		if !errors.As(err, &input) || input.Code != test.code {
			t.Error(name, err)
		}
	}
}
