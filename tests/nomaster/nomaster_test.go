// SPDX-License-Identifier: Apache-2.0

// Package nomaster is the release gate that no cluster-wide key exists in the
// code or is described in the docs. Every secret is sealed to the keys of the
// nodes that hold it and sealed again to the receiving node when it moves.
package nomaster

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var master = regexp.MustCompile(`certificateMaster\(|GenerateMaster\(|EraseMaster\(|HasMaster\(|\.Master\(\)|"certificate-master"|ClusterBackupMaster|exportseal\.DeriveKey\(|InstallMaster\(|MasterCheck|SealBackupKey|OpenBackupKey|SealMaster\(|certstore\.BackupKey`)

// words are the phrases that name such a key in code comments and docs.
var words = regexp.MustCompile(`(?i)master key|cluster master|마스터 ?키`)

// wordsAllowed are the files that may use the words, with what they mean:
// the refusal of an old backup format, and the export and import texts that
// speak of the key of the old 0.1 cluster.
var wordsAllowed = map[string]bool{
	"internal/clusterbackup/file.go":    true,
	"internal/exportseal/exportseal.go": true,
	"internal/exportbundle/bundle.go":   true,
	"internal/exportbundle/export.go":   true,
	"docs/reference/cluster-backup.md":  true,
}

// A non-test Go file of the product that names the cluster master is a use,
// and so is a Go comment or a doc that describes one.
func TestNoClusterMasterRemains(t *testing.T) {
	root := filepath.Join("..", "..")
	var uses, described []string
	for _, dir := range []string{"internal", "cmd", "docs"} {
		_ = filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			code := strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go")
			if !code && !strings.HasSuffix(path, ".md") {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if code && master.Match(raw) {
				uses = append(uses, rel)
			}
			if words.Match(raw) && !wordsAllowed[rel] {
				described = append(described, rel)
			}
			return nil
		})
	}
	if len(uses) != 0 {
		t.Fatalf("the cluster master is back in: %s", strings.Join(uses, ", "))
	}
	if len(described) != 0 {
		t.Fatalf("these files still speak of a cluster-wide key: %s", strings.Join(described, ", "))
	}
}
