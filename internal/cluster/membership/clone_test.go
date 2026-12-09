// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"reflect"
	"testing"
)

// fillAll sets every exported field reachable from v to a non-zero value:
// one element per slice, a value behind every pointer.
func fillAll(t *testing.T, v reflect.Value, depth int) {
	if depth > 12 {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fillAll(t, v.Elem(), depth+1)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillAll(t, v.Index(0), depth+1)
	case reflect.Map:
		t.Fatalf("Clone has no rule for map %s", v.Type())
	case reflect.Interface, reflect.Func, reflect.Chan:
		t.Fatalf("Clone has no rule for %s", v.Type())
	case reflect.Struct:
		for i := range v.NumField() {
			if f := v.Field(i); f.CanSet() {
				fillAll(t, f, depth+1)
			}
		}
	case reflect.Array:
		for i := range v.Len() {
			fillAll(t, v.Index(i), depth+1)
		}
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	}
}

// shared names the first slice or pointer a and b both point into.
func shared(a, b reflect.Value, path string) string {
	switch a.Kind() {
	case reflect.Pointer:
		if a.IsNil() || b.IsNil() {
			return ""
		}
		if a.Pointer() == b.Pointer() {
			return path
		}
		return shared(a.Elem(), b.Elem(), path)
	case reflect.Slice:
		if a.Len() == 0 || b.Len() == 0 {
			return ""
		}
		if a.Pointer() == b.Pointer() {
			return path
		}
		for i := range a.Len() {
			if p := shared(a.Index(i), b.Index(i), path+"[]"); p != "" {
				return p
			}
		}
	case reflect.Struct:
		for i := range a.NumField() {
			if a.Type().Field(i).IsExported() {
				if p := shared(a.Field(i), b.Field(i), path+"."+a.Type().Field(i).Name); p != "" {
					return p
				}
			}
		}
	case reflect.Array:
		for i := range a.Len() {
			if p := shared(a.Index(i), b.Index(i), path); p != "" {
				return p
			}
		}
	}
	return ""
}

// Every field of a directory reaches the clone, and the clone shares no
// slice or pointer with its source. A field added without a rule in Clone
// fails here (only this test uses reflect).
func TestDirectoryCloneCopiesEveryField(t *testing.T) {
	var d Directory
	fillAll(t, reflect.ValueOf(&d).Elem(), 0)
	c := d.Clone()
	if !reflect.DeepEqual(c, d) {
		t.Fatal("the clone lost a field")
	}
	if p := shared(reflect.ValueOf(c), reflect.ValueOf(d), "Directory"); p != "" {
		t.Fatalf("the clone shares %s with its source", p)
	}
	var empty Directory
	if c := empty.Clone(); !reflect.DeepEqual(c, empty) {
		t.Fatal("an empty directory changed in the clone")
	}
}
