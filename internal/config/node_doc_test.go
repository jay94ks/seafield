// SPDX-License-Identifier: Apache-2.0

package config

import (
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// yamlKeys collects the dotted names of the settings a type reads from YAML.
func yamlKeys(t reflect.Type, prefix string, keys map[string]bool) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		t = t.Elem()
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
			yamlKeys(f.Type, name, keys)
		}
	}
	// A value without YAML fields, such as an address, is one setting.
	if fields == 0 {
		keys[prefix] = true
	}
}

// Every node.yaml key has a row in the reference, and the reference names no
// key that does not exist.
func TestNodeYAMLReferenceNamesEveryKey(t *testing.T) {
	const path = "../../docs/reference/node-yaml.md"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string]bool{}
	for _, row := range regexp.MustCompile("(?m)^\\| `([A-Za-z0-9_.]+)` \\|").FindAllStringSubmatch(string(data), -1) {
		documented[row[1]] = true
	}
	read := map[string]bool{}
	yamlKeys(reflect.TypeFor[nodeFile](), "", read)
	for _, key := range slices.Sorted(maps.Keys(read)) {
		if !documented[key] {
			t.Errorf("%s: no row for %s", path, key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(documented)) {
		if !read[key] {
			t.Errorf("%s: %s is not a node.yaml key", path, key)
		}
	}
}
