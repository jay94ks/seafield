// SPDX-License-Identifier: Apache-2.0

package config

import (
	"bytes"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// EngineChange names the node.yaml engine values to set; nil leaves a value
// as it is. These four are the only ones that can be changed this way.
type EngineChange struct {
	Build             *bool
	Quiet, Wait, Size *string
}

// ErrEngineValue is a value the engine section does not take,
// ErrEngineLayout a file whose layout cannot be edited in place.
var (
	ErrEngineValue  = errors.New("not a value engine takes")
	ErrEngineLayout = errors.New("node.yaml is laid out in a way that cannot be edited in place")
)

// plainValue is a duration or a size: what may be written unquoted.
var plainValue = regexp.MustCompile(`^[0-9][0-9a-zA-Zµ.]{0,23}$`)

type engineValue struct {
	path  []string
	value string
}

func (c EngineChange) values() ([]engineValue, error) {
	var out []engineValue
	if c.Build != nil {
		out = append(out, engineValue{[]string{"engine", "build"}, strconv.FormatBool(*c.Build)})
	}
	for _, v := range []struct {
		name string
		p    *string
	}{{"quiet", c.Quiet}, {"wait", c.Wait}, {"size", c.Size}} {
		if v.p == nil {
			continue
		}
		if !plainValue.MatchString(*v.p) {
			return nil, ErrEngineValue
		}
		out = append(out, engineValue{[]string{"engine", "logs", v.name}, *v.p})
	}
	return out, nil
}

// SetEngine returns the node.yaml raw with c applied. Only the named values'
// text changes, or their lines are added: other lines and comments stay as
// they are. The result is compared with raw, so a layout the edit would
// change otherwise is refused.
func SetEngine(raw []byte, c EngineChange) ([]byte, error) {
	values, err := c.values()
	if err != nil {
		return nil, err
	}
	var want map[string]any
	if err = yaml.Unmarshal(raw, &want); err != nil || want == nil {
		return nil, ErrEngineLayout
	}
	out := slices.Clone(raw)
	for _, v := range values {
		if out, err = setValue(out, v.path, v.value); err != nil {
			return nil, err
		}
		var scalar any
		if err = yaml.Unmarshal([]byte(v.value), &scalar); err != nil {
			return nil, ErrEngineValue
		}
		m := want
		for _, k := range v.path[:len(v.path)-1] {
			next, ok := m[k].(map[string]any)
			if !ok {
				if m[k] != nil {
					return nil, ErrEngineLayout
				}
				next = map[string]any{}
				m[k] = next
			}
			m = next
		}
		m[v.path[len(v.path)-1]] = scalar
	}
	var got map[string]any
	if err = yaml.Unmarshal(out, &got); err != nil || !reflect.DeepEqual(got, want) {
		return nil, ErrEngineLayout
	}
	var edited struct {
		Engine Engine `yaml:"engine"`
	}
	if err = yaml.Unmarshal(out, &edited); err != nil {
		return nil, ErrEngineValue
	}
	if err = edited.Engine.Validate(); err != nil {
		return nil, errors.Join(ErrEngineValue, err)
	}
	return out, nil
}

// setValue writes value at path, editing only the line it is on or adding
// lines for what is missing.
func setValue(raw []byte, path []string, value string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, ErrEngineLayout
	}
	newline := "\n"
	if bytes.Contains(raw, []byte("\r\n")) {
		newline = "\r\n"
	}
	lines := strings.Split(string(raw), newline)
	node, key := doc.Content[0], (*yaml.Node)(nil)
	depth := 0
	for depth < len(path) {
		if node.Kind != yaml.MappingNode {
			break
		}
		i := 0
		for i+1 < len(node.Content) && node.Content[i].Value != path[depth] {
			i += 2
		}
		if i+1 >= len(node.Content) {
			break
		}
		key, node = node.Content[i], node.Content[i+1]
		depth++
	}
	rest := path[depth:]
	if len(rest) == 0 {
		if node.Kind != yaml.ScalarNode || node.Line < 1 || node.Line > len(lines) {
			return nil, ErrEngineLayout
		}
		line := []rune(lines[node.Line-1])
		start := node.Column - 1
		if start < 0 || start > len(line) {
			return nil, ErrEngineLayout
		}
		end := scalarEnd(line, start)
		text := value
		if start > 0 && line[start-1] == ':' {
			text = " " + value
		}
		lines[node.Line-1] = string(line[:start]) + text + string(line[end:])
		return []byte(strings.Join(lines, newline)), nil
	}
	switch {
	case node.Kind == yaml.MappingNode && node.Style&yaml.FlowStyle != 0:
		if node.Line < 1 || node.Line > len(lines) {
			return nil, ErrEngineLayout
		}
		line := []rune(lines[node.Line-1])
		open := node.Column - 1
		if open < 0 || open >= len(line) || line[open] != '{' {
			return nil, ErrEngineLayout
		}
		entry := value
		for i := len(rest) - 1; i > 0; i-- {
			entry = "{" + rest[i] + ": " + entry + "}"
		}
		entry = rest[0] + ": " + entry
		if len(node.Content) != 0 {
			entry += ", "
		}
		lines[node.Line-1] = string(line[:open+1]) + entry + string(line[open+1:])
	case node.Kind == yaml.MappingNode && len(node.Content) != 0:
		indent := node.Content[0].Column - 1
		at := lastLine(node)
		lines = slices.Insert(lines, at, blockLines(indent, rest, value)...)
	case key != nil && node.Kind == yaml.ScalarNode && node.Tag == "!!null" && node.Value == "":
		// `engine:` with nothing under it.
		lines = slices.Insert(lines, key.Line, blockLines(key.Column+1, rest, value)...)
	case key == nil:
		for len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		lines = append(append(lines, blockLines(0, rest, value)...), "")
	default:
		return nil, ErrEngineLayout
	}
	return []byte(strings.Join(lines, newline)), nil
}

// scalarEnd is where the scalar starting at start ends on its line.
func scalarEnd(line []rune, start int) int {
	if start < len(line) && (line[start] == '"' || line[start] == '\'') {
		for i := start + 1; i < len(line); i++ {
			if line[i] == line[start] {
				return i + 1
			}
		}
		return len(line)
	}
	end := start
	for end < len(line) && line[end] != ',' && line[end] != '}' && line[end] != ']' && !(line[end] == '#' && end > 0 && line[end-1] == ' ') {
		end++
	}
	for end > start && (line[end-1] == ' ' || line[end-1] == '\t') {
		end--
	}
	return end
}

// lastLine is the last line number a node's content is on.
func lastLine(n *yaml.Node) int {
	last := n.Line
	for _, c := range n.Content {
		last = max(last, lastLine(c))
	}
	return last
}

func blockLines(indent int, path []string, value string) []string {
	var out []string
	for i, k := range path {
		line := strings.Repeat(" ", indent+2*i) + k + ":"
		if i == len(path)-1 {
			line += " " + value
		}
		out = append(out, line)
	}
	return out
}
