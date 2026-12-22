// SPDX-License-Identifier: Apache-2.0

// Package nomaster holds the release gate that no cluster-wide key is left in
// the code (Jay 2026-12-22: "원칙대로라면 마스터 키라는 개념 자체가 없어야 한다"). Every
// secret is sealed to the node keys of the nodes that hold it
// (devel/next-version/per-node-sealing.md).
package nomaster

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// skipUntil names why the gate does not fail yet: per-node sealing is in steps
// and the cluster master still serves the kinds that have not moved. Step 5
// deletes the last use and deletes this constant with it, so the test then
// fails on any master that comes back.
const skipUntil = "per-node sealing step 5 (volume archives, import key, backup) has not removed the cluster master yet"

var master = regexp.MustCompile(`certificateMaster\(|GenerateMaster\(|EraseMaster\(|HasMaster\(|\.Master\(\)|"certificate-master"|ClusterBackupMaster|exportseal\.DeriveKey\(`)

// A non-test Go file of the product that names the cluster master is a use.
func TestNoClusterMasterRemains(t *testing.T) {
	root := filepath.Join("..", "..")
	var uses []string
	for _, dir := range []string{"internal", "cmd"} {
		_ = filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			if n := len(master.FindAll(raw, -1)); n > 0 {
				rel, _ := filepath.Rel(root, path)
				uses = append(uses, rel)
			}
			return nil
		})
	}
	if len(uses) == 0 {
		return
	}
	if skipUntil != "" {
		t.Skipf("%s; %d files still name it", skipUntil, len(uses))
	}
	t.Fatalf("the cluster master is back in: %s", strings.Join(uses, ", "))
}
