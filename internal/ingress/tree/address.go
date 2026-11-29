// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"path"
	"slices"
	"strconv"
	"strings"
)

// Address is where a slot sits: a host, the port group it is reached on
// and a path. Ports empty is the default group (:80 + :443). A host label
// or a path segment may be a pattern (`*`, `?`, `[..]`); a lone `*` as the
// last path segment is the wildcard slot of its branch.
type Address struct {
	Host  string
	Ports []uint16 `json:",omitempty"`
	Path  string
}

// DefaultPorts is the default port group.
var DefaultPorts = []uint16{80, 443}

// ParseAddress reads `host[:port[,port...]][/path]` (sfcli ADDR). The path
// defaults to `/`.
func ParseAddress(s string) (Address, error) {
	hostPart, p := s, "/"
	if i := strings.IndexByte(s, '/'); i >= 0 {
		hostPart, p = s[:i], s[i:]
	}
	var ports []uint16
	if h, list, ok := strings.Cut(hostPart, ":"); ok {
		hostPart = h
		for _, v := range strings.Split(list, ",") {
			n, err := strconv.ParseUint(v, 10, 16)
			if err != nil || n == 0 {
				return Address{}, refuse(CodeInvalid, s, "port %q", v)
			}
			ports = append(ports, uint16(n))
		}
	}
	a := Address{Host: hostPart, Ports: ports, Path: p}
	return a.Normal()
}

// Normal is a in canonical form, or a refusal: the host lower case without
// a trailing dot, the ports sorted and unique (the default group as nil),
// the path clean with no trailing slash (but `/` itself).
func (a Address) Normal() (Address, error) {
	at := a.String()
	h := strings.TrimSuffix(strings.ToLower(a.Host), ".")
	if !validHost(h) {
		return Address{}, refuse(CodeInvalid, at, "host")
	}
	ports := slices.Clone(a.Ports)
	slices.Sort(ports)
	ports = slices.Compact(ports)
	if slices.Equal(ports, DefaultPorts) {
		ports = nil
	}
	p := a.Path
	if p == "" {
		p = "/"
	}
	if !validPath(p) {
		return Address{}, refuse(CodeInvalid, at, "path")
	}
	if len(p) > 1 {
		p = strings.TrimSuffix(p, "/")
	}
	return Address{Host: h, Ports: ports, Path: p}, nil
}

func (a Address) String() string {
	s := a.Host
	if len(a.Ports) != 0 {
		parts := make([]string, len(a.Ports))
		for i, p := range a.Ports {
			parts[i] = strconv.Itoa(int(p))
		}
		s += ":" + strings.Join(parts, ",")
	}
	if a.Path != "/" {
		s += a.Path
	}
	return s
}

// PortKey names the port group ("" is the default group).
func (a Address) PortKey() string {
	if len(a.Ports) == 0 {
		return ""
	}
	parts := make([]string, len(a.Ports))
	for i, p := range a.Ports {
		parts[i] = strconv.Itoa(int(p))
	}
	return strings.Join(parts, ",")
}

// Endpoint is the host and port group, without the path.
func (a Address) Endpoint() string {
	if k := a.PortKey(); k != "" {
		return a.Host + ":" + k
	}
	return a.Host
}

// Segments are the path's segments (none for `/`).
func (a Address) Segments() []string { return segments(a.Path) }

func segments(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func joinPath(seg []string) string { return "/" + strings.Join(seg, "/") }

// IsPattern reports whether a host label or path segment is a pattern.
func IsPattern(s string) bool { return strings.ContainsAny(s, "*?[") }

// MatchSegment matches one label or segment against a pattern (Apache
// style: `*`, `?`, `[..]`, never across `/` or `.`).
func MatchSegment(pattern, s string) bool {
	ok, err := path.Match(pattern, s)
	return err == nil && ok
}

func validHost(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	for i, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		if IsPattern(label) {
			if _, err := path.Match(label, ""); err != nil || i == len(strings.Split(h, "."))-1 {
				return false
			}
			continue
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if c != '-' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
				return false
			}
		}
	}
	return true
}

func validPath(s string) bool {
	if s == "" || s[0] != '/' || strings.ContainsAny(s, "%\\#\x00\r\n") || strings.Contains(s, "//") {
		return false
	}
	for i := range s {
		if s[i] < 32 || s[i] == 127 {
			return false
		}
	}
	for _, v := range segments(s) {
		if v == "." || v == ".." {
			return false
		}
		if IsPattern(v) {
			if _, err := path.Match(v, ""); err != nil {
				return false
			}
		}
	}
	return true
}

// hostLabels are h's labels from the top (`a.b.example.com` → com,
// example, b, a).
func hostLabels(h string) []string {
	l := strings.Split(h, ".")
	slices.Reverse(l)
	return l
}

func hostFromLabels(top []string) string {
	l := slices.Clone(top)
	slices.Reverse(l)
	return strings.Join(l, ".")
}

// under reports whether host h is domain d or below it.
func under(h, d string) bool { return h == d || strings.HasSuffix(h, "."+d) }
