// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRealBoundaryIngressLocalConfig(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "node.yaml")
	text := "version: 1\nid: a\ndata: state\nlisten: '127.0.0.1:40001'\ningress: {enabled: true}\n"
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadNode(path)
	if err != nil {
		t.Fatal(err)
	}
	var local IngressLocal
	if err = c.Modules["ingress"].Decode(&local); err != nil || !local.Enabled || !c.Modules["network"].Enabled || c.Modules["workload"].Enabled {
		t.Fatal(local, err)
	}
	for _, name := range []string{"state"} {
		if _, err = os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatal("config check opened runtime resource", name, err)
		}
	}
	files := strings.Replace(text, "ingress: {enabled: true}", "ingress: {enabled: true, certificates: {local: {cert_file: 'tls/cert.pem', key_file: 'tls/key.pem'}}}", 1)
	if err = os.WriteFile(path, []byte(files), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadNode(path); err == nil {
		t.Fatal("local certificate files accepted; certificates come from the cluster store")
	}
	old := strings.Replace(text, "ingress: {enabled: true}", "ingress: {enabled: true, gateways: {local: {enabled: true, allowed_sources: [10.0.0.0/8]}}}", 1)
	if err = os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadNode(path); err == nil {
		t.Fatal("old gateways allowed_sources accepted; it is sources")
	}
}
