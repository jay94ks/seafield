// SPDX-License-Identifier: Apache-2.0

package nodestorage

import (
	"path"
	"strings"
)

// TenantsDir is the directory under a storage root that holds one directory
// per tenant for volumes registered with a relative path.
const TenantsDir = "tenants"

// MaxRegisterDepth is the most levels a relative registration path may have.
const MaxRegisterDepth = 8

// RelativeRegisterPath reports whether p is written relative to the tenant's
// directory (anything not absolute is; validity is ResolveRegisterPath's).
func RelativeRegisterPath(p string) bool { return !strings.HasPrefix(p, "/") }

// ValidRegisterRel reports whether rel is an accepted relative registration
// path: clean, no "..", at most MaxRegisterDepth levels, and each level made
// of letters, digits, '.', '_' and '-' (not "." or ".." alone).
func ValidRegisterRel(rel string) bool {
	if rel == "" || len(rel) > 255 || path.Clean(rel) != rel {
		return false
	}
	parts := strings.Split(rel, "/")
	if len(parts) > MaxRegisterDepth {
		return false
	}
	for _, c := range parts {
		if c == "" || c == "." || c == ".." || len(c) > 64 {
			return false
		}
		for _, r := range c {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
				return false
			}
		}
	}
	return true
}

// ResolveRegisterPath is the absolute path a registration path names under
// the storage root at rootPath for tenant: an absolute p is returned as
// written, a relative one is <root>/tenants/<tenant>/<p>. It is pure, so
// every node and a replay compute the same result from the committed root.
func ResolveRegisterPath(rootPath, tenant, p string) (string, bool) {
	if !RelativeRegisterPath(p) {
		return p, true
	}
	if !ValidRegisterRel(p) || tenant == "" || strings.ContainsAny(tenant, "/\x00\r\n") || tenant == "." || tenant == ".." {
		return "", false
	}
	return path.Join(rootPath, TenantsDir, tenant, p), true
}

// InTenantRegisterDir reports whether p is a path ResolveRegisterPath gives
// for tenant under the root at rootPath: the only place a node creates a
// missing directory for a registration.
func InTenantRegisterDir(rootPath, tenant, p string) bool {
	prefix := path.Join(rootPath, TenantsDir, tenant) + "/"
	if !strings.HasPrefix(p, prefix) {
		return false
	}
	_, ok := ResolveRegisterPath(rootPath, tenant, strings.TrimPrefix(p, prefix))
	return ok
}
