// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const appReference = "../../docs/reference/app-yaml.md"

// Types whose app.yaml form is not the form of their Go fields.
var appYAMLForms = map[reflect.Type]reflect.Type{
	reflect.TypeFor[DeliveryDeclaration](): reflect.TypeFor[CDBlock](),
	reflect.TypeFor[IngressDeclaration]():  reflect.TypeFor[ingressRouteYAML](),
	reflect.TypeFor[ServiceExtension]():    reflect.TypeFor[serviceExtensionYAML](),
	reflect.TypeFor[Readiness]():           reflect.TypeFor[readyYAML](),
	reflect.TypeFor[routeLimitsYAML]():     reflect.TypeFor[routeLimitsYAML](),
}

// Settings the reference describes as one value, or in words.
var appYAMLLeaves = []string{
	"x-sfc.lifecycle", "services.x-sfc.lifecycle", "x-sfc.ingress.balance",
	"services.x-sfc.secrets.from", "services.x-sfc.secrets.socket",
}

// Fields an app.yaml is refused for using: they belong to cluster settings or
// to progressive apps.
var appYAMLRefused = []string{
	"services.tty", "services.stdin_open",
	"networks.driver", "networks.x-sfc",
	"x-sfc.nodes", "x-sfc.vault", "x-sfc.routing", "x-sfc.registries",
}

func appKeys(t reflect.Type, prefix string, keys map[string]bool) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if slices.Contains(appYAMLRefused, prefix) {
		return
	}
	if slices.Contains(appYAMLLeaves, prefix) {
		keys[prefix] = true
		return
	}
	if form, ok := appYAMLForms[t]; ok {
		t = form
	}
	fields := 0
	if t.Kind() == reflect.Struct {
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			if !f.IsExported() || name == "-" || name == "" {
				continue
			}
			fields++
			if prefix != "" {
				name = prefix + "." + name
			}
			appKeys(f.Type, name, keys)
		}
	}
	if fields == 0 {
		keys[prefix] = true
	}
}

// Every app.yaml key has a row in the reference, and the reference names no
// key that does not exist.
func TestAppYAMLReferenceNamesEveryKey(t *testing.T) {
	data, err := os.ReadFile(appReference)
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string]bool{}
	for _, row := range regexp.MustCompile("(?m)^\\| `([A-Za-z0-9_.-]+)` \\|").FindAllStringSubmatch(string(data), -1) {
		documented[row[1]] = true
	}
	read := map[string]bool{}
	appKeys(reflect.TypeFor[Compose](), "", read)
	// These blocks have rows for themselves as well as for their keys.
	for _, block := range []string{"services", "networks", "volumes", "secrets", "x-sfc", "services.x-sfc.ready"} {
		read[block] = true
	}
	for _, key := range slices.Sorted(maps.Keys(read)) {
		if !documented[key] {
			t.Errorf("%s: no row for %s", appReference, key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(documented)) {
		if !read[key] {
			t.Errorf("%s: %s is not an app.yaml key", appReference, key)
		}
	}
}

// The example at the top of the reference is a valid app.
func TestAppYAMLReferenceExample(t *testing.T) {
	data, err := os.ReadFile(appReference)
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(data), "```yaml\n")
	example, _, closed := strings.Cut(after, "```")
	if !ok || !closed {
		t.Fatal("no example")
	}
	if _, err := ParseApp([]byte(example)); err != nil {
		var node yaml.Node
		t.Fatalf("%v (%v)", err, yaml.Unmarshal([]byte(example), &node))
	}
}
